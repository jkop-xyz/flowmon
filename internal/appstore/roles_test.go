package appstore

import "testing"

// An install from before roles keeps working: its admins stay admins and everyone else
// becomes a viewer.
func TestRoleMigration(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		for _, stmt := range []string{
			`DELETE FROM schema_migrations WHERE version = 7`,
			`ALTER TABLE users DROP COLUMN role`,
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
		// A new admin also sets is_admin, so a downgrade still sees it.
		if _, err := s.CreateUser(ctx, "new", "", "admin", t0); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT is_admin FROM users WHERE username = 'new'`).Scan(&n); err != nil || n != 1 {
			t.Errorf("is_admin %d, %v", n, err)
		}
	})
}
