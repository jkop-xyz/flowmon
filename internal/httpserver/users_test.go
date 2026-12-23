package httpserver

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/ownlog/ownlogtest"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/setup"
)

// goodPassword is the known secret: every test that signs in, changes a password or
// issues a token runs through Flowmon's real log handler, which must keep it out of
// every captured record (ownlogtest fails the test otherwise).
const goodPassword = ownlogtest.Secret

// usersServer is a set-up server with its own clock and an admin signed in.
type usersServer struct {
	t     *testing.T
	dir   string
	h     http.Handler
	now   time.Time
	admin *client
	// holder, opts and rt let a test look behind the API.
	holder *appstore.Holder
	opts   Options
	rt     *router
}

func newUsersServer(t *testing.T, configure ...func(*Options)) *usersServer {
	t.Helper()
	dir := t.TempDir()
	holder := &appstore.Holder{}
	t.Cleanup(func() {
		if s := holder.Get(); s != nil {
			s.Close()
		}
	})
	srv := &usersServer{t: t, dir: dir, now: time.Now()}
	clock := func() time.Time { return srv.now }
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	m := auth.NewManager(holder.Get, auth.Options{Now: clock, Box: box})
	ctrl := setup.New(setup.Options{Holder: holder, Auth: m, BootstrapPath: filepath.Join(dir, "bootstrap.json"), DefaultSQLitePath: filepath.Join(dir, "flowmon.db"), Now: clock})
	opts := Options{UI: builtUI, Auth: m, Setup: ctrl, AppStore: holder, Now: clock, Logger: ownlogtest.Logger(t)}
	for _, f := range configure {
		f(&opts)
	}
	srv.h, srv.rt = build(opts)
	srv.holder, srv.opts = holder, opts
	srv.admin = &client{t: t, h: srv.h}
	if w := srv.admin.do("POST", "/api/setup/database", `{"token":"`+ctrl.Token()+`","database":{"driver":"sqlite"}}`); w.Code != http.StatusOK {
		t.Fatalf("database step: %d %s", w.Code, w.Body.String())
	}
	if w := srv.admin.do("POST", "/api/setup/admin", `{"token":"`+ctrl.Token()+`","username":"admin","password":"`+goodPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("admin step: %d %s", w.Code, w.Body.String())
	}
	return srv
}

func (s *usersServer) login(username, password string) (*client, int) {
	c := &client{t: s.t, h: s.h}
	w := c.do("POST", "/api/auth/login", `{"username":"`+username+`","password":"`+password+`"}`)
	return c, w.Code
}

// addUser has the admin add a user and returns their id.
func (s *usersServer) addUser(username, role, password string) string {
	s.t.Helper()
	w := s.admin.do("POST", "/api/users", `{"username":"`+username+`","role":"`+role+`","password":"`+password+`"}`)
	if w.Code != http.StatusCreated {
		s.t.Fatalf("add %s: %d %s", username, w.Code, w.Body.String())
	}
	return between(w.Body.String(), `"id":"`, `"`)
}

func between(s, from, to string) string {
	_, rest, _ := strings.Cut(s, from)
	out, _, _ := strings.Cut(rest, to)
	return out
}

func TestOperatorCannotManageUsers(t *testing.T) {
	s := newUsersServer(t)
	s.addUser("op", "operator", "one-time password")
	op, _ := s.login("op", "one-time password")
	op.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"operator's own password"}`)
	for _, call := range [][3]string{
		{"GET", "/api/users", ""},
		{"POST", "/api/users", `{"username":"x","role":"viewer","password":"long enough password"}`},
		{"PUT", "/api/users/1", `{"role":"admin"}`},
		{"POST", "/api/users/1/password", `{"password":"long enough password"}`},
		{"DELETE", "/api/users/1", ""},
	} {
		if w := op.do(call[0], call[1], call[2]); w.Code != http.StatusForbidden {
			t.Errorf("%s %s as operator: %d", call[0], call[1], w.Code)
		}
	}
}

// Add a Viewer, they sign in, must choose a password before anything else, and then
// have ordinary read access.
func TestAddUserForcedPasswordChangeFlow(t *testing.T) {
	s := newUsersServer(t)
	s.addUser("Sam", "viewer", "one-time password")

	sam, code := s.login("sam", "one-time password")
	if code != http.StatusOK {
		t.Fatalf("login: %d", code)
	}
	w := sam.do("GET", "/api/auth/session", "")
	if !strings.Contains(w.Body.String(), `"mustChangePassword":true`) {
		t.Errorf("session must say the password has to change: %s", w.Body.String())
	}
	for _, path := range []string{"/api/exporters", "/api/me", "/api/me/sessions", "/api/nonsense"} {
		if w := sam.do("GET", path, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `{"error":"password change required"}`) {
			t.Errorf("GET %s before the change: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := sam.do("PUT", "/api/me", `{"email":"sam@example.org"}`); w.Code != http.StatusForbidden {
		t.Errorf("PUT /api/me before the change: %d", w.Code)
	}

	if w := sam.do("POST", "/api/me/password", `{"currentPassword":"wrong","newPassword":"sam's own password"}`); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "password change required") {
		t.Errorf("wrong current password: %d %s", w.Code, w.Body.String())
	}
	if w := sam.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"short"}`); w.Code != http.StatusBadRequest {
		t.Errorf("weak new password: %d %s", w.Code, w.Body.String())
	}
	if w := sam.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"sam's own password"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mustChangePassword":false`) {
		t.Fatalf("change: %d %s", w.Code, w.Body.String())
	}
	if w := sam.do("GET", "/api/exporters", ""); w.Code != http.StatusOK {
		t.Errorf("after the change the session works: %d %s", w.Code, w.Body.String())
	}
	if w := sam.do("GET", "/api/users", ""); w.Code != http.StatusForbidden {
		t.Errorf("a viewer must not list users: %d", w.Code)
	}
	if _, code := s.login("sam", "one-time password"); code != http.StatusUnauthorized {
		t.Errorf("the one-time password still works: %d", code)
	}
	if _, code := s.login("sam", "sam's own password"); code != http.StatusOK {
		t.Errorf("new password: %d", code)
	}

	list := s.admin.do("GET", "/api/users", "").Body.String()
	if !strings.Contains(list, `"username":"sam"`) || !strings.Contains(list, `"lastLoginAt":"`) || strings.Contains(list, "passwordHash") || strings.Contains(list, "argon2") {
		t.Errorf("user list: %s", list)
	}
}

// A disabled user's existing session is refused on the next request, not when the 1
// minute session cache runs out.
func TestDisabledUserIsRefusedWithinTheCacheWindow(t *testing.T) {
	s := newUsersServer(t)
	id := s.addUser("sam", "viewer", "one-time password")
	sam, _ := s.login("sam", "one-time password")
	sam.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"sam's own password"}`)
	if w := sam.do("GET", "/api/exporters", ""); w.Code != http.StatusOK {
		t.Fatalf("before: %d", w.Code)
	}

	if w := s.admin.do("PUT", "/api/users/"+id, `{"disabled":true}`); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body.String())
	}
	s.now = s.now.Add(10 * time.Second) // well inside the cache window
	if w := sam.do("GET", "/api/exporters", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("disabled user's session: %d", w.Code)
	}
	if _, code := s.login("sam", "sam's own password"); code != http.StatusUnauthorized {
		t.Errorf("disabled user logged in: %d", code)
	}
	if w := s.admin.do("PUT", "/api/users/"+id, `{"disabled":false}`); w.Code != http.StatusOK {
		t.Fatalf("enable: %d", w.Code)
	}
	if _, code := s.login("sam", "sam's own password"); code != http.StatusOK {
		t.Errorf("enabled user can't log in: %d", code)
	}
}

func TestRoleChangeAndDeleteTakeEffectAtOnce(t *testing.T) {
	s := newUsersServer(t)
	id := s.addUser("op", "operator", "one-time password")
	op, _ := s.login("op", "one-time password")
	op.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"operator's own password"}`)
	if w := op.do("PUT", "/api/host-labels/1", `{}`); w.Code == http.StatusForbidden {
		t.Fatalf("an operator may write labels: %d", w.Code)
	}
	s.admin.do("PUT", "/api/users/"+id, `{"role":"viewer"}`)
	if w := op.do("GET", "/api/exporters", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("a role change signs the user out: %d", w.Code)
	}
	op, _ = s.login("op", "operator's own password")
	if w := op.do("PUT", "/api/host-labels/1", `{}`); w.Code != http.StatusForbidden {
		t.Errorf("a viewer must not write labels: %d", w.Code)
	}

	if w := s.admin.do("DELETE", "/api/users/"+id, ""); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if w := op.do("GET", "/api/exporters", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("a deleted user's session: %d", w.Code)
	}
}

func TestLastAdminSelfDeleteAndSelfResetAreRefused(t *testing.T) {
	s := newUsersServer(t)
	me := between(s.admin.do("GET", "/api/users", "").Body.String(), `"id":"`, `"`)
	for _, call := range [][3]string{
		{"PUT", "/api/users/" + me, `{"role":"viewer"}`},
		{"PUT", "/api/users/" + me, `{"disabled":true}`},
	} {
		if w := s.admin.do(call[0], call[1], call[2]); w.Code != http.StatusConflict {
			t.Errorf("%s %s %s: %d %s", call[0], call[1], call[2], w.Code, w.Body.String())
		}
	}
	if w := s.admin.do("DELETE", "/api/users/"+me, ""); w.Code != http.StatusConflict {
		t.Errorf("self delete: %d", w.Code)
	}
	if w := s.admin.do("POST", "/api/users/"+me+"/password", `{"password":"a one-time password"}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Profile") {
		t.Errorf("self reset: %d %s", w.Code, w.Body.String())
	}
	if w := s.admin.do("GET", "/api/exporters", ""); w.Code != http.StatusOK {
		t.Errorf("a refused change must not end the admin's session: %d", w.Code)
	}
	// With a second admin, demoting the first is fine, and deleting the other is not self-delete.
	s.addUser("other", "admin", "one-time password")
	if w := s.admin.do("PUT", "/api/users/"+me, `{"role":"viewer"}`); w.Code != http.StatusOK {
		t.Errorf("demote with a second admin: %d %s", w.Code, w.Body.String())
	}
}

func TestAddAndResetValidation(t *testing.T) {
	s := newUsersServer(t)
	for body, want := range map[string]int{
		`{"username":"bad name!","role":"viewer","password":"long enough password"}`: http.StatusBadRequest,
		`{"username":"x","role":"god","password":"long enough password"}`:            http.StatusBadRequest,
		`{"username":"x","role":"viewer","password":"short"}`:                        http.StatusBadRequest,
		`{"username":"ADMIN","role":"viewer","password":"long enough password"}`:     http.StatusConflict,
		`{"username":"x","role":"viewer"}`:                                           http.StatusBadRequest,
	} {
		if w := s.admin.do("POST", "/api/users", body); w.Code != want {
			t.Errorf("%s: %d %s, want %d", body, w.Code, w.Body.String(), want)
		}
	}
	id := s.addUser("sam", "viewer", "one-time password")
	sam, _ := s.login("sam", "one-time password")
	sam.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"sam's own password"}`)
	if w := s.admin.do("POST", "/api/users/"+id+"/password", `{"password":"another one-time"}`); w.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", w.Code, w.Body.String())
	}
	if w := sam.do("GET", "/api/exporters", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("a reset ends the user's sessions: %d", w.Code)
	}
	sam, code := s.login("sam", "another one-time")
	if code != http.StatusOK {
		t.Fatalf("login with the reset password: %d", code)
	}
	if w := sam.do("GET", "/api/exporters", ""); w.Code != http.StatusForbidden {
		t.Errorf("a reset password must be changed: %d", w.Code)
	}
	if w := s.admin.do("POST", "/api/users/nobody/password", `{"password":"another one-time"}`); w.Code != http.StatusNotFound {
		t.Errorf("reset of a missing user: %d", w.Code)
	}
}

func TestProfileEmailAndSessions(t *testing.T) {
	s := newUsersServer(t)
	for body, want := range map[string]int{
		`{"email":"me@example.org"}`:         http.StatusOK,
		`{"email":"Me <me@example.org>"}`:    http.StatusBadRequest,
		`{"email":"nope"}`:                   http.StatusBadRequest,
		`{"email":"a@b"}`:                    http.StatusBadRequest,
		`{"email":""}`:                       http.StatusOK,
		`{"email":"me@example.org","x":"y"}`: http.StatusBadRequest,
	} {
		if w := s.admin.do("PUT", "/api/me", body); w.Code != want {
			t.Errorf("%s: %d %s, want %d", body, w.Code, w.Body.String(), want)
		}
	}
	s.admin.do("PUT", "/api/me", `{"email":"me@example.org"}`)
	if w := s.admin.do("GET", "/api/me", ""); !strings.Contains(w.Body.String(), `"email":"me@example.org"`) {
		t.Errorf("profile: %s", w.Body.String())
	}

	// A second browser signs in with its own User-Agent.
	other := &client{t: t, h: s.h}
	w := other.do("POST", "/api/auth/login", `{"username":"admin","password":"`+goodPassword+`"}`,
		"User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0")
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	body := s.admin.do("GET", "/api/me/sessions", "").Body.String()
	if strings.Count(body, `"id":"`) != 2 || strings.Count(body, `"current":true`) != 1 || !strings.Contains(body, "Firefox on Linux") {
		t.Errorf("sessions: %s", body)
	}
	if strings.Contains(body, "tokenHash") || strings.Contains(body, "token") {
		t.Errorf("sessions must not expose tokens: %s", body)
	}
	// End one by id, from the other browser's point of view of the admin's list.
	var elsewhere string
	for _, part := range strings.Split(body, `{"id":"`)[1:] {
		if strings.Contains(part, `"current":false`) {
			elsewhere = part[:strings.Index(part, `"`)]
		}
	}
	if w := s.admin.do("DELETE", "/api/me/sessions/"+elsewhere, ""); w.Code != http.StatusOK {
		t.Fatalf("end session: %d %s", w.Code, w.Body.String())
	}
	if w := other.do("GET", "/api/exporters", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("an ended session still works: %d", w.Code)
	}
	if w := s.admin.do("DELETE", "/api/me/sessions/"+elsewhere, ""); w.Code != http.StatusNotFound {
		t.Errorf("ending it twice: %d", w.Code)
	}
	current := between(s.admin.do("GET", "/api/me/sessions", "").Body.String(), `"id":"`, `"`)
	if w := s.admin.do("DELETE", "/api/me/sessions/"+current, ""); w.Code != http.StatusConflict {
		t.Errorf("ending the current session: %d", w.Code)
	}

	// End all other sessions.
	again, _ := s.login("admin", goodPassword)
	if w := s.admin.do("DELETE", "/api/me/sessions", ""); w.Code != http.StatusOK {
		t.Fatalf("end others: %d", w.Code)
	}
	if w := again.do("GET", "/api/exporters", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("another session survived: %d", w.Code)
	}
	if w := s.admin.do("GET", "/api/exporters", ""); w.Code != http.StatusOK {
		t.Errorf("the current session must survive: %d", w.Code)
	}
}

func TestBrowserName(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0":                                                "Firefox on Linux",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36":           "Chrome on Windows",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0 Safari/537.36 Edg/130.0":                     "Edge on Windows",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15": "Safari on macOS",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1":   "Safari on iOS",
		"curl/8.5.0": "curl",
		"":           "Unknown browser",
	} {
		if got := browserName(ua); got != want {
			t.Errorf("%q: %q, want %q", ua, got, want)
		}
	}
}
