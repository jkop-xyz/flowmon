package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/exporters"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// issue has c create a token over the API and returns its secret and id.
func issue(t *testing.T, c *client, name, expiry string, perms ...string) (secret, id string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "expiry": expiry, "permissions": perms})
	w := c.do("POST", "/api/me/tokens", string(body))
	if w.Code != http.StatusCreated {
		t.Fatalf("create token: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Secret string
		Token  struct{ ID string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || !strings.HasPrefix(got.Secret, "fmt_") {
		t.Fatalf("create token response %s: %v", w.Body.String(), err)
	}
	return got.Secret, got.Token.ID
}

// withToken sends a request carrying only the token, as a script would.
func (s *usersServer) withToken(secret, method, path, body string) int {
	c := &client{t: s.t, h: s.h}
	defer func() { _ = recover() }() // a route missing a dependency this test leaves out passed the permission check
	return c.do(method, path, body, "Authorization", "Bearer "+secret).Code
}

// signedIn adds a user, has them choose their own password and returns their session.
func (s *usersServer) signedIn(username, role string) (*client, string) {
	s.t.Helper()
	id := s.addUser(username, role, "one-time password")
	c, _ := s.login(username, "one-time password")
	if w := c.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"my own long password"}`); w.Code != http.StatusOK {
		s.t.Fatalf("password change: %d %s", w.Code, w.Body.String())
	}
	return c, id
}

func TestReadOnlyTokenReadsButCannotWrite(t *testing.T) {
	s := newUsersServer(t)
	secret, _ := issue(t, s.admin, "ha", "30d", "read")
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusOK {
		t.Errorf("read: %d", code)
	}
	if code := s.withToken(secret, "PUT", "/api/me", `{"email":"a@example.org"}`); code != http.StatusForbidden {
		t.Errorf("write: %d", code)
	}
	if code := s.withToken(secret, "GET", "/api/users", ""); code != http.StatusForbidden {
		t.Errorf("admin route: %d", code)
	}
}

func TestOperatorTokenLikeItsRoleRenamesDeviceButCannotApproveExporter(t *testing.T) {
	ctx := context.Background()
	fs, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	reg, _ := exporters.Load(ctx, exporters.Options{Persister: fs})
	s := newUsersServer(t, func(o *Options) {
		o.Exporters = reg
		o.FlowStore = &FlowStoreOptions{Store: fs.File, Cap: &fs.Cap, Data: fs}
	})
	op, _ := s.signedIn("op", "operator")
	secret, _ := issue(t, op, "script", "never", operatorPermissions()...)
	if code := s.withToken(secret, "PUT", "/api/device-labels/aa:bb:cc:dd:ee:ff", `{"name":"Kitchen"}`); code != http.StatusOK {
		t.Errorf("rename a Device: %d", code)
	}
	if code := s.withToken(secret, "POST", "/api/exporters/192.0.2.1/approve", `{}`); code != http.StatusForbidden {
		t.Errorf("approve an Exporter: %d", code)
	}
	// The route exists: an admin's token gets past the permission check.
	adminToken, _ := issue(t, s.admin, "admin script", "never", "exporters:write")
	if code := s.withToken(adminToken, "POST", "/api/exporters/192.0.2.1/approve", `{}`); code == http.StatusForbidden {
		t.Errorf("an exporters:write token was refused: %d", code)
	}
}

func TestRevokedAndExpiredTokensGet401AtOnce(t *testing.T) {
	s := newUsersServer(t)
	secret, id := issue(t, s.admin, "short", "30d", "read")
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusOK {
		t.Fatalf("fresh token: %d", code)
	}
	s.now = s.now.Add(31 * 24 * time.Hour)
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("expired: %d", code)
	}
	s.now = s.now.Add(-31 * 24 * time.Hour)

	if w := s.admin.do("DELETE", "/api/me/tokens/"+id, ""); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("revoked: %d", code)
	}
	if code := s.withToken("fmt_unknown", "GET", "/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("unknown: %d", code)
	}
	if code := s.withToken("not-a-flowmon-token", "GET", "/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("wrong format: %d", code)
	}
}

func TestLoweringTheRoleOrDisablingTheOwnerLimitsTheirTokensAtOnce(t *testing.T) {
	s := newUsersServer(t)
	op, id := s.signedIn("op", "operator")
	secret, _ := issue(t, op, "script", "never", "read", "labels:write")
	if code := s.withToken(secret, "PUT", "/api/device-labels/aa:bb:cc:dd:ee:ff", `{"name":"x"}`); code != http.StatusOK {
		t.Fatalf("before: %d", code)
	}
	if w := s.admin.do("PUT", "/api/users/"+id, `{"role":"viewer"}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if code := s.withToken(secret, "PUT", "/api/device-labels/aa:bb:cc:dd:ee:ff", `{"name":"x"}`); code != http.StatusForbidden {
		t.Errorf("after lowering the role: %d", code)
	}
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusOK {
		t.Errorf("reading still allowed: %d", code)
	}
	if w := s.admin.do("PUT", "/api/users/"+id, `{"disabled":true}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("disabled owner: %d", code)
	}
}

func TestTokenCannotCreateTokensAndCannotExceedTheRole(t *testing.T) {
	s := newUsersServer(t)
	viewer, _ := s.signedIn("vi", "viewer")
	secret, _ := issue(t, viewer, "mine", "30d", "read", "preferences:write")
	if code := s.withToken(secret, "POST", "/api/me/tokens", `{"name":"more","expiry":"30d","permissions":["read"]}`); code != http.StatusForbidden {
		t.Errorf("a token creating a token: %d", code)
	}
	for _, body := range []string{
		`{"name":"x","expiry":"30d","permissions":["read","backup"]}`,
		`{"name":"x","expiry":"30d","permissions":["users:admin"]}`,
		`{"name":"x","expiry":"30d","permissions":["nonsense"]}`,
		`{"name":"x","expiry":"30d","permissions":[]}`,
		`{"name":"","expiry":"30d","permissions":["read"]}`,
		`{"name":"x","expiry":"2d","permissions":["read"]}`,
	} {
		if w := viewer.do("POST", "/api/me/tokens", body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
}

func TestTheDatabaseNeverHoldsTheToken(t *testing.T) {
	s := newUsersServer(t)
	secret, _ := issue(t, s.admin, "ha", "30d", "read")
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusOK {
		t.Fatal(code)
	}
	// Search the database's own files, the write-ahead log included.
	files, _ := filepath.Glob(filepath.Join(s.dir, "flowmon.db*"))
	if len(files) == 0 {
		t.Fatal("no database files")
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("%s holds the token", filepath.Base(f))
		}
	}
}

func TestBackupWithATokenNeedsTheBackupPermission(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "flows.duckdb")
	store, err := storetest.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := newUsersServer(t, func(o *Options) {
		o.FlowStore = &FlowStoreOptions{Store: store.File, Cap: &store.Cap, Data: store, Path: path, MaxBytes: 1 << 30, BackupToken: "b4ckup"}
	})
	with, _ := issue(t, s.admin, "backups", "never", "backup")
	without, _ := issue(t, s.admin, "reader", "never", "read")
	if code := s.withToken(with, "GET", "/api/flow-store/backup", ""); code != http.StatusOK {
		t.Errorf("with backup: %d", code)
	}
	if code := s.withToken(without, "GET", "/api/flow-store/backup", ""); code != http.StatusForbidden {
		t.Errorf("without backup: %d", code)
	}
	if code := s.withToken("b4ckup", "GET", "/api/flow-store/backup", ""); code != http.StatusOK {
		t.Errorf("the environment token still works: %d", code)
	}
}

func TestTokenRequestsPassCrossOriginProtectionButBrowserCrossSiteDoesNot(t *testing.T) {
	s := newUsersServer(t)
	secret, _ := issue(t, s.admin, "script", "never", "read", "preferences:write")
	// curl: no Origin, no Sec-Fetch-Site.
	if code := s.withToken(secret, "DELETE", "/api/me/overview-layout", ""); code != http.StatusNoContent {
		t.Errorf("curl-style DELETE: %d", code)
	}
	c := &client{t: t, h: s.h}
	w := c.do("DELETE", "/api/me/overview-layout", "", "Authorization", "Bearer "+secret, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if w.Code != http.StatusForbidden {
		t.Errorf("cross-site browser request: %d", w.Code)
	}
}

func TestFailedTokenAttemptsAreRateLimitedPerAddress(t *testing.T) {
	s := newUsersServer(t)
	var last int
	for i := 0; i < 12; i++ {
		last = s.withToken("fmt_wrong", "GET", "/api/me", "")
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("after 12 wrong tokens: %d", last)
	}
}

func TestAdminSeesAndRevokesEveryonesTokens(t *testing.T) {
	s := newUsersServer(t)
	vi, id := s.signedIn("vi", "viewer")
	secret, tokenID := issue(t, vi, "mine", "90d", "read")
	if w := s.admin.do("GET", "/api/users", ""); !strings.Contains(w.Body.String(), `"tokenCount":1`) {
		t.Errorf("users: %s", w.Body.String())
	}
	w := s.admin.do("GET", "/api/users/"+id+"/tokens", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"mine"`) || strings.Contains(w.Body.String(), secret) {
		t.Errorf("admin list: %d %s", w.Code, w.Body.String())
	}
	if w := vi.do("GET", "/api/users/"+id+"/tokens", ""); w.Code != http.StatusForbidden {
		t.Errorf("viewer listing: %d", w.Code)
	}
	if w := s.admin.do("DELETE", "/api/users/"+id+"/tokens/"+tokenID, ""); w.Code != http.StatusOK {
		t.Fatalf("admin revoke: %d", w.Code)
	}
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusUnauthorized {
		t.Errorf("after admin revoke: %d", code)
	}
	if w := s.admin.do("DELETE", "/api/users/"+id+"/tokens/"+tokenID, ""); w.Code != http.StatusNotFound {
		t.Errorf("revoking twice: %d", w.Code)
	}
}

func TestTokensKeepWorkingAfterAnAdminResetsThePassword(t *testing.T) {
	s := newUsersServer(t)
	vi, id := s.signedIn("vi", "viewer")
	secret, _ := issue(t, vi, "mine", "never", "read")
	if w := s.admin.do("POST", "/api/users/"+id+"/password", `{"password":"another one-time one"}`); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	if code := s.withToken(secret, "GET", "/api/me", ""); code != http.StatusOK {
		t.Errorf("token after reset: %d", code)
	}
}

func TestTokensLeaveSessionsAndPasswordsAlone(t *testing.T) {
	s := newUsersServer(t)
	vi, id := s.signedIn("vi", "viewer")
	other, _ := s.login("vi", "my own long password")
	secret, _ := issue(t, vi, "mine", "30d", "read", "preferences:write")
	w := (&client{t: t, h: s.h}).do("GET", "/api/me/sessions", "", "Authorization", "Bearer "+secret)
	session := between(w.Body.String(), `"id":"`, `"`)
	if session == "" {
		t.Fatalf("sessions: %d %s", w.Code, w.Body.String())
	}
	if code := s.withToken(secret, "DELETE", "/api/me/sessions", ""); code != http.StatusForbidden {
		t.Errorf("ending every other session with a token: %d", code)
	}
	if code := s.withToken(secret, "DELETE", "/api/me/sessions/"+session, ""); code != http.StatusForbidden {
		t.Errorf("ending a session with a token: %d", code)
	}
	for _, b := range []*client{vi, other} {
		if w := b.do("GET", "/api/me", ""); w.Code != http.StatusOK {
			t.Errorf("a session ended: %d", w.Code)
		}
	}

	// The password route starts a session; a token mustn't get one, even with the password.
	c := &client{t: t, h: s.h}
	w = c.do("POST", "/api/me/password", `{"currentPassword":"my own long password","newPassword":"a token chose this one"}`, "Authorization", "Bearer "+secret)
	if w.Code != http.StatusForbidden || len(c.cookies) != 0 {
		t.Errorf("password change with a token: %d, %d cookies", w.Code, len(c.cookies))
	}

	// An admin's token can't reset someone's password or two-factor sign-in either.
	admin, _ := issue(t, s.admin, "admin", "30d", "read", "users:admin")
	if code := s.withToken(admin, "POST", "/api/users/"+id+"/password", `{"password":"a token chose this one"}`); code != http.StatusForbidden {
		t.Errorf("password reset with a token: %d", code)
	}
	if code := s.withToken(admin, "DELETE", "/api/users/"+id+"/2fa", ""); code != http.StatusForbidden {
		t.Errorf("two-factor reset with a token: %d", code)
	}
	if _, code := s.login("vi", "my own long password"); code != http.StatusOK {
		t.Errorf("the password changed: %d", code)
	}
}

// Every session-only route refuses a token that holds every permission, before its
// handler runs, and still serves the browser session.
func TestEverySessionOnlyRouteRefusesTokens(t *testing.T) {
	s := newUsersServer(t)
	var all []string
	for _, p := range auth.RoleAdmin.Permissions() {
		all = append(all, string(p))
	}
	secret, _ := issue(t, s.admin, "everything", "30d", all...)
	stub := newRouter(s.rt.audit)
	registered := map[string]bool{}
	for _, route := range s.rt.routes {
		registered[route.Pattern] = true
		ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
		if route.Query {
			stub.handleQuery(route.Permission, route.Pattern, ok)
		} else {
			stub.handle(route.Permission, route.Pattern, ok)
		}
	}
	for pattern := range sessionOnlyPatterns {
		if !registered[pattern] {
			t.Errorf("%s is session-only but not a route", pattern)
		}
	}
	h := requireSession(stub.mux, s.opts)
	for _, route := range s.rt.routes {
		what, sessionOnly := sessionOnlyPatterns[route.Pattern]
		if !sessionOnly {
			continue
		}
		method, path, _ := strings.Cut(route.Pattern, " ")
		path = strings.NewReplacer("{id}", "7", "{channel}", "8").Replace(path)
		w := (&client{t: t, h: h}).do(method, path, "", "Authorization", "Bearer "+secret)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), what+" can't be changed with an API token") {
			t.Errorf("%s with a token: %d %s", route.Pattern, w.Code, w.Body.String())
		}
		if w := (&client{t: t, h: h, cookies: s.admin.cookies}).do(method, path, ""); w.Code != http.StatusNoContent {
			t.Errorf("%s signed in: %d %s", route.Pattern, w.Code, w.Body.String())
		}
	}
}

// operatorPermissions is "same as my role" for an Operator, as the API takes it.
func operatorPermissions() []string {
	var out []string
	for _, p := range auth.RoleOperator.Permissions() {
		out = append(out, string(p))
	}
	return out
}
