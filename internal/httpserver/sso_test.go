package httpserver

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/setup"
	"github.com/jkop-xyz/flowmon/internal/sso"
)

const (
	testPublicURL    = "http://flowmon.test"
	testClientID     = "flowmon"
	testClientSecret = "s3cret-from-the-provider"
)

// fakeIDP is an OpenID Connect provider: discovery, keys, a token endpoint that checks
// PKCE and the client secret, and signed ID tokens.
type fakeIDP struct {
	t      *testing.T
	srv    *httptest.Server
	key    *rsa.PrivateKey
	mu     sync.Mutex
	codes  map[string]issued
	tweak  func(claims map[string]any) // changes the ID token before it is signed
	logout bool
}

type issued struct {
	nonce, challenge string
	claims           map[string]any
}

func newFakeIDP(t *testing.T) *fakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeIDP{t: t, key: key, codes: map[string]issued{}, logout: true}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		doc := map[string]any{"issuer": p.srv.URL, "authorization_endpoint": p.srv.URL + "/authorize", "token_endpoint": p.srv.URL + "/token",
			"jwks_uri": p.srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}}
		if p.logout {
			doc["end_session_endpoint"] = p.srv.URL + "/logout"
		}
		_ = json.NewEncoder(w).Encode(doc)
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		e := big.NewInt(int64(key.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": b64(key.N.Bytes()), "e": b64(e)}}})
	})
	mux.HandleFunc("POST /token", p.token)
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (p *fakeIDP) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	id, secretGiven, basic := r.BasicAuth()
	if !basic {
		id, secretGiven = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	p.mu.Lock()
	entry, ok := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code"))
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if id != testClientID || secretGiven != testClientSecret || !ok || b64(sum[:]) != entry.challenge {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	claims := map[string]any{"iss": p.srv.URL, "aud": testClientID, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": entry.nonce}
	for k, v := range entry.claims {
		claims[k] = v
	}
	if p.tweak != nil {
		p.tweak(claims)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": p.sign(claims)})
}

func (p *fakeIDP) sign(claims map[string]any) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	body, _ := json.Marshal(claims)
	input := b64(header) + "." + b64(body)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	if err != nil {
		p.t.Fatal(err)
	}
	return input + "." + b64(sig)
}

// authorize plays the person's visit to the provider: it takes the URL Flowmon sent the
// browser to, signs them in with the given claims, and returns the callback to visit.
func (p *fakeIDP) authorize(location string, claims map[string]any) string {
	p.t.Helper()
	u, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, p.srv.URL+"/authorize") {
		p.t.Fatalf("not sent to the provider: %q", location)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("response_type") != "code" || q.Get("client_id") != testClientID {
		p.t.Fatalf("authorization request %v", q)
	}
	if q.Get("redirect_uri") != testPublicURL+"/api/auth/oidc/callback" {
		p.t.Fatalf("redirect_uri %q", q.Get("redirect_uri"))
	}
	code := "code-" + b64(randBytes())
	p.mu.Lock()
	p.codes[code] = issued{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), claims: claims}
	p.mu.Unlock()
	return "/api/auth/oidc/callback?code=" + code + "&state=" + url.QueryEscape(q.Get("state"))
}

func randBytes() []byte {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return b
}

// browser is a client with a cookie jar.
type browser struct {
	t       *testing.T
	h       http.Handler
	cookies map[string]*http.Cookie
}

func (b *browser) do(method, target, body string) *httptest.ResponseRecorder {
	b.t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = "192.168.88.44:5000"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return w
}

func (b *browser) login(username string) {
	b.t.Helper()
	if w := b.do("POST", "/api/auth/login", `{"username":"`+username+`","password":"long enough password"}`); w.Code != http.StatusOK {
		b.t.Fatalf("login %s: %d %s", username, w.Code, w.Body.String())
	}
}

// ssoEnv is a Flowmon with an App Store, an admin and single sign-on from the environment.
type ssoEnv struct {
	t      *testing.T
	idp    *fakeIDP
	store  *appstore.Store
	holder *appstore.Holder
	mgr    *sso.Manager
	h      http.Handler
	cfg    *sso.Config
}

func newSSOEnv(t *testing.T, mutate func(*sso.Config)) *ssoEnv {
	t.Helper()
	dir := t.TempDir()
	idp := newFakeIDP(t)
	holder := &appstore.Holder{}
	t.Cleanup(func() {
		if s := holder.Get(); s != nil {
			s.Close()
		}
	})
	m := auth.NewManager(holder.Get, auth.Options{})
	ctrl := setup.New(setup.Options{Holder: holder, Auth: m, BootstrapPath: filepath.Join(dir, "bootstrap.json"), DefaultSQLitePath: filepath.Join(dir, "flowmon.db")})
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	var env *sso.Config
	if mutate != nil {
		c := sso.Defaults()
		c.Issuer, c.ClientID, c.ClientSecret = idp.srv.URL, testClientID, testClientSecret
		mutate(&c)
		env = &c
	}
	mgr := sso.New(sso.Options{Env: env, Store: holder.Usable, Box: box, PublicURL: func() string { return testPublicURL }})
	h := New(Options{UI: builtUI, Auth: m, Setup: ctrl, SSO: mgr, AppStore: holder, Now: time.Now})
	admin := &browser{t: t, h: h, cookies: map[string]*http.Cookie{}}
	admin.do("POST", "/api/setup/database", `{"token":"`+ctrl.Token()+`","database":{"driver":"sqlite"}}`)
	if w := admin.do("POST", "/api/setup/admin", `{"token":"`+ctrl.Token()+`","username":"admin","password":"long enough password"}`); w.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", w.Code, w.Body.String())
	}
	return &ssoEnv{t: t, idp: idp, store: holder.Get(), holder: holder, mgr: mgr, h: h, cfg: env}
}

func (e *ssoEnv) browser() *browser {
	return &browser{t: e.t, h: e.h, cookies: map[string]*http.Cookie{}}
}

func (e *ssoEnv) addUser(name, role string) appstore.User {
	e.t.Helper()
	hash, _ := auth.HashPassword("long enough password")
	u, err := e.store.CreateUser(context.Background(), name, hash, role, time.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *ssoEnv) link(u appstore.User, subject string) {
	e.t.Helper()
	if err := e.store.AddIdentity(context.Background(), e.idp.srv.URL, subject, u.ID, time.Now()); err != nil {
		e.t.Fatal(err)
	}
}

// signIn runs the whole login flow in b with the claims the provider will assert, and
// returns the final redirect.
func (e *ssoEnv) signIn(b *browser, claims map[string]any) string {
	e.t.Helper()
	w := b.do("GET", "/api/auth/oidc/start", "")
	if w.Code != http.StatusFound {
		e.t.Fatalf("start: %d %s", w.Code, w.Body.String())
	}
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, e.idp.srv.URL) { // refused before leaving Flowmon
		return loc
	}
	w = b.do("GET", e.idp.authorize(loc, claims), "")
	if w.Code != http.StatusFound {
		e.t.Fatalf("callback: %d %s", w.Code, w.Body.String())
	}
	return w.Header().Get("Location")
}

func (e *ssoEnv) sessionOf(b *browser) (username, role string) {
	e.t.Helper()
	w := b.do("GET", "/api/auth/session", "")
	if w.Code != http.StatusOK {
		return "", ""
	}
	var got struct {
		User struct{ Username, Role string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		e.t.Fatal(err)
	}
	return got.User.Username, got.User.Role
}

func (e *ssoEnv) roleOf(name string) string {
	e.t.Helper()
	u, err := e.store.UserByUsername(context.Background(), name)
	if err != nil {
		e.t.Fatalf("user %s: %v", name, err)
	}
	return u.Role
}

func (e *ssoEnv) hasUser(name string) bool {
	_, err := e.store.UserByUsername(context.Background(), name)
	return err == nil
}

func wantRedirect(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("redirected to %q, want %q", got, want)
	}
}

// ssoError is where a failed sign-in sends the browser: back to the login page with
// the code of what went wrong, never a sentence.
func ssoError(code string) string { return testPublicURL + "/login?sso_error=" + code }

func TestSSOCreatesAndSignsInUsers(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers = true })
	b := e.browser()
	claims := map[string]any{"sub": "sub-alice", "preferred_username": "Alice", "email": "alice@example.com"}
	wantRedirect(t, e.signIn(b, claims), testPublicURL+"/")
	if name, role := e.sessionOf(b); name != "alice" || role != "viewer" {
		t.Errorf("signed in as %q (%s)", name, role)
	}
	// Same subject again: the same user, no new account.
	b2 := e.browser()
	wantRedirect(t, e.signIn(b2, claims), testPublicURL+"/")
	if name, _ := e.sessionOf(b2); name != "alice" {
		t.Errorf("second sign-in as %q", name)
	}
	if e.hasUser("alice-2") {
		t.Error("a second account was made for the same subject")
	}
	// No password to guess.
	if w := e.browser().do("POST", "/api/auth/login", `{"username":"alice","password":""}`); w.Code != http.StatusUnauthorized {
		t.Errorf("password login of an SSO user: %d", w.Code)
	}
	// The Users page says how they sign in.
	admin := e.browser()
	admin.login("admin")
	var list struct {
		Users []struct{ Username, SignIn string }
	}
	_ = json.Unmarshal(admin.do("GET", "/api/users", "").Body.Bytes(), &list)
	got := map[string]string{}
	for _, u := range list.Users {
		got[u.Username] = u.SignIn
	}
	if got["alice"] != "sso" || got["admin"] != "password" {
		t.Errorf("sign-in column %v", got)
	}
}

func TestSSOUnknownSubjectWithCreateOff(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	b := e.browser()
	loc := e.signIn(b, map[string]any{"sub": "stranger", "preferred_username": "eve"})
	wantRedirect(t, loc, ssoError("not_added"))
	if e.hasUser("eve") {
		t.Error("a user was created")
	}
	if name, _ := e.sessionOf(b); name != "" {
		t.Errorf("signed in as %q", name)
	}
}

func TestSSOLinkedUserSignsInWithoutCreateOn(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	u := e.addUser("carol", "operator")
	e.link(u, "sub-carol")
	b := e.browser()
	wantRedirect(t, e.signIn(b, map[string]any{"sub": "sub-carol"}), testPublicURL+"/")
	if name, role := e.sessionOf(b); name != "carol" || role != "operator" {
		t.Errorf("signed in as %q (%s)", name, role)
	}
}

func TestSSOGroupsMapToRoles(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {
		c.CreateUsers = true
		c.AdminGroup, c.OperatorGroup, c.ViewerGroup = "fm-admins", "fm-ops", "fm-viewers"
	})
	for _, tc := range []struct {
		name   string
		groups any
		role   string // "" is refused
	}{
		{"ada", []string{"fm-admins"}, "admin"},
		{"olive", []string{"other", "fm-ops"}, "operator"},
		{"vic", []string{"fm-viewers"}, "viewer"},
		{"both", []string{"fm-viewers", "fm-ops", "fm-admins"}, "admin"},
		{"single", "fm-ops", "operator"},
		{"nobody", []string{"unrelated"}, ""},
		{"nogroups", nil, ""},
	} {
		claims := map[string]any{"sub": "sub-" + tc.name, "preferred_username": tc.name}
		if tc.groups != nil {
			claims["groups"] = tc.groups
		}
		b := e.browser()
		loc := e.signIn(b, claims)
		if tc.role == "" {
			wantRedirect(t, loc, ssoError("no_group"))
			if e.hasUser(tc.name) {
				t.Errorf("%s: a user was created for a refused sign-in", tc.name)
			}
			continue
		}
		wantRedirect(t, loc, testPublicURL+"/")
		if name, role := e.sessionOf(b); name != tc.name || role != tc.role {
			t.Errorf("%s: signed in as %q (%s), want %s", tc.name, name, role, tc.role)
		}
	}
}

func TestSSOCustomGroupsClaim(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {
		c.CreateUsers, c.GroupsClaim, c.AdminGroup = true, "roles", "boss"
	})
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "s", "preferred_username": "bo", "roles": []string{"boss"}, "groups": []string{"ignored"}})
	if _, role := e.sessionOf(b); role != "admin" {
		t.Errorf("role %q", role)
	}
}

func TestSSORoleFollowsGroupsAndEndsOtherSessions(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.AdminGroup, c.OperatorGroup, c.ViewerGroup = "a", "o", "v" })
	e.addUser("root", "admin") // so demoting dana isn't the last admin
	dana := e.addUser("dana", "admin")
	e.link(dana, "sub-dana")
	old := e.browser()
	old.login("dana")
	if _, role := e.sessionOf(old); role != "admin" {
		t.Fatalf("role %q", role)
	}
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "sub-dana", "groups": []string{"v"}})
	if _, role := e.sessionOf(b); role != "viewer" {
		t.Errorf("new session role %q", role)
	}
	if e.roleOf("dana") != "viewer" {
		t.Errorf("stored role %q", e.roleOf("dana"))
	}
	if name, _ := e.sessionOf(old); name != "" {
		t.Error("the old session survived a role change")
	}
}

func TestSSOWithoutGroupSettingsKeepsFlowmonRole(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	u := e.addUser("erin", "operator")
	e.link(u, "sub-erin")
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "sub-erin", "groups": []string{"admins"}})
	if _, role := e.sessionOf(b); role != "operator" {
		t.Errorf("role %q", role)
	}
}

func TestSSORefusesDemotingTheLastAdmin(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.AdminGroup, c.ViewerGroup = "a", "v" })
	// The only active admin, besides the setup admin who is disabled below.
	admin, _ := e.store.UserByUsername(context.Background(), "admin")
	disabled := true
	if err := e.store.UpdateUser(context.Background(), admin.ID, appstore.UserChange{Disabled: &disabled}); err == nil {
		t.Fatal("setup admin is the last admin yet could be disabled")
	}
	last := e.addUser("last", "admin")
	e.link(last, "sub-last")
	if err := e.store.UpdateUser(context.Background(), admin.ID, appstore.UserChange{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	loc := e.signIn(b, map[string]any{"sub": "sub-last", "groups": []string{"v"}})
	wantRedirect(t, loc, ssoError("last_admin"))
	if e.roleOf("last") != "admin" {
		t.Errorf("role became %q", e.roleOf("last"))
	}
	if name, _ := e.sessionOf(b); name != "" {
		t.Errorf("signed in as %q", name)
	}
}

func TestSSORefusesDisabledUsers(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	u := e.addUser("frank", "viewer")
	e.link(u, "sub-frank")
	off := true
	if err := e.store.UpdateUser(context.Background(), u.ID, appstore.UserChange{Disabled: &off}); err != nil {
		t.Fatal(err)
	}
	b := e.browser()
	wantRedirect(t, e.signIn(b, map[string]any{"sub": "sub-frank"}), ssoError("disabled"))
	if name, _ := e.sessionOf(b); name != "" {
		t.Errorf("signed in as %q", name)
	}
}

// A provider that lets people pick their email must not be able to take over an account.
func TestSSONeverMatchesByEmailOrUsername(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	victim := e.addUser("grace", "admin")
	if err := e.store.SetEmail(context.Background(), victim.ID, "grace@example.com"); err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{"sub": "sub-mallory", "preferred_username": "grace", "email": "grace@example.com", "email_verified": true}

	b := e.browser()
	wantRedirect(t, e.signIn(b, claims), ssoError("not_added"))
	if name, _ := e.sessionOf(b); name != "" {
		t.Fatalf("signed in as %q", name)
	}

	e.cfg.CreateUsers = true
	b = e.browser()
	wantRedirect(t, e.signIn(b, claims), testPublicURL+"/")
	if name, role := e.sessionOf(b); name != "grace-2" || role != "viewer" {
		t.Errorf("signed in as %q (%s), want a new grace-2 viewer", name, role)
	}
	if u, err := e.store.UserByIdentity(context.Background(), e.idp.srv.URL, "sub-mallory"); err != nil || u.ID == victim.ID {
		t.Errorf("identity went to %v (%v)", u.Username, err)
	}
}

func TestSSOUsernameFromEmailAndMadeValid(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers = true })
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "s1", "email": "jo.smith+news@example.com"})
	if name, _ := e.sessionOf(b); name != "jo.smith-news" || !auth.ValidUsername(name) {
		t.Errorf("username %q", name)
	}
	b = e.browser()
	e.signIn(b, map[string]any{"sub": "s2", "preferred_username": "Zoë Ünder"})
	if name, _ := e.sessionOf(b); !auth.ValidUsername(name) {
		t.Errorf("username %q is not valid", name)
	}
}

func TestSSOChecksTheIDToken(t *testing.T) {
	for name, tweak := range map[string]func(map[string]any){
		"expired":        func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
		"wrong audience": func(c map[string]any) { c["aud"] = "someone-else" },
		"wrong issuer":   func(c map[string]any) { c["iss"] = "https://evil.example.com" },
		"wrong nonce":    func(c map[string]any) { c["nonce"] = "not-the-one-we-sent" },
		"no nonce":       func(c map[string]any) { delete(c, "nonce") },
	} {
		t.Run(name, func(t *testing.T) {
			e := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers = true })
			e.idp.tweak = tweak
			b := e.browser()
			wantRedirect(t, e.signIn(b, map[string]any{"sub": "s", "preferred_username": "mallory"}), ssoError("failed"))
			if e.hasUser("mallory") {
				t.Error("a user was created from a bad token")
			}
			if name, _ := e.sessionOf(b); name != "" {
				t.Errorf("signed in as %q", name)
			}
		})
	}
}

func TestSSOChecksState(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers = true })
	claims := map[string]any{"sub": "s", "preferred_username": "mallory"}
	start := func(b *browser) string {
		w := b.do("GET", "/api/auth/oidc/start", "")
		return e.idp.authorize(w.Header().Get("Location"), claims)
	}
	fail := ssoError("failed")

	// A callback with a state that isn't ours.
	b := e.browser()
	cb := start(b)
	cb = cb[:strings.Index(cb, "&state=")] + "&state=forged"
	wantRedirect(t, b.do("GET", cb, "").Header().Get("Location"), fail)

	// A callback without having started in this browser (login CSRF).
	cb = start(e.browser())
	wantRedirect(t, e.browser().do("GET", cb, "").Header().Get("Location"), fail)

	// The state cookie can't be forged or altered.
	b = e.browser()
	cb = start(b)
	c := b.cookies[sso.StateCookie]
	// A character in the middle: the last one may carry unused bits, so changing it can
	// leave the decoded bytes the same.
	i := len(c.Value) / 2
	flip := byte('A')
	if c.Value[i] == 'A' {
		flip = 'B'
	}
	c.Value = c.Value[:i] + string(flip) + c.Value[i+1:]
	wantRedirect(t, b.do("GET", cb, "").Header().Get("Location"), fail)

	// A used state can't be replayed.
	b = e.browser()
	cb = start(b)
	saved := *b.cookies[sso.StateCookie]
	if got := b.do("GET", cb, "").Header().Get("Location"); got != testPublicURL+"/" {
		t.Fatalf("first use: %s", got)
	}
	b.cookies[sso.StateCookie] = &saved
	wantRedirect(t, b.do("GET", cb, "").Header().Get("Location"), fail)

	if e.hasUser("mallory-2") {
		t.Error("extra user")
	}
}

func TestSSOStateCookieIsHardened(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	w := e.browser().do("GET", "/api/auth/oidc/start", "")
	var c *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == sso.StateCookie {
			c = ck
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 600 {
		t.Fatalf("state cookie %+v", c)
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	if strings.Contains(c.Value, u.Query().Get("state")) || strings.Contains(c.Value, u.Query().Get("nonce")) {
		t.Error("the state cookie carries state or nonce in the clear")
	}
}

func TestSSOProviderErrorShowsAShortSentence(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	b := e.browser()
	b.do("GET", "/api/auth/oidc/start", "")
	w := b.do("GET", "/api/auth/oidc/callback?error=access_denied&error_description=secret+details&state=x", "")
	wantRedirect(t, w.Header().Get("Location"), ssoError("failed"))
}

func TestSSOLinkFromProfile(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {}) // creating users is off: linking is separate
	e.addUser("henry", "operator")
	b := e.browser()
	b.login("henry")

	var st struct{ Enabled, Linked, HasPassword bool }
	_ = json.Unmarshal(b.do("GET", "/api/me/sso", "").Body.Bytes(), &st)
	if !st.Enabled || st.Linked || !st.HasPassword {
		t.Fatalf("before: %+v", st)
	}
	w := b.do("POST", "/api/me/sso/link", "{}")
	var started struct{ URL string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &started) != nil {
		t.Fatalf("link: %d %s", w.Code, w.Body.String())
	}
	cb := e.idp.authorize(started.URL, map[string]any{"sub": "sub-henry", "preferred_username": "someone-else"})
	wantRedirect(t, b.do("GET", cb, "").Header().Get("Location"), testPublicURL+"/profile?sso=linked")
	_ = json.Unmarshal(b.do("GET", "/api/me/sso", "").Body.Bytes(), &st)
	if !st.Linked {
		t.Fatal("not linked")
	}

	// Now SSO signs henry in, to his existing account.
	b2 := e.browser()
	wantRedirect(t, e.signIn(b2, map[string]any{"sub": "sub-henry"}), testPublicURL+"/")
	if name, role := e.sessionOf(b2); name != "henry" || role != "operator" {
		t.Errorf("signed in as %q (%s)", name, role)
	}

	// The admin sees both ways in.
	admin := e.browser()
	admin.login("admin")
	if body := admin.do("GET", "/api/users", "").Body.String(); !strings.Contains(body, `"signIn":"password+sso"`) {
		t.Errorf("users %s", body)
	}

	// Unlink: SSO stops working, the password stays.
	if w := b.do("DELETE", "/api/me/sso", ""); w.Code != http.StatusOK {
		t.Fatalf("unlink: %d %s", w.Code, w.Body.String())
	}
	wantRedirect(t, e.signIn(e.browser(), map[string]any{"sub": "sub-henry"}), ssoError("not_added"))
	e.browser().login("henry")
}

func TestSSOLinkRefusals(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	other := e.addUser("ida", "viewer")
	e.link(other, "sub-shared")
	e.addUser("jack", "viewer")

	// A subject linked to someone else can't be linked again.
	b := e.browser()
	b.login("jack")
	var started struct{ URL string }
	_ = json.Unmarshal(b.do("POST", "/api/me/sso/link", "{}").Body.Bytes(), &started)
	wantRedirect(t, b.do("GET", e.idp.authorize(started.URL, map[string]any{"sub": "sub-shared"}), "").Header().Get("Location"),
		testPublicURL+"/profile?sso_error=already_taken")

	// A link flow only completes for the user who started it.
	b = e.browser()
	b.login("jack")
	_ = json.Unmarshal(b.do("POST", "/api/me/sso/link", "{}").Body.Bytes(), &started)
	cb := e.idp.authorize(started.URL, map[string]any{"sub": "sub-new"})
	b.do("POST", "/api/auth/logout", "{}")
	b.login("ida")
	loc := b.do("GET", cb, "").Header().Get("Location")
	if !strings.Contains(loc, "sso_error=") {
		t.Errorf("link finished for another user: %s", loc)
	}
	if _, err := e.store.UserByIdentity(context.Background(), e.idp.srv.URL, "sub-new"); err == nil {
		t.Error("identity was linked")
	}
}

func TestSSOLinkAndUnlinkRefuseTokens(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	e.link(e.addUser("henry", "operator"), "sub-henry")
	b := e.browser()
	b.login("henry")
	var token struct{ Secret string }
	_ = json.Unmarshal(b.do("POST", "/api/me/tokens", `{"name":"x","expiry":"30d","permissions":["read","preferences:write"]}`).Body.Bytes(), &token)
	for _, route := range [][2]string{{"POST", "/api/me/sso/link"}, {"DELETE", "/api/me/sso"}} {
		r := httptest.NewRequest(route[0], route[1], strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token.Secret)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s %s with a token: %d %s", route[0], route[1], w.Code, w.Body.String())
		}
	}
	wantRedirect(t, e.signIn(e.browser(), map[string]any{"sub": "sub-henry"}), testPublicURL+"/")
}

func TestSSOUnlinkRefusedWithoutPassword(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers = true })
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "s", "preferred_username": "kim"})
	var st struct{ Linked, HasPassword bool }
	_ = json.Unmarshal(b.do("GET", "/api/me/sso", "").Body.Bytes(), &st)
	if !st.Linked || st.HasPassword {
		t.Errorf("%+v", st)
	}
	if w := b.do("DELETE", "/api/me/sso", ""); w.Code != http.StatusConflict {
		t.Errorf("unlink: %d", w.Code)
	}
}

// An admin with no password can't reset their own on the Users page, so the Profile gives them one.
func TestSSOAdminSetsAFirstPassword(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers, c.AdminGroup, c.ViewerGroup = true, "a", "v" })
	const body = `{"currentPassword":"","newPassword":"my first password"}`
	viewer := e.browser()
	e.signIn(viewer, map[string]any{"sub": "v", "preferred_username": "vic", "groups": []string{"v"}})
	if w := viewer.do("POST", "/api/me/password", body); w.Code != http.StatusConflict {
		t.Errorf("a viewer's first password: %d %s", w.Code, w.Body.String())
	}
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "k", "preferred_username": "kim", "groups": []string{"a"}})
	if w := b.do("POST", "/api/me/password", body); w.Code != http.StatusOK {
		t.Fatalf("an admin's first password: %d %s", w.Code, w.Body.String())
	}
	if w := b.do("GET", "/api/users", ""); w.Code != http.StatusOK {
		t.Errorf("the session after it: %d", w.Code)
	}
	if w := e.browser().do("POST", "/api/auth/login", `{"username":"kim","password":"my first password"}`); w.Code != http.StatusOK {
		t.Errorf("sign-in with it: %d %s", w.Code, w.Body.String())
	}
	if w := b.do("POST", "/api/me/password", `{"newPassword":"another password"}`); w.Code != http.StatusForbidden {
		t.Errorf("the next change without the current one: %d", w.Code)
	}
}

func TestSSOLogoutUsesTheProvidersEndpoint(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers = true })
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "s", "preferred_username": "lena"})
	w := b.do("POST", "/api/auth/logout", "{}")
	var out struct{ Redirect string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if !strings.HasPrefix(out.Redirect, e.idp.srv.URL+"/logout?") || !strings.Contains(out.Redirect, "client_id="+testClientID) {
		t.Errorf("logout %s", w.Body.String())
	}
	if name, _ := e.sessionOf(b); name != "" {
		t.Error("still signed in")
	}

	// A password session logs out locally.
	pw := e.browser()
	pw.login("admin")
	if w := pw.do("POST", "/api/auth/logout", "{}"); strings.Contains(w.Body.String(), "redirect") {
		t.Errorf("password logout %s", w.Body.String())
	}

	// A provider without an end_session_endpoint: local logout only.
	e2 := newSSOEnv(t, func(c *sso.Config) { c.CreateUsers = true })
	e2.idp.logout = false
	b = e2.browser()
	e2.signIn(b, map[string]any{"sub": "s", "preferred_username": "lena"})
	if w := b.do("POST", "/api/auth/logout", "{}"); strings.Contains(w.Body.String(), "redirect") {
		t.Errorf("logout %s", w.Body.String())
	}
}

func TestSSOMethods(t *testing.T) {
	off := newSSOEnv(t, nil)
	if body := off.browser().do("GET", "/api/auth/methods", "").Body.String(); !strings.Contains(body, `"enabled":false`) {
		t.Errorf("off: %s", body)
	}
	if w := off.browser().do("GET", "/api/auth/oidc/start", ""); w.Header().Get("Location") != ssoError("not_configured") {
		t.Errorf("start while off: %d %s", w.Code, w.Header().Get("Location"))
	}
	on := newSSOEnv(t, func(c *sso.Config) { c.ButtonLabel = "Sign in with Pocket ID" })
	if body := on.browser().do("GET", "/api/auth/methods", "").Body.String(); !strings.Contains(body, `"enabled":true`) || !strings.Contains(body, "Sign in with Pocket ID") {
		t.Errorf("on: %s", body)
	}
}

func TestSSOSettingsFromTheUI(t *testing.T) {
	e := newSSOEnv(t, nil)
	admin := e.browser()
	admin.login("admin")
	body := fmt.Sprintf(`{"issuer":%q,"clientId":%q,"clientSecret":%q,"adminGroup":"fm-admins","createUsers":true,"buttonLabel":"Sign in with Authentik"}`,
		e.idp.srv.URL, testClientID, testClientSecret)
	w := admin.do("PUT", "/api/settings/sso", body)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), testClientSecret) {
		t.Error("the response contains the client secret")
	}
	var got ssoSettingsJSON
	_ = json.Unmarshal(admin.do("GET", "/api/settings/sso", "").Body.Bytes(), &got)
	if !got.ClientSecretSet || got.Locked || got.AdminGroup != "fm-admins" || !got.CreateUsers || got.RedirectURL != testPublicURL+"/api/auth/oidc/callback" ||
		strings.Join(got.Scopes, " ") != "openid profile email groups" || got.GroupsClaim != "groups" {
		t.Errorf("settings %+v", got)
	}
	raw, err := e.store.Setting(context.Background(), "oidc_config")
	if err != nil || strings.Contains(raw, testClientSecret) || !strings.Contains(raw, "enc:v1:") {
		t.Errorf("stored %q (%v): the secret must be sealed", raw, err)
	}

	// A later save without a secret keeps it, and sign-in works with the stored setup.
	if w := admin.do("PUT", "/api/settings/sso", `{"viewerGroup":"fm-viewers"}`); w.Code != http.StatusOK {
		t.Fatalf("second save: %d %s", w.Code, w.Body.String())
	}
	b := e.browser()
	wantRedirect(t, e.signIn(b, map[string]any{"sub": "s", "preferred_username": "mona", "groups": []string{"fm-viewers"}}), testPublicURL+"/")
	if name, role := e.sessionOf(b); name != "mona" || role != "viewer" {
		t.Errorf("signed in as %q (%s)", name, role)
	}

	// Typos are caught while saving.
	if w := admin.do("PUT", "/api/settings/sso", `{"issuer":"`+e.idp.srv.URL+`/nope"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad issuer: %d %s", w.Code, w.Body.String())
	}
	if w := admin.do("PUT", "/api/settings/sso", `{"issuer":"ftp://x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad scheme: %d", w.Code)
	}

	// Only admins reach the page.
	viewer := e.addUser("viewer", "viewer")
	_ = viewer
	v := e.browser()
	v.login("viewer")
	if w := v.do("GET", "/api/settings/sso", ""); w.Code != http.StatusForbidden {
		t.Errorf("viewer: %d", w.Code)
	}
}

func TestSSOEnvironmentLocksTheSettings(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) {})
	admin := e.browser()
	admin.login("admin")
	var got ssoSettingsJSON
	w := admin.do("GET", "/api/settings/sso", "")
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if !got.Locked || got.Env != "FLOWMON_OIDC_ISSUER" || !got.ClientSecretSet || strings.Contains(w.Body.String(), testClientSecret) {
		t.Errorf("settings %s", w.Body.String())
	}
	if w := admin.do("PUT", "/api/settings/sso", `{"buttonLabel":"x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("save while locked: %d", w.Code)
	}
}

// The stored client secret goes only to the provider it was entered for.
func TestSSOClientSecretStaysWithItsIssuer(t *testing.T) {
	e := newSSOEnv(t, nil)
	admin := e.browser()
	admin.login("admin")
	body := fmt.Sprintf(`{"issuer":%q,"clientId":%q,"clientSecret":%q}`, e.idp.srv.URL, testClientID, testClientSecret)
	if w := admin.do("PUT", "/api/settings/sso", body); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	other := newFakeIDP(t)
	if w := admin.do("PUT", "/api/settings/sso", `{"issuer":"`+other.srv.URL+`"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "client secret again") {
		t.Errorf("new issuer with the stored secret: %d %s", w.Code, w.Body.String())
	}
	var got ssoSettingsJSON
	_ = json.Unmarshal(admin.do("GET", "/api/settings/sso", "").Body.Bytes(), &got)
	if got.Issuer != e.idp.srv.URL {
		t.Errorf("issuer = %q, want the old one kept", got.Issuer)
	}
	// Changing something else keeps it; entering it again moves it.
	if w := admin.do("PUT", "/api/settings/sso", `{"buttonLabel":"Sign in"}`); w.Code != http.StatusOK {
		t.Errorf("label: %d %s", w.Code, w.Body.String())
	}
	if w := admin.do("PUT", "/api/settings/sso", `{"issuer":"`+other.srv.URL+`","clientSecret":"another secret"}`); w.Code != http.StatusOK {
		t.Errorf("new issuer with a new secret: %d %s", w.Code, w.Body.String())
	}
}
