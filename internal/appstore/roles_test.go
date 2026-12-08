package appstore

import "testing"

// An install from before roles keeps working: its admins stay admins and everyone else
// becomes a viewer.
func TestRoleMigration(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		for _, stmt := range []string{
			`DELETE FROM schema_migrations WHERE version >= 7`,
			`DROP TABLE audit_log`,
			`DROP TABLE recovery_codes`,
			`ALTER TABLE users DROP COLUMN totp_secret`,
			`ALTER TABLE users DROP COLUMN totp_enabled`,
			`ALTER TABLE users DROP COLUMN totp_last_step`,
			`DROP TABLE api_tokens`,
			`ALTER TABLE users DROP COLUMN email`,
			`ALTER TABLE users DROP COLUMN last_login_at`,
			`ALTER TABLE users DROP COLUMN must_change_password`,
			`ALTER TABLE users DROP COLUMN role`,
			`ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0`,
			`INSERT INTO users (id, username, password_hash, is_admin, disabled, created_at) VALUES ('1', 'boss', '', 1, 0, 0)`,
			`INSERT INTO users (id, username, password_hash, is_admin, disabled, created_at) VALUES ('2', 'guest', '', 0, 0, 0)`,
		} {
			if _, err := s.db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
		if err := s.migrate(ctx); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"boss": "admin", "guest": "viewer"} {
			u, err := s.UserByUsername(ctx, name)
			if err != nil || u.Role != want {
				t.Errorf("%s: role %q, %v; want %q", name, u.Role, err, want)
			}
		}
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&n); err != nil || n != 1 {
			t.Errorf("admins %d, %v", n, err)
		}
	})
}
