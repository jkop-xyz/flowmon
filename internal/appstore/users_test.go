package appstore

import (
	"errors"
	"testing"
	"time"
)

func newSession(t *testing.T, s *Store, userID, token string) {
	t.Helper()
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, Session{TokenHash: token, UserID: userID, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour), LastSeenAt: t0}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
}

func hasSession(s *Store, token string) bool {
	_, err := s.SessionByTokenHash(ctx, token, t0)
	return err == nil
}

func ptr[T any](v T) *T { return &v }

// The last active Admin can't be demoted, disabled or deleted, however it is tried.
func TestLastAdminIsProtected(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		boss, _ := s.CreateUser(ctx, "boss", "h", "admin", t0)
		second, _ := s.CreateUser(ctx, "second", "h", "admin", t0)
		viewer, _ := s.CreateUser(ctx, "viewer", "h", "viewer", t0)
		newSession(t, s, boss.ID, "boss-session")

		// With two active Admins, one may go.
		if err := s.UpdateUser(ctx, second.ID, UserChange{Disabled: ptr(true)}); err != nil {
			t.Fatalf("disabling one of two admins: %v", err)
		}
		for name, err := range map[string]error{
			"demote":  s.UpdateUser(ctx, boss.ID, UserChange{Role: ptr("operator")}),
			"disable": s.UpdateUser(ctx, boss.ID, UserChange{Disabled: ptr(true)}),
			"delete":  s.DeleteUser(ctx, boss.ID),
		} {
			if !errors.Is(err, ErrLastAdmin) {
				t.Errorf("%s the last active admin: %v", name, err)
			}
		}
		if u, _ := s.UserByID(ctx, boss.ID); u.Role != "admin" || u.Disabled {
			t.Errorf("a refused change must leave the user alone: %+v", u)
		}
		if !hasSession(s, "boss-session") {
			t.Error("a refused change must not end sessions")
		}

		// A disabled admin doesn't count, so a re-enabled one makes room.
		if err := s.UpdateUser(ctx, second.ID, UserChange{Disabled: ptr(false)}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateUser(ctx, boss.ID, UserChange{Role: ptr("viewer")}); err != nil {
			t.Errorf("demoting one of two admins: %v", err)
		}
		// Changing someone who isn't an active admin is never blocked.
		if err := s.DeleteUser(ctx, viewer.ID); err != nil {
			t.Errorf("deleting a viewer: %v", err)
		}
		if err := s.DeleteUser(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
			t.Errorf("deleting a missing user: %v", err)
		}
	})
}

// A new role or a disabled account ends the user's sessions; a change that changes
// nothing does not.
func TestRoleChangeAndDisableEndSessions(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		_, _ = s.CreateUser(ctx, "boss", "h", "admin", t0)
		u, _ := s.CreateUser(ctx, "ops", "h", "operator", t0)
		newSession(t, s, u.ID, "a")

		if err := s.UpdateUser(ctx, u.ID, UserChange{Role: ptr("operator")}); err != nil || !hasSession(s, "a") {
			t.Fatalf("no-op change: %v, session kept %v", err, hasSession(s, "a"))
		}
		if err := s.UpdateUser(ctx, u.ID, UserChange{Role: ptr("viewer")}); err != nil {
			t.Fatal(err)
		}
		if hasSession(s, "a") {
			t.Error("a role change must end the user's sessions")
		}
		if got, _ := s.UserByID(ctx, u.ID); got.Role != "viewer" {
			t.Errorf("role %q", got.Role)
		}

		newSession(t, s, u.ID, "b")
		if err := s.UpdateUser(ctx, u.ID, UserChange{Disabled: ptr(true)}); err != nil {
			t.Fatal(err)
		}
		if hasSession(s, "b") {
			t.Error("disabling must end the user's sessions")
		}
		if got, _ := s.UserByID(ctx, u.ID); !got.Disabled {
			t.Error("user not disabled")
		}
	})
}

func TestOneTimePasswordsAndProfileFields(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		u, err := s.CreateUserOneTime(ctx, "new", "h1", "viewer", true, t0)
		if err != nil || !u.MustChangePassword {
			t.Fatalf("%+v %v", u, err)
		}
		got, _ := s.UserByID(ctx, u.ID)
		if !got.MustChangePassword || got.Email != "" || !got.LastLoginAt.IsZero() {
			t.Errorf("fresh user: %+v", got)
		}
		if err := s.SetPassword(ctx, u.ID, "h2"); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.UserByID(ctx, u.ID); got.MustChangePassword {
			t.Error("choosing a password clears the flag")
		}
		if err := s.SetOneTimePassword(ctx, u.ID, "h3"); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.UserByID(ctx, u.ID); !got.MustChangePassword {
			t.Error("a reset password must be changed")
		}
		if err := s.SetEmail(ctx, u.ID, "new@example.org"); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordLogin(ctx, u.ID, t0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		got, _ = s.UserByID(ctx, u.ID)
		if got.Email != "new@example.org" || !got.LastLoginAt.Equal(t0.Add(time.Hour)) {
			t.Errorf("%+v", got)
		}
		if err := s.SetEmail(ctx, u.ID, ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.UserByID(ctx, u.ID); got.Email != "" {
			t.Errorf("email not cleared: %q", got.Email)
		}
		if users, err := s.ListUsers(ctx); err != nil || len(users) != 1 || users[0].Username != "new" {
			t.Errorf("list: %+v %v", users, err)
		}
	})
}

func TestUserSessionsListAndEndOthers(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		u, _ := s.CreateUser(ctx, "u", "h", "viewer", t0)
		other, _ := s.CreateUser(ctx, "other", "h", "viewer", t0)
		newSession(t, s, u.ID, "mine")
		newSession(t, s, u.ID, "elsewhere")
		newSession(t, s, other.ID, "theirs")
		list, err := s.UserSessions(ctx, u.ID, t0)
		if err != nil || len(list) != 2 {
			t.Fatalf("%+v %v", list, err)
		}
		if err := s.DeleteOtherSessions(ctx, u.ID, "mine"); err != nil {
			t.Fatal(err)
		}
		if !hasSession(s, "mine") || hasSession(s, "elsewhere") || !hasSession(s, "theirs") {
			t.Error("must end only the user's other sessions")
		}
	})
}

// An install at schema 7 gets the new columns and keeps its users.
func TestUserColumnsMigration(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		for _, stmt := range []string{
			`DELETE FROM schema_migrations WHERE version >= 8`,
			`DROP TABLE audit_log`,
			`DROP TABLE recovery_codes`,
			`ALTER TABLE users DROP COLUMN totp_secret`,
			`ALTER TABLE users DROP COLUMN totp_enabled`,
			`ALTER TABLE users DROP COLUMN totp_last_step`,
			`DROP TABLE api_tokens`,
			`ALTER TABLE users DROP COLUMN email`,
			`ALTER TABLE users DROP COLUMN last_login_at`,
			`ALTER TABLE users DROP COLUMN must_change_password`,
			`INSERT INTO users (id, username, password_hash, role, disabled, created_at) VALUES ('1', 'old', 'h', 'admin', 0, 0)`,
		} {
			if _, err := s.db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
		if err := s.migrate(ctx); err != nil {
			t.Fatal(err)
		}
		u, err := s.UserByUsername(ctx, "old")
		if err != nil || u.Email != "" || !u.LastLoginAt.IsZero() || u.MustChangePassword || u.Role != "admin" {
			t.Errorf("%+v %v", u, err)
		}
	})
}

func TestAPITokens(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		u, _ := s.CreateUser(ctx, "owner", "h", "admin", t0)
		other, _ := s.CreateUser(ctx, "other", "h", "viewer", t0)
		tok, err := s.CreateAPIToken(ctx, APIToken{UserID: u.ID, Name: "ha", TokenHash: "hash1", Prefix: "fmt_abcd", Permissions: "read", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateAPIToken(ctx, APIToken{UserID: u.ID, Name: "forever", TokenHash: "hash2", Prefix: "fmt_wxyz", Permissions: "read,backup", CreatedAt: t0}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateAPIToken(ctx, APIToken{UserID: u.ID, Name: "dup", TokenHash: "hash1", CreatedAt: t0}); err == nil {
			t.Error("a duplicate hash was accepted")
		}
		got, err := s.APITokenByHash(ctx, "hash1")
		if err != nil || got.Name != "ha" || !got.ExpiresAt.Equal(t0.Add(time.Hour)) || !got.LastUsedAt.IsZero() {
			t.Errorf("%+v %v", got, err)
		}
		if err := s.TouchAPIToken(ctx, tok.ID, t0.Add(time.Minute), "192.0.2.7"); err != nil {
			t.Fatal(err)
		}
		if got, _ = s.APITokenByHash(ctx, "hash1"); got.LastUsedIP != "192.0.2.7" || !got.LastUsedAt.Equal(t0.Add(time.Minute)) {
			t.Errorf("after use: %+v", got)
		}
		if counts, _ := s.APITokenCounts(ctx, t0); counts[u.ID] != 2 {
			t.Errorf("counts %v", counts)
		}
		if counts, _ := s.APITokenCounts(ctx, t0.Add(2*time.Hour)); counts[u.ID] != 1 {
			t.Errorf("counts after expiry %v", counts)
		}
		if err := s.DeleteAPIToken(ctx, other.ID, tok.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("deleting someone else's token: %v", err)
		}
		if err := s.DeleteAPIToken(ctx, u.ID, tok.ID); err != nil {
			t.Fatal(err)
		}
		if list, _ := s.ListAPITokens(ctx, u.ID); len(list) != 1 || list[0].Name != "forever" {
			t.Errorf("list %+v", list)
		}
	})
}
