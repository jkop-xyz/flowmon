package datasource

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/secret"
)

// Store keeps Sources. *flowstore.Store implements it.
type Store interface {
	DataSources(ctx context.Context) ([]flowstore.DataSource, error)
	PutDataSource(ctx context.Context, d flowstore.DataSource) error
	DeleteDataSource(ctx context.Context, id string) error
}

// Errors the API maps to responses.
var (
	ErrNotFound    = errors.New("no such data source")
	ErrLocked      = errors.New("this data source is set by environment variables and can't be changed here")
	ErrUnknownKind = errors.New("unknown data source kind")
)

// InvalidError is a setting the user has to correct.
type InvalidError struct {
	// Field is the Field key at fault, or "" for the Source as a whole.
	Field string
	Msg   string
}

func (e *InvalidError) Error() string {
	if e.Field == "" {
		return e.Msg
	}
	return e.Field + ": " + e.Msg
}

// DefaultRestartDelay is how long the Manager waits before running a Kind again whose
// Run returned early.
const DefaultRestartDelay = 30 * time.Second

// testTimeout bounds a Kind's Test.
const testTimeout = 20 * time.Second

// Options configure a Manager.
type Options struct {
	Store Store
	Box   *secret.Box
	Kinds []Kind
	// Env are the Sources set by environment variables (see FromEnviron).
	Env          []Source
	Logger       *slog.Logger
	Now          func() time.Time
	RestartDelay time.Duration
}

// Status is a Source as shown to the user: secret settings blanked, with its health.
type Status struct {
	Source
	// SecretsSet lists the secret settings that have a value.
	SecretsSet []string `json:"secretsSet"`
	// Locked is set for Sources given by environment variables.
	Locked bool   `json:"locked"`
	Health Health `json:"health"`
	// Generated holds the secrets Flowmon just made, by Field key. Only the answers to
	// Create and Rotate carry it: it is the one time they are shown.
	Generated map[string]string `json:"generated,omitempty"`
}

// Manager stores Sources and runs one collection loop per enabled Source.
type Manager struct {
	store        Store
	box          *secret.Box
	kinds        map[string]Kind
	logger       *slog.Logger
	now          func() time.Time
	restartDelay time.Duration

	// ops serializes Create, Update and Delete from start to end, so that one's stop,
	// wait and start can't interleave with another's. Runs report under mu, which
	// they release while they wait for a run to stop.
	ops     sync.Mutex
	mu      sync.Mutex
	ctx     context.Context // set by Start; nil until then
	entries map[string]*entry
	gen     uint64
}

type entry struct {
	src    Source
	locked bool
	health Health
	run    *run
	push   *pushState // the running Source's, for a Push kind
	// lost are the secret settings that couldn't be decrypted. They are missing from src,
	// and the Source stays off until each has a new value.
	lost []Field
}

type run struct {
	gen    uint64
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns a Manager with the environment's Sources. A Source in Env of an unknown
// kind, or with invalid settings, is an error: the configuration has to be fixed.
func New(opts Options) (*Manager, error) {
	m := &Manager{store: opts.Store, box: opts.Box, kinds: map[string]Kind{}, logger: opts.Logger,
		now: opts.Now, restartDelay: opts.RestartDelay, entries: map[string]*entry{}}
	if m.logger == nil {
		m.logger = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.restartDelay == 0 {
		m.restartDelay = DefaultRestartDelay
	}
	for _, k := range opts.Kinds {
		info := infoOf(k)
		if info.Category != CategoryEnrichment && info.Category != CategoryLogs {
			return nil, fmt.Errorf("data source kind %s: unknown category %q", info.Name, info.Category)
		}
		if err := checkEnabledBy(info); err != nil {
			return nil, err
		}
		m.kinds[info.Name] = k
	}
	for _, src := range opts.Env {
		k, ok := m.kinds[src.Kind]
		if !ok {
			return nil, fmt.Errorf("data source %s: %w %q", src.ID, ErrUnknownKind, src.Kind)
		}
		for key := range src.Settings {
			if !slices.ContainsFunc(infoOf(k).Fields, func(f Field) bool { return f.Key == key }) {
				return nil, fmt.Errorf("data source %s: %s has no setting %q", src.ID, infoOf(k).Title, strings.ToUpper(key))
			}
		}
		s, err := normalize(k, src.Settings)
		if err != nil {
			return nil, fmt.Errorf("data source %s: %w", src.ID, err)
		}
		src.Settings = s
		m.entries[src.ID] = &entry{src: src, locked: true, health: m.idle(src)}
	}
	return m, nil
}

// Load reads the stored Sources. A Source whose secrets can't be decrypted (secret.key
// was lost or replaced) is kept with its other settings, disabled, with an error that says
// how to give it new ones.
func (m *Manager) Load(ctx context.Context) error {
	stored, err := m.store.DataSources(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range stored {
		if _, ok := m.entries[d.ID]; ok {
			continue
		}
		src := Source{ID: d.ID, Kind: d.Kind, Name: d.Name, Enabled: d.Enabled, Created: d.Created}
		e := &entry{src: src}
		k, known := m.kinds[d.Kind]
		var problem *loadProblem
		switch {
		case !known:
			src.Enabled, problem = false, &loadProblem{diagnosis.UnknownKind, fmt.Sprintf("This version of Flowmon doesn't know %q data sources.", d.Kind)}
		default:
			if src.Settings, e.lost, err = m.open(k, d.Settings); err != nil {
				src.Enabled, problem = false, &loadProblem{diagnosis.SecretsUnreadable, "Its passwords can't be decrypted (secret.key changed). Enter them again."}
				if allGenerated(e.lost) {
					problem.text = "Its key can't be decrypted (secret.key changed), so it is off. " + rotateHint
				}
				m.sourceLogger(d.Kind).Error("data source secrets can't be decrypted; it is off until they are replaced", "source", d.ID, "err", err)
			}
		}
		e.src = src
		e.health = m.idle(src)
		if problem != nil {
			t := m.now()
			e.health.State, e.health.Error, e.health.LastError = StateFailing, problem.text, &t
			e.health.Diagnosis = diagnosis.Of(problem)
			switch {
			case problem.code == diagnosis.UnknownKind:
				e.health.Diagnosis.Params = map[string]string{"kind": d.Kind}
			case allGenerated(e.lost):
				e.health.Diagnosis.Params = map[string]string{"generated": "true"}
			}
		}
		m.entries[d.ID] = e
	}
	return nil
}

// rotateHint is how a Source whose lost key Flowmon made works again.
const rotateHint = "Rotate the key, then turn the source on and give the sender the new key."

// allGenerated says whether what was lost is only keys that Flowmon made, which nobody can
// enter again.
func allGenerated(lost []Field) bool {
	return len(lost) > 0 && !slices.ContainsFunc(lost, func(f Field) bool { return !f.Generated })
}

// loadProblem is why a stored Source can't run as it is, worded by Flowmon.
type loadProblem struct {
	code diagnosis.Code
	text string
}

func (p *loadProblem) Error() string                 { return p.text }
func (p *loadProblem) DiagnosisCode() diagnosis.Code { return p.code }

// Start runs every enabled Source until ctx ends. Sources changed later start and stop
// as they change.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ctx = ctx
	for _, e := range m.entries {
		if e.src.Enabled {
			m.startLocked(e)
		}
	}
	go m.tickPush(ctx)
}

// Kinds describes the registered Kinds, by title.
func (m *Manager) Kinds() []KindInfo {
	out := make([]KindInfo, 0, len(m.kinds))
	for _, k := range m.kinds {
		out = append(out, infoOf(k))
	}
	slices.SortFunc(out, func(a, b KindInfo) int { return strings.Compare(a.Title, b.Title) })
	return out
}

// List returns every Source: those set by environment variables first, then the rest
// oldest first.
func (m *Manager) List() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, m.statusLocked(e))
	}
	slices.SortFunc(out, func(a, b Status) int {
		if a.Locked != b.Locked {
			if a.Locked {
				return -1
			}
			return 1
		}
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Get returns one Source.
func (m *Manager) Get(id string) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return Status{}, ErrNotFound
	}
	return m.statusLocked(e), nil
}

// Create stores a new Source and starts it if it is enabled. ID and Created are set here.
func (m *Manager) Create(ctx context.Context, src Source) (Status, error) {
	m.ops.Lock()
	defer m.ops.Unlock()
	k, ok := m.kinds[src.Kind]
	if !ok {
		return Status{}, ErrUnknownKind
	}
	if err := checkName(src.Name); err != nil {
		return Status{}, err
	}
	given := maps.Clone(src.Settings)
	if given == nil {
		given = Settings{}
	}
	keepGenerated(k, given, nil) // a key isn't chosen by the user
	generated, err := fillGenerated(k, given)
	if err != nil {
		return Status{}, err
	}
	s, err := normalize(k, given)
	if err != nil {
		return Status{}, err
	}
	src.ID, src.Settings, src.Created = newID(), s, m.now().UTC()
	if err := m.put(ctx, k, src); err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := &entry{src: src, health: m.idle(src)}
	m.entries[src.ID] = e
	if src.Enabled {
		m.startLocked(e)
	}
	st := m.statusLocked(e)
	st.Generated = generated
	return st, nil
}

// Update changes a Source's name, enabled state and settings, and restarts it. Its kind
// can't change. An empty secret setting keeps the stored one.
func (m *Manager) Update(ctx context.Context, id string, src Source) (Status, error) {
	m.ops.Lock()
	defer m.ops.Unlock()
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return Status{}, ErrNotFound
	}
	if e.locked {
		m.mu.Unlock()
		return Status{}, ErrLocked
	}
	prev, lost := e.src, e.lost
	m.mu.Unlock()

	k, ok := m.kinds[prev.Kind]
	if !ok {
		return Status{}, ErrUnknownKind
	}
	if err := checkName(src.Name); err != nil {
		return Status{}, err
	}
	s, err := keepSecrets(k, src.Settings, prev.Settings)
	if err == nil {
		keepGenerated(k, s, prev.Settings)
		err = checkLost(s, lost)
	}
	if err == nil {
		s, err = normalize(k, s)
	}
	if err != nil {
		return Status{}, err
	}
	next := Source{ID: id, Kind: prev.Kind, Name: src.Name, Enabled: src.Enabled, Settings: s, Created: prev.Created}
	if err := m.put(ctx, k, next); err != nil {
		return Status{}, err
	}

	m.mu.Lock()
	r := m.stopLocked(e)
	m.mu.Unlock()
	if r != nil {
		<-r.done
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e.src, e.health, e.lost = next, m.idle(next), nil
	if next.Enabled {
		m.startLocked(e)
	}
	return m.statusLocked(e), nil
}

// Rotate gives a Source new values for its generated secrets, restarts it, and returns
// them once in Status.Generated. The old ones stop working. A Source that is off stays off,
// also one that is off because its key was lost with secret.key.
func (m *Manager) Rotate(ctx context.Context, id string) (Status, error) {
	m.ops.Lock()
	defer m.ops.Unlock()
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return Status{}, ErrNotFound
	}
	if e.locked {
		m.mu.Unlock()
		return Status{}, ErrLocked
	}
	prev, lost := e.src, e.lost
	m.mu.Unlock()

	k, ok := m.kinds[prev.Kind]
	if !ok {
		return Status{}, ErrUnknownKind
	}
	s := maps.Clone(prev.Settings)
	for _, f := range infoOf(k).Fields {
		if f.Generated {
			delete(s, f.Key)
		}
	}
	generated, err := fillGenerated(k, s)
	if err != nil {
		return Status{}, err
	}
	if len(generated) == 0 {
		return Status{}, &InvalidError{Msg: infoOf(k).Title + " has no key to rotate."}
	}
	if err := checkLost(s, lost); err != nil {
		return Status{}, err
	}
	if s, err = normalize(k, s); err != nil {
		return Status{}, err
	}
	next := prev
	next.Settings = s
	if err := m.put(ctx, k, next); err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	r := m.stopLocked(e)
	m.mu.Unlock()
	if r != nil {
		<-r.done
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e.src, e.health, e.lost = next, m.idle(next), nil
	if next.Enabled {
		m.startLocked(e)
	}
	st := m.statusLocked(e)
	st.Generated = generated
	return st, nil
}

// Delete stops and removes a Source. What it collected stays until its retention ends.
func (m *Manager) Delete(ctx context.Context, id string) error {
	m.ops.Lock()
	defer m.ops.Unlock()
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	if e.locked {
		m.mu.Unlock()
		return ErrLocked
	}
	m.mu.Unlock()
	if err := m.store.DeleteDataSource(ctx, id); err != nil {
		return err
	}
	m.mu.Lock()
	r := m.stopLocked(e)
	delete(m.entries, id)
	m.mu.Unlock()
	if r != nil {
		<-r.done
	}
	return nil
}

// Test checks src's settings and connects once. With an id, src is an edit of that
// Source, so empty secret settings mean the stored ones.
func (m *Manager) Test(ctx context.Context, id string, src Source) (string, error) {
	kind := src.Kind
	var prev Settings
	var lost []Field
	if id != "" {
		m.mu.Lock()
		e, ok := m.entries[id]
		if ok {
			kind, prev, lost = e.src.Kind, e.src.Settings, e.lost
		}
		m.mu.Unlock()
		if !ok {
			return "", ErrNotFound
		}
	}
	k, ok := m.kinds[kind]
	if !ok {
		return "", ErrUnknownKind
	}
	s, err := keepSecrets(k, src.Settings, prev)
	if err == nil {
		keepGenerated(k, s, prev)
		_, err = fillGenerated(k, s) // a new Source has no key yet; this one is thrown away
	}
	if err == nil {
		err = checkLost(s, lost)
	}
	if err == nil {
		s, err = normalize(k, s)
	}
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	return k.Test(ctx, s)
}

// idle is the health of a Source that isn't running yet.
func (m *Manager) idle(src Source) Health {
	if src.Enabled {
		return Health{State: StateStarting, Since: m.now()}
	}
	return Health{State: StateDisabled, Since: m.now()}
}

func (m *Manager) statusLocked(e *entry) Status {
	st := Status{Source: e.src, Locked: e.locked, Health: e.health, SecretsSet: []string{}}
	st.Settings = maps.Clone(e.src.Settings)
	st.Health.Warnings = slices.Clone(e.health.Warnings)
	if k, ok := m.kinds[e.src.Kind]; ok {
		for _, f := range infoOf(k).Fields {
			if f.Type == FieldSecret {
				if st.Settings[f.Key] != "" {
					st.SecretsSet = append(st.SecretsSet, f.Key)
				}
				delete(st.Settings, f.Key)
			}
		}
	}
	return st
}

// startLocked runs e's Source. m.mu must be held, and e must not be running. Before
// Start, it does nothing: Start runs every enabled Source.
func (m *Manager) startLocked(e *entry) {
	if m.ctx == nil {
		return
	}
	k, ok := m.kinds[e.src.Kind]
	if !ok {
		return
	}
	m.gen++
	ctx, cancel := context.WithCancel(m.ctx)
	r := &run{gen: m.gen, cancel: cancel, done: make(chan struct{})}
	e.run = r
	src := e.src
	src.Settings = maps.Clone(e.src.Settings)
	rep := &reporter{m: m, id: src.ID, gen: r.gen, log: m.sourceLogger(src.Kind)}
	e.push = nil
	if infoOf(k).Push {
		e.push = newPushState(m.now(), quietAfter(src.Settings))
	}
	go func() {
		defer close(r.done)
		for {
			m.runOnce(ctx, k, src, rep)
			if ctx.Err() != nil {
				return
			}
			rep.Failed(errors.New("collection stopped unexpectedly; restarting"))
			select {
			case <-ctx.Done():
				return
			case <-time.After(m.restartDelay):
			}
		}
	}()
}

// runOnce runs k once, turning a panic into a failure so one Kind can't stop Flowmon.
func (m *Manager) runOnce(ctx context.Context, k Kind, src Source, rep *reporter) {
	defer func() {
		if p := recover(); p != nil {
			m.sourceLogger(src.Kind).Error("data source panicked", "source", src.ID, "kind", src.Kind, "panic", p)
			rep.Failed(fmt.Errorf("internal error: %v", p))
		}
	}()
	k.Run(ctx, src, rep)
}

// stopLocked cancels e's run, if any, and returns it so the caller can wait for it
// without holding m.mu.
func (m *Manager) stopLocked(e *entry) *run {
	r := e.run
	if r != nil {
		r.cancel()
		e.run = nil
	}
	return r
}

// put stores src with its secrets sealed.
func (m *Manager) put(ctx context.Context, k Kind, src Source) error {
	sealed := maps.Clone(src.Settings)
	for _, f := range infoOf(k).Fields {
		if f.Type != FieldSecret {
			continue
		}
		v, err := m.box.Seal(sealed[f.Key])
		if err != nil {
			return err
		}
		sealed[f.Key] = v
	}
	js, err := json.Marshal(sealed)
	if err != nil {
		return err
	}
	return m.store.PutDataSource(ctx, flowstore.DataSource{ID: src.ID, Kind: src.Kind, Name: src.Name,
		Enabled: src.Enabled, Settings: string(js), Created: src.Created})
}

// open reads stored settings and decrypts their secrets. With an error it returns the
// settings it could read, and the secrets it couldn't.
func (m *Manager) open(k Kind, stored string) (Settings, []Field, error) {
	s := Settings{}
	if err := json.Unmarshal([]byte(stored), &s); err != nil {
		return Settings{}, nil, err
	}
	if s == nil {
		s = Settings{}
	}
	var lost []Field
	var failed error
	for _, f := range infoOf(k).Fields {
		if f.Type != FieldSecret {
			continue
		}
		v, err := m.box.Open(s[f.Key])
		if err != nil {
			lost, failed = append(lost, f), err
			delete(s, f.Key)
			continue
		}
		s[f.Key] = v
	}
	return s, lost, failed
}

// reporter records one run's reports. Reports from a run that was stopped are dropped,
// so a slow poll finishing after an edit can't overwrite the new run's health.
type reporter struct {
	m   *Manager
	id  string
	gen uint64
	log *slog.Logger
}

// sourceLogger is the logger of one kind of Data Source: its records carry the component
// "datasource.<kind>", so System logs can filter by it.
func (m *Manager) sourceLogger(kind string) *slog.Logger {
	return m.logger.With("component", "datasource."+kind)
}

func (r *reporter) update(f func(h *Health, now time.Time)) {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	e, ok := r.m.entries[r.id]
	if !ok || e.run == nil || e.run.gen != r.gen {
		return
	}
	f(&e.health, r.m.now())
}

func (r *reporter) Succeeded(detail string) {
	r.log.Debug("data source poll succeeded", "source", r.id, "detail", detail)
	r.update(func(h *Health, now time.Time) {
		if h.State != StateOK {
			h.State, h.Since = StateOK, now
		}
		h.LastSuccess, h.Detail = &now, detail
		r.m.entries[r.id].push.clearQuiet()
	})
}

func (r *reporter) Failed(err error) {
	r.log.Debug("data source poll failed", "source", r.id, "err", err)
	r.update(func(h *Health, now time.Time) {
		if h.State != StateFailing {
			h.State, h.Since = StateFailing, now
		}
		h.LastError, h.Error = &now, err.Error()
		h.Diagnosis = r.m.diagnoseLocked(r.id, err)
		r.m.entries[r.id].push.clearQuiet()
	})
}

// diagnoseLocked classifies a failure of Source id. A port it can't bind is named with
// the other Source that listens on it, if one does. m.mu must be held.
func (m *Manager) diagnoseLocked(id string, err error) *diagnosis.Diagnosis {
	d := diagnosis.Of(err)
	if d.Code != diagnosis.PortInUse {
		return d
	}
	port, perr := strconv.Atoi(d.Params["port"])
	if perr != nil {
		return d
	}
	var owners []*entry
	for oid, e := range m.entries {
		if oid != id && e.src.Enabled && m.listensOn(e.src, d.Params["proto"], port) {
			owners = append(owners, e)
		}
	}
	if len(owners) == 0 {
		return d
	}
	// The Source that has the port is one not failing for lack of a port; among equals,
	// the oldest.
	clash := func(e *entry) bool {
		return e.health.Diagnosis != nil && e.health.Diagnosis.Code == diagnosis.PortInUse
	}
	owner := slices.MinFunc(owners, func(a, b *entry) int {
		if clash(a) != clash(b) {
			if clash(a) {
				return 1
			}
			return -1
		}
		return a.src.Created.Compare(b.src.Created)
	})
	d.Params["owner_source_id"], d.Params["owner_source_name"] = owner.src.ID, owner.src.Name
	// The kind, for a link to the Source and to name it: "your Syslog source".
	d.Params["owner_source_kind"], d.Params["owner_source_kind_title"] = owner.src.Kind, infoOf(m.kinds[owner.src.Kind]).Title
	return d
}

// listensOn says whether src listens on port over proto.
func (m *Manager) listensOn(src Source, proto string, port int) bool {
	l, ok := m.kinds[src.Kind].(Listener)
	return ok && slices.Contains(l.Listens(src.Settings), Port{Proto: proto, Port: port})
}

func (r *reporter) Received(n int) {
	r.update(func(h *Health, now time.Time) { r.m.entries[r.id].push.received(h, n, now) })
}

func (r *reporter) Warn(warnings []string) {
	r.update(func(h *Health, _ time.Time) { h.Warnings = slices.Clone(warnings) })
}

// checkEnabledBy makes sure each field's EnabledBy names a switch listed before it.
func checkEnabledBy(info KindInfo) error {
	bools := map[string]bool{}
	for _, f := range info.Fields {
		if f.EnabledBy != "" && !bools[f.EnabledBy] {
			return fmt.Errorf("data source kind %s: field %s is enabled by %q, which is no switch listed before it", info.Name, f.Key, f.EnabledBy)
		}
		if f.Type == FieldBool {
			bools[f.Key] = true
		}
	}
	return nil
}

// normalize keeps only k's fields, fills defaults, checks required fields and types, then
// asks k.
func normalize(k Kind, in Settings) (Settings, error) {
	out := Settings{}
	for _, f := range infoOf(k).Fields {
		v := strings.TrimSpace(in[f.Key])
		if f.Type == FieldSecret {
			v = in[f.Key] // passwords may start or end with spaces
		}
		if v == "" {
			v = f.Default
		}
		switch {
		case v == "" && f.Required:
			return nil, &InvalidError{Field: f.Key, Msg: f.Label + " is required."}
		case v == "":
		case f.Type == FieldBool:
			switch strings.ToLower(v) {
			case "true", "1", "yes", "on":
				v = "true"
			case "false", "0", "no", "off":
				v = "false"
			default:
				return nil, &InvalidError{Field: f.Key, Msg: f.Label + " must be true or false."}
			}
		case f.Type == FieldSelect && !slices.Contains(f.Options, v):
			return nil, &InvalidError{Field: f.Key, Msg: f.Label + " must be one of " + strings.Join(f.Options, ", ") + "."}
		case f.Type == FieldURL:
			u, err := url.Parse(v)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, &InvalidError{Field: f.Key, Msg: f.Label + " must be an http:// or https:// address."}
			}
			if strings.Contains(u.EscapedPath()+u.RawQuery+u.EscapedFragment(), "@") {
				// A #, / or ? in the login ended the host there, and errors name the host.
				return nil, &InvalidError{Field: f.Key, Msg: f.Label + " can't have an @ after the host. Percent-encode special characters in a login, such as %23 for #."}
			}
			v = strings.TrimRight(v, "/")
		}
		if f.Key == QuietAfterKey && v != "" && infoOf(k).Push {
			if _, err := ParseQuietAfter(v); err != nil {
				return nil, &InvalidError{Field: f.Key, Msg: f.Label + " " + err.Error() + "."}
			}
			v = strings.ToLower(v)
		}
		if v != "" {
			out[f.Key] = v
		}
	}
	if err := k.Validate(out); err != nil {
		var inv *InvalidError
		if !errors.As(err, &inv) {
			err = &InvalidError{Msg: err.Error()}
		}
		return nil, err
	}
	return out, nil
}

// fillGenerated gives every Generated field of k that s leaves empty a new random value,
// and returns the new values by key.
func fillGenerated(k Kind, s Settings) (map[string]string, error) {
	var out map[string]string
	for _, f := range infoOf(k).Fields {
		if !f.Generated || s[f.Key] != "" {
			continue
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string]string{}
		}
		out[f.Key] = "flm_" + base64.RawURLEncoding.EncodeToString(b)
		s[f.Key] = out[f.Key]
	}
	return out, nil
}

// keepGenerated puts prev's value back for each Generated field, whatever the caller sent.
func keepGenerated(k Kind, s, prev Settings) {
	for _, f := range infoOf(k).Fields {
		if f.Generated {
			s[f.Key] = prev[f.Key]
		}
	}
}

// keepSecrets fills empty secret settings in next from prev, as long as next connects
// to the same Endpoint as prev. With another Endpoint, a secret prev had has to be
// entered again; one that next doesn't use is dropped.
func keepSecrets(k Kind, next, prev Settings) (Settings, error) {
	out := maps.Clone(next)
	if out == nil {
		out = Settings{}
	}
	var moved *Field
	for _, f := range infoOf(k).Fields {
		if f.Endpoint && endpointText(f, out[f.Key]) != endpointText(f, prev[f.Key]) {
			moved = &f
			break
		}
	}
	for _, f := range infoOf(k).Fields {
		if f.Type != FieldSecret || out[f.Key] != "" || prev[f.Key] == "" {
			continue
		}
		if moved != nil && !f.usedBy(out) {
			continue
		}
		if moved != nil {
			return nil, &InvalidError{Field: f.Key, Msg: fmt.Sprintf("%s changed, so enter %s again.", moved.Label, f.Label)}
		}
		out[f.Key] = prev[f.Key]
	}
	return out, nil
}

func (f Field) usedBy(s Settings) bool { return f.Used == nil || f.Used(s) }

// checkLost makes sure s has a new value for each secret that was lost and that s uses, so
// that a Source that needs a password isn't saved without one.
func checkLost(s Settings, lost []Field) error {
	for _, f := range lost {
		switch {
		case s[f.Key] != "" || !f.usedBy(s):
		case f.Generated:
			return &InvalidError{Field: f.Key, Msg: "The key can't be decrypted (secret.key changed). " + rotateHint}
		default:
			return &InvalidError{Field: f.Key, Msg: "secret.key changed, so enter " + f.Label + " again."}
		}
	}
	return nil
}

// endpointText is an Endpoint setting as normalize stores it, for comparison.
func endpointText(f Field, v string) string {
	v = strings.TrimSpace(v)
	switch f.Type {
	case FieldURL:
		v = strings.TrimRight(v, "/")
	case FieldBool:
		if v == "" {
			v = f.Default
		}
		switch strings.ToLower(v) {
		case "true", "1", "yes", "on":
			return "true"
		}
		return "false"
	}
	return v
}

func checkName(name string) error {
	if strings.TrimSpace(name) == "" {
		return &InvalidError{Field: "name", Msg: "Name is required."}
	}
	if len(name) > 100 {
		return &InvalidError{Field: "name", Msg: "Name is too long (at most 100 characters)."}
	}
	return nil
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
