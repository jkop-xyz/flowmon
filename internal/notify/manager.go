package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/secret"
)

// Store keeps Channels. *flowstore.Store implements it.
type Store interface {
	NotificationChannels(ctx context.Context) ([]flowstore.NotificationChannel, error)
	PutNotificationChannel(ctx context.Context, c flowstore.NotificationChannel) error
	DeleteNotificationChannel(ctx context.Context, id string) error
}

// ErrNotFound is returned for an id that isn't a Channel.
var ErrNotFound = errors.New("no such notification channel")

// Options configure a Manager.
type Options struct {
	Store Store
	Box   *secret.Box
	// Version fills the User-Agent, "flowmon/<version>".
	Version string
	// PublicURL returns the Public URL in effect, "" when unset.
	PublicURL func() string
	// Client sends the messages of shared Channels; nil gets a client with a 10 second
	// timeout.
	Client *http.Client
	// PersonalClient sends the messages of personal Channels; nil gets one that reaches
	// only public addresses.
	PersonalClient *http.Client
	Logger         *slog.Logger
	Now            func() time.Time
}

// Input is a Channel as the user edits it.
type Input struct {
	Kind     Kind
	Name     string
	Enabled  bool
	Settings map[string]string
	// Secrets are the secret fields to change. A secret that is absent keeps its stored
	// value; an empty one clears it.
	Secrets map[string]string
}

// TestResult is the outcome of the last test of a Channel since Flowmon started.
type TestResult struct {
	At      time.Time `json:"at"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
	// Diagnosis is a failure classified, for the UI to word.
	Diagnosis *diagnosis.Diagnosis `json:"diagnosis,omitempty"`
}

// Status is a Channel as shown to the user. Secrets are never in it.
type Status struct {
	ID       string            `json:"id"`
	Kind     Kind              `json:"kind"`
	KindName string            `json:"kindName"`
	Name     string            `json:"name"`
	Enabled  bool              `json:"enabled"`
	Settings map[string]string `json:"settings"`
	// Owner is the id of the user a personal Channel belongs to; empty for a shared one.
	// Shared lists leave personal Channels out.
	Owner string `json:"owner,omitempty"`
	// SecretsSet lists the secret fields that have a value.
	SecretsSet []string `json:"secretsSet"`
	// Problem says why the Channel can't be used, such as undecryptable secrets.
	Problem  string      `json:"problem,omitempty"`
	LastTest *TestResult `json:"lastTest,omitempty"`
	Created  time.Time   `json:"created"`
	Updated  time.Time   `json:"updated"`
}

type entry struct {
	id, name, owner  string
	kind             Kind
	enabled          bool
	settings         map[string]string
	secrets          map[string]string
	problem          string
	lastTest         *TestResult
	created, updated time.Time
}

// Manager stores Channels and tests them. Channels are built for each send from the
// stored settings, so there is nothing to start or stop.
type Manager struct {
	store     Store
	box       *secret.Box
	logger    *slog.Logger
	now       func() time.Time
	client    *http.Client
	personal  *http.Client
	userAgent string
	publicURL func() string

	mu      sync.Mutex
	entries map[string]*entry
	created func(ctx context.Context, id string)
	// tried is each owner's last test of settings not yet saved: saving those settings
	// keeps its result, so a Channel tested in its dialog shows it was tested.
	tried map[string]triedInput
}

// triedInput is a test of unsaved settings, by what it sent through.
type triedInput struct {
	fingerprint string
	result      TestResult
}

// fingerprint identifies what a Channel sends through: its kind, settings and secrets.
func fingerprint(kind Kind, settings, secrets map[string]string) string {
	// Maps marshal in key order, so the same settings give the same text.
	b, _ := json.Marshal([]any{kind, settings, secrets})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// takeTried returns the result of the owner's last test of exactly these settings, once.
func (m *Manager) takeTried(owner string, kind Kind, settings, secrets map[string]string) *TestResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tried[owner]
	if !ok || t.fingerprint != fingerprint(kind, settings, secrets) {
		return nil
	}
	delete(m.tried, owner)
	return &t.result
}

// New returns a Manager with no Channels; Load reads the stored ones.
func New(opts Options) *Manager {
	m := &Manager{store: opts.Store, box: opts.Box, logger: opts.Logger, now: opts.Now, client: opts.Client, personal: opts.PersonalClient,
		publicURL: opts.PublicURL, userAgent: "flowmon/" + opts.Version, entries: map[string]*entry{}, tried: map[string]triedInput{}}
	if m.logger == nil {
		m.logger = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.client == nil {
		m.client = NewClient()
	}
	if m.personal == nil {
		m.personal = newPersonalClient()
	}
	if m.publicURL == nil {
		m.publicURL = func() string { return "" }
	}
	return m
}

// Load reads the stored Channels. A Channel whose secrets can't be decrypted (secret.key
// was replaced) or of a kind this version doesn't know is kept, disabled, with a problem.
// A setting that has since become a secret, such as the ntfy topic, is sealed.
func (m *Manager) Load(ctx context.Context) error {
	stored, err := m.store.NotificationChannels(ctx)
	if err != nil {
		return err
	}
	var resealed []*entry
	m.mu.Lock()
	for _, c := range stored {
		e := &entry{id: c.ID, name: c.Name, owner: c.Owner, kind: Kind(c.Kind), enabled: c.Enabled, created: c.Created, updated: c.Updated}
		if _, known := kinds[e.kind]; !known {
			e.enabled, e.problem = false, fmt.Sprintf("This version of Flowmon doesn't know %q channels.", c.Kind)
		}
		if err := json.Unmarshal([]byte(c.Settings), &e.settings); err != nil {
			e.enabled, e.problem = false, "Its settings are unreadable."
			m.logger.Error("notification channel settings are unreadable", "channel", c.ID, "err", err)
		}
		if e.secrets, err = m.open(c.Secrets); err != nil {
			e.enabled, e.problem = false, "Its secrets can't be decrypted (secret.key changed). Enter them again."
			e.secrets = nil
			m.logger.Error("notification channel secrets can't be decrypted; it is off until they are entered again", "channel", c.ID, "err", err)
		}
		if e.secrets != nil && e.moveSecretSettings() {
			resealed = append(resealed, e)
		}
		m.entries[c.ID] = e
	}
	m.mu.Unlock()
	for _, e := range resealed {
		if _, err := m.save(ctx, e); err != nil {
			m.logger.Error("sealing a notification channel setting that is now a secret", "channel", e.id, "err", err)
		}
	}
	return nil
}

// moveSecretSettings moves the settings that are secrets of e's kind to its secrets, and
// says whether there were any. A secret already set wins.
func (e *entry) moveSecretSettings() bool {
	spec, moved := kinds[e.kind], false
	for k, v := range e.settings {
		if spec.field(k).Type != FieldSecret {
			continue
		}
		if _, ok := e.secrets[k]; !ok {
			e.secrets[k] = v
		}
		delete(e.settings, k)
		moved = true
	}
	return moved
}

// Kinds describes the kinds a Channel can be.
func (m *Manager) Kinds() []KindInfo { return Kinds() }

// List returns every Channel, personal ones too, oldest first. It is for sending; what a
// user is shown comes from ListFor.
func (m *Manager) List() []Status { return m.list(func(*entry) bool { return true }) }

// ListFor returns the Channels owned by owner, oldest first; "" is the shared ones.
func (m *Manager) ListFor(owner string) []Status {
	return m.list(func(e *entry) bool { return e.owner == owner })
}

func (m *Manager) list(keep func(*entry) bool) []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.entries))
	for _, e := range m.entries {
		if keep(e) {
			out = append(out, e.status())
		}
	}
	slices.SortFunc(out, func(a, b Status) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// OnCreate makes f run after each Channel is created.
func (m *Manager) OnCreate(f func(ctx context.Context, id string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.created = f
}

// Create validates and stores a new shared Channel.
func (m *Manager) Create(ctx context.Context, in Input) (Status, error) {
	return m.CreateFor(ctx, "", in)
}

// CreateFor validates and stores a new Channel owned by owner, a user's id; "" is a shared
// one. A personal Channel can be any kind but email: a user's email address is reached
// through the admin's SMTP Channel, so a user never enters SMTP credentials.
func (m *Manager) CreateFor(ctx context.Context, owner string, in Input) (Status, error) {
	if owner != "" && in.Kind == KindEmail {
		return Status{}, invalid("kind", "your email address is set on your profile; add a Channel of another kind")
	}
	settings, secrets, err := checkInput(in, nil, nil)
	if err != nil {
		return Status{}, err
	}
	now := m.now().UTC()
	e := &entry{id: newID(), name: strings.TrimSpace(in.Name), owner: owner, kind: in.Kind, enabled: in.Enabled,
		settings: settings, secrets: secrets, created: now, updated: now, lastTest: m.takeTried(owner, in.Kind, settings, secrets)}
	st, err := m.save(ctx, e)
	if err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	created := m.created
	m.mu.Unlock()
	// A personal Channel is nobody's Recipient but its owner's.
	if created != nil && owner == "" {
		created(ctx, e.id)
	}
	return st, nil
}

// Update replaces a Channel's name, enabled flag and settings. Secrets in Input.Secrets
// replace or clear stored ones; the rest are kept. The kind can't change.
func (m *Manager) Update(ctx context.Context, id string, in Input) (Status, error) {
	return m.UpdateFor(ctx, "", id, in)
}

// UpdateFor is Update for a Channel owned by owner. A Channel of another owner is not found.
func (m *Manager) UpdateFor(ctx context.Context, owner, id string, in Input) (Status, error) {
	m.mu.Lock()
	old, ok := m.entries[id]
	if !ok || old.owner != owner {
		m.mu.Unlock()
		return Status{}, ErrNotFound
	}
	storedSettings, stored := old.settings, old.secrets
	kind, created := old.kind, old.created
	m.mu.Unlock()
	if in.Kind != "" && in.Kind != kind {
		return Status{}, invalid("kind", "the kind of a channel can't change; add a new one")
	}
	in.Kind = kind
	settings, secrets, err := checkInput(in, storedSettings, stored)
	if err != nil {
		return Status{}, err
	}
	e := &entry{id: id, name: strings.TrimSpace(in.Name), owner: owner, kind: kind, enabled: in.Enabled,
		settings: settings, secrets: secrets, created: created, updated: m.now().UTC(), lastTest: m.takeTried(owner, kind, settings, secrets)}
	return m.save(ctx, e)
}

// Delete removes a shared Channel.
func (m *Manager) Delete(ctx context.Context, id string) error { return m.DeleteFor(ctx, "", id) }

// DeleteFor removes a Channel owned by owner. A Channel of another owner is not found.
func (m *Manager) DeleteFor(ctx context.Context, owner, id string) error {
	m.mu.Lock()
	e, ok := m.entries[id]
	m.mu.Unlock()
	if !ok || e.owner != owner {
		return ErrNotFound
	}
	if err := m.store.DeleteNotificationChannel(ctx, id); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.entries, id)
	m.mu.Unlock()
	return nil
}

// Test sends "Test from Flowmon" through a stored shared Channel, enabled or not, and keeps
// the result. The error is the far end's answer, or why the send couldn't be made.
func (m *Manager) Test(ctx context.Context, id string) error { return m.TestFor(ctx, "", id) }

// TestFor is Test for a Channel owned by owner. A Channel of another owner is not found.
func (m *Manager) TestFor(ctx context.Context, owner, id string) error {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok || e.owner != owner {
		m.mu.Unlock()
		return ErrNotFound
	}
	problem, kind, settings, secrets := e.problem, e.kind, maps.Clone(e.settings), maps.Clone(e.secrets)
	m.mu.Unlock()
	var err error
	if problem != "" {
		err = errors.New(problem)
	} else {
		err = m.send(ctx, owner, kind, settings, secrets)
	}
	res := testResult(m.now(), err)
	m.mu.Lock()
	if e, ok := m.entries[id]; ok {
		e.lastTest = &res
	}
	m.mu.Unlock()
	return err
}

// TestInput sends the test through settings that aren't saved. With an id, secrets that
// are absent from in come from that Channel, if it still connects to the same place.
func (m *Manager) TestInput(ctx context.Context, id string, in Input) error {
	return m.TestInputFor(ctx, "", id, in)
}

// TestInputFor is TestInput for a Channel owned by owner.
func (m *Manager) TestInputFor(ctx context.Context, owner, id string, in Input) error {
	if owner != "" && in.Kind == KindEmail {
		return invalid("kind", "your email address is set on your profile; add a Channel of another kind")
	}
	var storedSettings, stored map[string]string
	if id != "" {
		m.mu.Lock()
		e, ok := m.entries[id]
		ok = ok && e.owner == owner
		var kind Kind
		if ok {
			storedSettings, stored, kind = e.settings, e.secrets, e.kind
		}
		m.mu.Unlock()
		if !ok {
			return ErrNotFound
		}
		if in.Kind != "" && in.Kind != kind {
			return invalid("kind", "the kind of a channel can't change; add a new one")
		}
		in.Kind = kind
	}
	settings, secrets, err := checkInput(in, storedSettings, stored)
	if err != nil {
		return err
	}
	err = m.send(ctx, owner, in.Kind, settings, secrets)
	m.mu.Lock()
	m.tried[owner] = triedInput{fingerprint(in.Kind, settings, secrets), testResult(m.now(), err)}
	m.mu.Unlock()
	return err
}

// testResult is what a test that ended with err says.
func testResult(at time.Time, err error) TestResult {
	res := TestResult{At: at.UTC(), OK: err == nil, Message: "Sent.", Diagnosis: diagnosis.Of(err)}
	if err != nil {
		res.Message = err.Error()
	}
	return res
}

// send sends the test message. owner is the Channel's owner, "" for a shared one.
func (m *Manager) send(ctx context.Context, owner string, kind Kind, settings, secrets map[string]string) error {
	pub := m.publicURL()
	ch, err := m.channel(owner, kind, settings, secrets, pub)
	if err != nil {
		return err
	}
	msg := Message{Title: "Test from Flowmon", Body: "If you can read this, this channel works.", Priority: Normal}
	if pub != "" {
		msg.Link = pub + "/notifications/channels"
	}
	return ch.Send(ctx, msg)
}

// channel builds a Channel of owner, "" for a shared one. A personal Channel sends through
// the client that reaches only public addresses, and its errors say only that it failed.
func (m *Manager) channel(owner string, kind Kind, settings, secrets map[string]string, pub string) (Channel, error) {
	env := Env{Client: m.client, UserAgent: m.userAgent, PublicURL: pub}
	if owner != "" {
		env.Client, env.Personal = m.personal, true
	}
	return kinds[kind].New(settings, secrets, env)
}

// checkInput validates in against its kind and merges its secrets over stored ones, the
// secrets of a Channel whose settings were storedSettings. A stored secret is kept only
// while the Channel connects where it did; when it moves, each has to be entered again
// or cleared.
func checkInput(in Input, storedSettings, stored map[string]string) (map[string]string, map[string]string, error) {
	spec, ok := kinds[in.Kind]
	if !ok {
		return nil, nil, invalid("kind", "unknown kind %q", in.Kind)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, nil, invalid("name", "give the channel a name")
	}
	if len([]rune(name)) > 80 {
		return nil, nil, invalid("name", "the name is at most 80 characters")
	}
	in = formerSettingsAsSecrets(in, spec)
	for k := range in.Secrets {
		if spec.field(k).Type != FieldSecret {
			return nil, nil, invalid(k, "%s has no secret %q", spec.Name, k)
		}
	}
	merged := maps.Clone(stored)
	if merged == nil {
		merged = map[string]string{}
	}
	for k, v := range in.Secrets {
		if strings.TrimSpace(v) == "" {
			delete(merged, k)
		} else {
			merged[k] = v
		}
	}
	// A stored secret of a field the kind no longer has would fail the check below.
	for k := range merged {
		if spec.field(k).Type != FieldSecret {
			delete(merged, k)
		}
	}
	settings, secrets, err := spec.prepare(in.Settings, merged)
	if err != nil {
		return nil, nil, err
	}
	if moved := spec.moved(settings, storedSettings); moved != nil {
		for _, f := range spec.Fields {
			if _, entered := in.Secrets[f.Key]; f.Type == FieldSecret && stored[f.Key] != "" && !entered {
				return nil, nil, invalid(f.Key, "%s changed, so enter %s again", moved.Label, f.Label)
			}
		}
	}
	return settings, secrets, nil
}

// formerSettings are fields that used to be settings and are now secrets.
var formerSettings = []string{"topic"}

// formerSettingsAsSecrets moves each of formerSettings that in sends as a setting, and not
// also as a secret, to its secrets, as if entered there. Deprecated: it keeps scripts
// written before 2.6.1 working, and goes in a later release.
func formerSettingsAsSecrets(in Input, spec KindSpec) Input {
	for _, k := range formerSettings {
		v, inSettings := in.Settings[k]
		_, inSecrets := in.Secrets[k]
		if !inSettings || inSecrets || spec.field(k).Type != FieldSecret {
			continue
		}
		in.Settings, in.Secrets = maps.Clone(in.Settings), maps.Clone(in.Secrets)
		if in.Secrets == nil {
			in.Secrets = map[string]string{}
		}
		in.Secrets[k] = v
		delete(in.Settings, k)
	}
	return in
}

// save stores e, sealing its secrets, and makes it current.
func (m *Manager) save(ctx context.Context, e *entry) (Status, error) {
	settings, err := json.Marshal(e.settings)
	if err != nil {
		return Status{}, err
	}
	sealed := make(map[string]string, len(e.secrets))
	for k, v := range e.secrets {
		if sealed[k], err = m.box.Seal(v); err != nil {
			return Status{}, err
		}
	}
	secrets, err := json.Marshal(sealed)
	if err != nil {
		return Status{}, err
	}
	err = m.store.PutNotificationChannel(ctx, flowstore.NotificationChannel{ID: e.id, Kind: string(e.kind), Name: e.name,
		Enabled: e.enabled, Settings: string(settings), Secrets: string(secrets), Owner: e.owner, Created: e.created, Updated: e.updated})
	if err != nil {
		return Status{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// The last test stays only while the Channel sends through what it tested.
	if old, ok := m.entries[e.id]; ok && e.lastTest == nil &&
		fingerprint(old.kind, old.settings, old.secrets) == fingerprint(e.kind, e.settings, e.secrets) {
		e.lastTest = old.lastTest
	}
	m.entries[e.id] = e
	return e.status(), nil
}

func (m *Manager) open(sealed string) (map[string]string, error) {
	var raw map[string]string
	if err := json.Unmarshal([]byte(sealed), &raw); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		plain, err := m.box.Open(v)
		if err != nil {
			return nil, err
		}
		out[k] = plain
	}
	return out, nil
}

func (e *entry) status() Status {
	set := make([]string, 0, len(e.secrets))
	for k := range e.secrets {
		set = append(set, k)
	}
	slices.Sort(set)
	name := string(e.kind)
	if spec, ok := kinds[e.kind]; ok {
		name = spec.Name
	}
	// A setting that is now a secret is still among the settings of a Channel whose
	// secrets couldn't be decrypted, so it wasn't sealed on load. It isn't shown.
	settings := maps.Clone(e.settings)
	if settings == nil {
		settings = map[string]string{}
	}
	maps.DeleteFunc(settings, func(k, _ string) bool { return kinds[e.kind].field(k).Type == FieldSecret })
	st := Status{ID: e.id, Owner: e.owner, Kind: e.kind, KindName: name, Name: e.name, Enabled: e.enabled, Settings: settings,
		SecretsSet: set, Problem: e.problem, Created: e.created, Updated: e.updated}
	if e.lastTest != nil {
		t := *e.lastTest
		st.LastTest = &t
	}
	return st
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// DeleteOwnedBy removes every personal Channel whose owner is not in keep: the Channels of
// users that no longer exist.
func (m *Manager) DeleteOwnedBy(ctx context.Context, keep map[string]bool) error {
	m.mu.Lock()
	var gone []*entry
	for _, e := range m.entries {
		if e.owner != "" && !keep[e.owner] {
			gone = append(gone, e)
		}
	}
	m.mu.Unlock()
	for _, e := range gone {
		if err := m.DeleteFor(ctx, e.owner, e.id); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}
