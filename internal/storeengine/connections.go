package storeengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// Row is a stored connection. Settings is a JSON object of Values whose secret fields
// are sealed.
type Row struct {
	ID       string
	Name     string
	Engine   string
	Settings string
	Created  time.Time
}

// Store keeps connections in the Flow Store's local state, so they are known at start
// before anything connects. *flowstore.Store implements it.
type Store interface {
	StorageConnections(ctx context.Context) ([]Row, error)
	PutStorageConnection(ctx context.Context, r Row) error
	DeleteStorageConnection(ctx context.Context, id string) error
}

// Sealer encrypts secrets at rest. *secret.Box implements it.
type Sealer interface {
	Seal(plaintext string) (string, error)
	Open(sealed string) (string, error)
}

// Errors the HTTP layer turns into answers.
var (
	ErrNotFound = errors.New("no such connection")
	// ErrLocked is a change to a connection the environment sets.
	ErrLocked = errors.New("this connection is set by environment variables, so it can't be changed here")
	// ErrInUse is removing a connection that a store uses or is moving to or from.
	ErrInUse = errors.New("a store uses this connection, or keeps an old copy on it, so it can't be removed")
)

// Connection is a connection as the UI sees it. Secret values are never included.
type Connection struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Engine string `json:"engine"`
	Values Values `json:"values"`
	// SecretsSet lists the secret fields that have a value.
	SecretsSet []string `json:"secretsSet"`
	// FromEnv marks a connection set by FLOWMON_<ENGINE>_* variables: it wins over any
	// saved connection of its engine, and it is read-only.
	FromEnv bool `json:"fromEnv"`
	// Problem says why the stored settings can't be used, such as secrets that no
	// longer decrypt.
	Problem string `json:"problem,omitempty"`
}

// Connections are the connections to external engines: those saved in Settings, and
// those the environment sets.
type Connections struct {
	reg   *Registry
	store Store
	box   Sealer
	env   map[string]Connection // by engine name
	vals  map[string]Values     // the environment's full values, secrets included
	inUse func(id string) bool
}

// Guard sets what says a connection is in use by a store, which Delete then refuses to remove.
func (c *Connections) Guard(inUse func(id string) bool) { c.inUse = inUse }

// NewConnections reads the environment (lookup is os.LookupEnv in the program) and
// returns the connections. A secret field also reads <variable>_FILE. Settings in the
// environment that don't pass the engine's checks are an error, so a typo stops the
// start instead of hiding.
func NewConnections(reg *Registry, store Store, box Sealer, lookup func(string) (string, bool)) (*Connections, error) {
	c := &Connections{reg: reg, store: store, box: box, env: map[string]Connection{}, vals: map[string]Values{}}
	for _, e := range reg.Engines() {
		in, found, err := envValues(e, lookup)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		v, err := e.Resolve(in)
		if err != nil {
			return nil, fmt.Errorf("%s%s: %w", e.EnvPrefix(), strings.ToUpper(invalidField(err)), err)
		}
		c.env[e.Name] = view(e, e.Name, e.Label+" (environment)", v, true)
		c.vals[e.Name] = v
	}
	return c, nil
}

func invalidField(err error) string {
	var inv *InvalidError
	if errors.As(err, &inv) {
		return inv.Field
	}
	return ""
}

func envValues(e Engine, lookup func(string) (string, bool)) (Values, bool, error) {
	in := Values{}
	found := false
	for _, f := range e.Fields {
		name := e.EnvPrefix() + strings.ToUpper(f.Key)
		if v, ok := lookup(name); ok && strings.TrimSpace(v) != "" {
			in[f.Key], found = v, true
			continue
		}
		if !f.Secret {
			continue
		}
		path, ok := lookup(name + "_FILE")
		if !ok || strings.TrimSpace(path) == "" {
			continue
		}
		b, err := os.ReadFile(strings.TrimSpace(path))
		if err != nil {
			return nil, false, fmt.Errorf("%s_FILE: %w", name, err)
		}
		in[f.Key], found = strings.TrimRight(string(b), "\r\n"), true
	}
	return in, found, nil
}

func view(e Engine, id, name string, v Values, fromEnv bool) Connection {
	out := Connection{ID: id, Name: name, Engine: e.Name, Values: Values{}, SecretsSet: []string{}, FromEnv: fromEnv}
	for _, f := range e.Fields {
		switch {
		case !f.Secret:
			out.Values[f.Key] = v[f.Key]
		case v[f.Key] != "":
			out.SecretsSet = append(out.SecretsSet, f.Key)
		}
	}
	return out
}

// Registry returns the engines connections can be made to.
func (c *Connections) Registry() *Registry { return c.reg }

// List returns the connections: each engine's environment connection, then the saved
// ones of the engines the environment doesn't set, oldest first.
func (c *Connections) List(ctx context.Context) ([]Connection, error) {
	out := []Connection{}
	for _, e := range c.reg.Engines() {
		if v, ok := c.env[e.Name]; ok {
			out = append(out, v)
		}
	}
	rows, err := c.store.StorageConnections(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		e, ok := c.reg.Engine(r.Engine)
		// While the environment sets an engine its saved connections are ignored, unless a
		// store still uses one: that one keeps working and shows, so it can be seen and
		// moved away from.
		if !ok || (c.locked(r.Engine) && !c.used(r.ID)) {
			continue
		}
		v, err := c.open(e, r)
		conn := view(e, r.ID, r.Name, v, false)
		if err != nil {
			conn.Problem = "Its password can't be decrypted (secret.key changed). Add the connection again."
		}
		out = append(out, conn)
	}
	return out, nil
}

func (c *Connections) locked(engine string) bool { _, ok := c.env[engine]; return ok }

func (c *Connections) used(id string) bool { return c.inUse != nil && c.inUse(id) }

// open reads a row's settings with secrets opened.
func (c *Connections) open(e Engine, r Row) (Values, error) {
	var v Values
	if err := json.Unmarshal([]byte(r.Settings), &v); err != nil {
		return nil, err
	}
	for _, f := range e.Fields {
		if !f.Secret || v[f.Key] == "" {
			continue
		}
		plain, err := c.box.Open(v[f.Key])
		if err != nil {
			return v, err
		}
		v[f.Key] = plain
	}
	return v, nil
}

// Add saves a connection. Its settings are checked, not tested: a server that is down
// today can still be saved.
func (c *Connections) Add(ctx context.Context, name, engine string, v Values) (Connection, error) {
	e, ok := c.reg.Engine(engine)
	if !ok {
		return Connection{}, &InvalidError{"engine", fmt.Sprintf("Unknown engine %q.", engine)}
	}
	if c.locked(engine) {
		return Connection{}, ErrLocked
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 {
		return Connection{}, &InvalidError{"name", "Give the connection a name of up to 64 characters."}
	}
	rows, err := c.store.StorageConnections(ctx)
	if err != nil {
		return Connection{}, err
	}
	for _, r := range rows {
		if strings.EqualFold(r.Name, name) {
			return Connection{}, &InvalidError{"name", "A connection with this name exists."}
		}
	}
	rv, err := e.Resolve(v)
	if err != nil {
		return Connection{}, err
	}
	sealed := Values{}
	for k, val := range rv {
		sealed[k] = val
	}
	for _, f := range e.Fields {
		if f.Secret {
			if sealed[f.Key], err = c.box.Seal(rv[f.Key]); err != nil {
				return Connection{}, err
			}
		}
	}
	raw, _ := json.Marshal(sealed)
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	if err := c.store.PutStorageConnection(ctx, Row{ID: id, Name: name, Engine: engine, Settings: string(raw), Created: time.Now().UTC()}); err != nil {
		return Connection{}, err
	}
	return view(e, id, name, rv, false), nil
}

// Delete removes a saved connection. A connection a store uses can't be removed. The
// check comes twice: a move may start using the connection between the first and the
// delete, so after deleting it asks again and puts the row back if it is in use now. A
// move that starts using it asks Exists afterwards, so one of the two always sees the other.
func (c *Connections) Delete(ctx context.Context, id string) error {
	if _, ok := c.env[id]; ok {
		return ErrLocked
	}
	if c.used(id) {
		return ErrInUse
	}
	rows, err := c.store.StorageConnections(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rows, func(r Row) bool { return r.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	if err := c.store.DeleteStorageConnection(ctx, id); err != nil {
		return err
	}
	if c.used(id) {
		if err := c.store.PutStorageConnection(ctx, rows[i]); err != nil {
			return err
		}
		return ErrInUse
	}
	return nil
}

// Exists says whether a saved connection, or the environment's, is there.
func (c *Connections) Exists(ctx context.Context, id string) bool {
	_, _, err := c.Values(ctx, id)
	return !errors.Is(err, ErrNotFound)
}

// Values returns a connection's full settings, secrets included, for the code that
// connects. id is a saved connection's id or an engine name for the environment's.
func (c *Connections) Values(ctx context.Context, id string) (engine string, v Values, err error) {
	if v, ok := c.vals[id]; ok {
		return id, v, nil
	}
	rows, err := c.store.StorageConnections(ctx)
	if err != nil {
		return "", nil, err
	}
	for _, r := range rows {
		if r.ID != id {
			continue
		}
		// Whatever the environment says: a store that was moved to this connection must
		// find it again, or it would come up unavailable.
		e, ok := c.reg.Engine(r.Engine)
		if !ok {
			return "", nil, ErrNotFound
		}
		v, err := c.open(e, r)
		return r.Engine, v, err
	}
	return "", nil, ErrNotFound
}

// Test pings a connection. With an id, the stored settings fill every secret the form
// left empty, so a saved connection can be tested without typing its password again.
func (c *Connections) Test(ctx context.Context, id, engine string, v Values) (Result, error) {
	if id != "" {
		stored, sv, err := c.Values(ctx, id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return Result{}, err
			}
			return Result{Outcome: Failed, Message: "The saved password can't be decrypted (secret.key changed). Add the connection again."}, nil
		}
		e, _ := c.reg.Engine(stored)
		engine = stored
		merged := Values{}
		for _, f := range e.Fields {
			merged[f.Key] = sv[f.Key]
			if x := v[f.Key]; x != "" {
				merged[f.Key] = x
			}
		}
		// A stored secret goes only to the endpoint it was entered for. Resolve both
		// first, so "9000" and the default port compare equal.
		rm, err := e.Resolve(merged)
		if err != nil {
			return Result{}, err
		}
		rs, err := e.Resolve(sv)
		if err != nil {
			rs = sv
		}
		for _, ep := range e.Fields {
			if !ep.Endpoint || rm[ep.Key] == rs[ep.Key] {
				continue
			}
			for _, f := range e.Fields {
				if f.Secret && sv[f.Key] != "" && v[f.Key] == "" {
					return Result{}, &InvalidError{f.Key, f.Label + " must be entered again when the host, port, user or TLS settings change."}
				}
			}
		}
		v = merged
	}
	return c.reg.Test(ctx, engine, v)
}
