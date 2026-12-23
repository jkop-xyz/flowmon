// Package appstore is the App Store (ADR 0001): users, identities, sessions and
// settings, on built-in SQLite or an external Postgres. The same migrations and
// queries run on both; SQL here is written to the common subset of the two dialects.
package appstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	_ "modernc.org/sqlite"             // registers the "sqlite" driver
)

// Driver is the App Store engine.
type Driver string

// Drivers.
const (
	SQLite   Driver = "sqlite"
	Postgres Driver = "postgres"
)

// Config says where the App Store lives.
type Config struct {
	Driver Driver
	// Path is the SQLite database file.
	Path string
	// URL is the Postgres connection URL (postgres://user@host:port/db?sslmode=…).
	// A password in Password is used instead of one in the URL.
	URL      string
	Password string
	// Schema is the Postgres schema to use (and create if missing). Empty uses "public".
	Schema string
	// misread is set when the URL has special characters that make its parts uncertain.
	misread bool
	// Logger gets the Debug records of migrations; nil logs nothing.
	Logger *slog.Logger
}

// ParseURL reads a FLOWMON_DATABASE_URL: sqlite:///data/flowmon.db or postgres://….
// A search_path query parameter selects the Postgres schema.
func ParseURL(raw string) (Config, error) {
	switch {
	case strings.HasPrefix(raw, "sqlite:"):
		p := strings.TrimPrefix(strings.TrimPrefix(raw, "sqlite:"), "//")
		if p == "" {
			return Config{}, errors.New("sqlite URL has no path, e.g. sqlite:///data/flowmon.db")
		}
		return Config{Driver: SQLite, Path: p}, nil
	case strings.HasPrefix(raw, "postgres://"), strings.HasPrefix(raw, "postgresql://"):
		u, err := url.Parse(raw)
		if err != nil {
			return Config{}, errPostgresURL
		}
		cfg := Config{Driver: Postgres, misread: misread(raw, u)}
		q := u.Query()
		cfg.Schema = q.Get("search_path")
		q.Del("search_path")
		u.RawQuery = q.Encode()
		cfg.URL = u.String()
		return cfg, nil
	}
	return Config{}, errors.New("database URL must start with sqlite: or postgres://")
}

// errPostgresURL quotes nothing of the URL, and leaves out the parse error, which does:
// where the password ends in a URL that can't be read is anyone's guess.
var errPostgresURL = errors.New("the Postgres URL can't be read. " + postgresURLHint)

// errMisread takes the place of the reason why a URL that misread is true for doesn't work.
var errMisread = errors.New("the Postgres URL has special characters that aren't percent-encoded, so the server or the login may have been read wrongly. " + postgresURLHint)

const postgresURLHint = "It must look like postgres://user:password@host:5432/database, " +
	"with special characters percent-encoded: write # as %23, / as %2F, ? as %3F, @ as %40 and % as %25. " +
	"Or leave the password out and put it in a file named by FLOWMON_DATABASE_PASSWORD_FILE"

// atSignParams are the query parameters whose value may hold a plain @.
var atSignParams = []string{"user", "password", "application_name", "options"}

// misread reports whether raw, which parsed as u, has a part that a Postgres URL has no use
// for. It may work all the same, but no text may quote the host, port or path of u then: a
// #, / or ? in the password would have ended the host there, so the start of the password is read as
// the port and the rest, up to the real host's @, as a path, a query or a fragment.
func misread(raw string, u *url.URL) bool {
	if strings.Contains(raw, "#") || strings.Contains(u.EscapedPath(), "@") {
		return true
	}
	if u.RawQuery == "" {
		return false
	}
	for _, param := range strings.Split(u.RawQuery, "&") {
		key, _, ok := strings.Cut(param, "=")
		if param != "" && !ok || strings.Contains(param, "@") && !slices.Contains(atSignParams, key) {
			return true
		}
	}
	return false
}

// Redacted is the URL or path without its passwords, for logs and the UI.
func (c Config) Redacted() string {
	if c.Driver == SQLite {
		return "sqlite:" + c.Path
	}
	u, err := url.Parse(c.URL)
	if err != nil {
		return "postgres://(invalid)"
	}
	if c.misread {
		return "postgres://(not shown: it has special characters that aren't percent-encoded)"
	}
	q := u.Query()
	masked := false
	for key := range q {
		// password and sslpassword.
		if strings.Contains(strings.ToLower(key), "password") {
			q.Set(key, "xxxxx")
			masked = true
		}
	}
	if masked {
		u.RawQuery = q.Encode()
	}
	return u.Redacted()
}

// Store is safe for concurrent use.
type Store struct {
	db     *sql.DB
	driver Driver
	// location is where it is, without the password, for the Settings page.
	location string
	logger   *slog.Logger
}

// Open connects, creates the Postgres schema if needed, and applies migrations.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	var db *sql.DB
	var err error
	switch cfg.Driver {
	case SQLite:
		if err := os.MkdirAll(filepath.Dir(cfg.Path), 0o750); err != nil {
			return nil, fmt.Errorf("app store: %w", err)
		}
		dsn := "file:" + cfg.Path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
		db, err = sql.Open("sqlite", dsn)
	case Postgres:
		dsn, derr := postgresDSN(cfg)
		if derr != nil {
			return nil, derr
		}
		db, err = sql.Open("pgx", dsn)
	default:
		return nil, fmt.Errorf("app store: unknown driver %q", cfg.Driver)
	}
	if err != nil {
		return nil, fmt.Errorf("app store: %w", err)
	}
	location := cfg.Redacted()
	if cfg.Schema != "" {
		location += " (schema " + cfg.Schema + ")"
	}
	s := &Store{db: db, driver: cfg.Driver, location: location, logger: cfg.Logger}

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		db.Close()
		return nil, fmt.Errorf("app store: connecting to %s: %w", cfg.Redacted(), withoutURL(cfg, err))
	}
	if cfg.Driver == Postgres && cfg.Schema != "" {
		if _, err := db.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS `+quoteIdent(cfg.Schema)); err != nil {
			db.Close()
			return nil, fmt.Errorf("app store: creating schema %s: %w", cfg.Schema, err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// TestConnection opens and closes a connection without migrating, for the setup screen.
func TestConnection(ctx context.Context, cfg Config) error {
	if cfg.Driver != Postgres {
		return nil
	}
	dsn, err := postgresDSN(cfg)
	if err != nil {
		return err
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return withoutURL(cfg, db.PingContext(ctx))
}

// withoutURL is err, or for a URL the driver refused only its reason: the driver quotes
// the URL, and can only guess where the password in it ends.
func withoutURL(cfg Config, err error) error {
	if err != nil && cfg.misread {
		// The reason, without the address it names.
		var errno syscall.Errno
		var dns *net.DNSError
		switch {
		case errors.As(err, &errno):
			return fmt.Errorf("%s. %w", errno, errMisread)
		case errors.As(err, &dns):
			return fmt.Errorf("%s. %w", dns.Err, errMisread)
		}
		return errMisread
	}
	pe, ok := errors.AsType[*pgconn.ParseConfigError](err)
	if !ok {
		return err
	}
	_, reason, ok := strings.Cut(pe.Error(), "`: ")
	if !ok || strings.HasPrefix(reason, "failed to parse as") {
		return errPostgresURL
	}
	return errors.New("the Postgres URL was refused: " + reason)
}

func postgresDSN(cfg Config) (string, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return "", errors.New("the Postgres URL can't be read; check the host")
	}
	if cfg.Password != "" {
		user := ""
		if u.User != nil {
			user = u.User.Username()
		}
		u.User = url.UserPassword(user, cfg.Password)
	}
	if cfg.Schema != "" {
		q := u.Query()
		q.Set("search_path", cfg.Schema)
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Close closes the store.
func (s *Store) Close() error { return s.db.Close() }

// Driver reports the engine.
func (s *Store) Driver() Driver { return s.driver }

// Location is where the store is: the SQLite path or the Postgres URL and schema,
// without the password.
func (s *Store) Location() string { return s.location }

// Ping checks the connection, for the "App Store unavailable" banner.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// q rewrites ? placeholders to $1, $2, … for Postgres. Queries in this package never
// contain a literal question mark.
func (s *Store) q(query string) string {
	if s.driver != Postgres {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// migrations run on both SQLite and Postgres, so they use only types and syntax both
// understand: TEXT ids, BIGINT Unix milliseconds for times, INTEGER for booleans.
// Never edit an applied migration; add a new one.
var migrations = []string{
	// 1: accounts. Users and identities are separate so more users and OIDC logins
	// (provider, subject) can be added without changing these tables.
	`CREATE TABLE users (
		id TEXT PRIMARY KEY,
		username TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL DEFAULT '',
		is_admin INTEGER NOT NULL DEFAULT 0,
		disabled INTEGER NOT NULL DEFAULT 0,
		created_at BIGINT NOT NULL
	);
	CREATE TABLE identities (
		provider TEXT NOT NULL,
		subject TEXT NOT NULL,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at BIGINT NOT NULL,
		PRIMARY KEY (provider, subject)
	);
	CREATE TABLE sessions (
		token_hash TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at BIGINT NOT NULL,
		expires_at BIGINT NOT NULL,
		last_seen_at BIGINT NOT NULL,
		client_ip TEXT NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX sessions_user ON sessions (user_id);
	CREATE TABLE settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at BIGINT NOT NULL
	)`,
	// 2: cached IP Enrichment that is looked up on demand (reverse DNS, RDAP), as JSON.
	`CREATE TABLE ip_cache (
		kind TEXT NOT NULL,
		ip TEXT NOT NULL,
		value TEXT NOT NULL,
		fetched_at BIGINT NOT NULL,
		expires_at BIGINT NOT NULL,
		PRIMARY KEY (kind, ip)
	);
	CREATE INDEX ip_cache_expires ON ip_cache (expires_at)`,
	// 3: Host Labels. prefix is canonical CIDR text (a single address is a /32 or /128).
	`CREATE TABLE host_labels (
		id TEXT PRIMARY KEY,
		prefix TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL,
		created_at BIGINT NOT NULL,
		updated_at BIGINT NOT NULL
	)`,
	// 4: user-defined Service Names. protocol 0 means every protocol.
	`CREATE TABLE service_names (
		protocol INTEGER NOT NULL,
		port INTEGER NOT NULL,
		name TEXT NOT NULL,
		updated_at BIGINT NOT NULL,
		PRIMARY KEY (protocol, port)
	)`,
	// 5: names the user gave Devices (v2), by MAC address (aa:bb:cc:dd:ee:ff).
	`CREATE TABLE device_labels (
		mac TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		updated_at BIGINT NOT NULL
	)`,
	// 6: per-user preferences, a key/value table so later ones can share it. The
	// Overview layout is stored under the name 'overview-layout'.
	`CREATE TABLE user_preferences (
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		value TEXT NOT NULL,
		updated_at BIGINT NOT NULL,
		PRIMARY KEY (user_id, name)
	)`,
	// 7: roles replace is_admin. Admins stay admins; everyone else becomes a viewer.
	`ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'viewer';
	UPDATE users SET role = 'admin' WHERE is_admin = 1;
	ALTER TABLE users DROP COLUMN is_admin`,
	// 8: an optional email address, the last sign-in, and one-time passwords that must
	// be changed at the next sign-in.
	`ALTER TABLE users ADD COLUMN email TEXT;
	ALTER TABLE users ADD COLUMN last_login_at BIGINT;
	ALTER TABLE users ADD COLUMN must_change_password INTEGER NOT NULL DEFAULT 0`,
	// 9: personal API tokens. Only the SHA-256 of a token is stored; prefix is its first
	// characters, for telling tokens apart. permissions is a comma-separated list.
	`CREATE TABLE api_tokens (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		token_hash TEXT NOT NULL UNIQUE,
		prefix TEXT NOT NULL,
		permissions TEXT NOT NULL,
		created_at BIGINT NOT NULL,
		expires_at BIGINT,
		last_used_at BIGINT,
		last_used_ip TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX api_tokens_user ON api_tokens (user_id)`,
	// 10: the audit log. No foreign key to users: an entry outlives the user it names.
	// username is the name as tried, for a failed sign-in.
	`CREATE TABLE audit_log (
		id TEXT PRIMARY KEY,
		occurred_at BIGINT NOT NULL,
		user_id TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		token_id TEXT NOT NULL DEFAULT '',
		token_name TEXT NOT NULL DEFAULT '',
		client_ip TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL,
		target_kind TEXT NOT NULL DEFAULT '',
		target TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		outcome TEXT NOT NULL DEFAULT 'ok'
	);
	CREATE INDEX audit_log_time ON audit_log (occurred_at)`,
	// 11: two-factor sign-in. totp_secret is sealed with the secret box. totp_enabled
	// stays 0 until the user proves their app works, so a half-finished setup locks
	// nobody out. totp_last_step is the newest time step accepted, so a code works once.
	// A recovery code is stored only as a hash and deleted when used.
	`ALTER TABLE users ADD COLUMN totp_secret TEXT;
	ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE users ADD COLUMN totp_last_step BIGINT NOT NULL DEFAULT 0;
	CREATE TABLE recovery_codes (
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		code_hash TEXT NOT NULL,
		created_at BIGINT NOT NULL,
		PRIMARY KEY (user_id, code_hash)
	)`,
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at BIGINT NOT NULL)`); err != nil {
		return fmt.Errorf("app store migrations: %w", err)
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("app store migrations: %w", err)
	}
	if current > len(migrations) {
		return fmt.Errorf("app store is at schema version %d, newer than this Flowmon (%d); upgrade Flowmon", current, len(migrations))
	}
	if s.logger != nil {
		s.logger.Debug("checking the App Store schema", "location", s.location, "version", current, "latest", len(migrations))
	}
	for v := current + 1; v <= len(migrations); v++ {
		if s.logger != nil {
			s.logger.Debug("applying an App Store migration", "version", v)
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, stmt := range strings.Split(migrations[v-1], ";") {
			if strings.TrimSpace(stmt) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("app store migration %d: %w", v, err)
			}
		}
		if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`), v, time.Now().UnixMilli()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("app store migration %d: %w", v, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("app store migration %d: %w", v, err)
		}
	}
	return nil
}

// SchemaVersion returns the applied schema version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// Holder holds the App Store once it exists. Before first-run setup there is none, and
// collection keeps running regardless (ADR 0001). Monitor tracks whether the App Store
// answers, so callers can skip it during an outage instead of waiting on timeouts.
type Holder struct {
	p atomic.Pointer[Store]
	// installing is held while a store is installed, so only one ever is.
	installing sync.Mutex

	mu     sync.Mutex
	health Health
}

// Health says whether the App Store answers.
type Health struct {
	Available bool `json:"available"`
	// Since is when it last became available or unavailable.
	Since time.Time `json:"since"`
	// Error is why it is unavailable.
	Error string `json:"error,omitempty"`
}

// Get returns the store, or nil before setup. It may be unavailable; see Usable.
func (h *Holder) Get() *Store { return h.p.Load() }

// Usable returns the store when it is set up and answering, else nil.
func (h *Holder) Usable() *Store {
	s := h.p.Load()
	if s == nil || !h.Health().Available {
		return nil
	}
	return s
}

// ErrInstalled is returned by Install when the Holder has a store already.
var ErrInstalled = errors.New("app store: one is in use already")

// Install makes s, which has just been opened, the App Store for as long as the process
// runs. When there is one already it returns ErrInstalled, and s is the caller's to close.
// before, if given, runs once s is sure to be installed and before anyone can use it; its
// error keeps s out and is returned.
func (h *Holder) Install(s *Store, before func() error) error {
	h.installing.Lock()
	defer h.installing.Unlock()
	if h.p.Load() != nil {
		return ErrInstalled
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	h.p.Store(s)
	h.setHealth(nil, time.Now())
	return nil
}

// Set is Install with nothing to do before; it reports whether s was installed.
func (h *Holder) Set(s *Store) bool { return h.Install(s, nil) == nil }

// Health returns the latest health. Before setup it is unavailable without an error.
func (h *Holder) Health() Health {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.health
}

func (h *Holder) setHealth(err error, now time.Time) (changed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	available := err == nil
	if available != h.health.Available || h.health.Since.IsZero() {
		h.health.Since, changed = now, true
	}
	h.health.Available, h.health.Error = available, ""
	if err != nil {
		h.health.Error = err.Error()
	}
	return changed
}

// Check pings the store once and records the result.
func (h *Holder) Check(ctx context.Context, timeout time.Duration) (Health, bool) {
	s := h.p.Load()
	if s == nil {
		return h.Health(), false
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	err := s.Ping(pctx)
	cancel()
	if ctx.Err() != nil {
		return h.Health(), false
	}
	changed := h.setHealth(err, time.Now())
	return h.Health(), changed
}

// Monitor pings the store every interval until ctx is done; onChange runs when it
// becomes available or unavailable.
func (h *Holder) Monitor(ctx context.Context, interval time.Duration, onChange func(Health)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if st, changed := h.Check(ctx, 5*time.Second); changed && onChange != nil {
				onChange(st)
			}
		}
	}
}

// DropSchemaForTest drops a Postgres schema. Tests only.
func (s *Store) DropSchemaForTest(ctx context.Context, schema string) error {
	_, err := s.db.ExecContext(ctx, `DROP SCHEMA IF EXISTS `+quoteIdent(schema)+` CASCADE`)
	return err
}
