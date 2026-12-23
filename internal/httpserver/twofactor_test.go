package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/totp"
)

// tfa is a user of the test server with an authenticator app, which is the secret and
// the test's clock.
type tfa struct {
	s        *usersServer
	username string
	secret   []byte
	// browser is the user's signed-in session; nil until they sign in.
	browser *client
	// recovery holds the codes shown when they turned 2FA on.
	recovery []string
}

// code is what the user's app shows at the test's clock plus offset steps.
func (u *tfa) code(offset int64) string {
	return totp.Code(u.secret, totp.Step(u.s.now)+offset)
}

// nextStep moves the clock into the next time step, as a user waiting for a fresh code.
func (s *usersServer) nextStep() { s.now = s.now.Add(totp.Period) }

// withTwoFactor adds a user and has them turn 2FA on as they would in the profile.
func (s *usersServer) withTwoFactor(username, role string) *tfa {
	s.t.Helper()
	s.addUser(username, role, "one-time password")
	b, code := s.login(username, "one-time password")
	if code != http.StatusOK {
		s.t.Fatalf("first login: %d", code)
	}
	if w := b.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"`+goodPassword+`"}`); w.Code != http.StatusOK {
		s.t.Fatalf("password change: %d %s", w.Code, w.Body.String())
	}
	u := &tfa{s: s, username: username, browser: b}
	u.turnOn()
	return u
}

func (u *tfa) turnOn() {
	t := u.s.t
	t.Helper()
	w := u.browser.do("POST", "/api/me/2fa/setup", "{}")
	var setup struct{ Secret, URI string }
	if err := json.Unmarshal(w.Body.Bytes(), &setup); err != nil || w.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", w.Code, w.Body.String())
	}
	secret, err := totp.DecodeSecret(setup.Secret)
	if err != nil || !strings.Contains(setup.URI, "secret="+setup.Secret) || !strings.Contains(setup.URI, "Flowmon:"+u.username) {
		t.Fatalf("setup answer %+v: %v", setup, err)
	}
	u.secret = secret
	w = u.browser.do("POST", "/api/me/2fa/enable", `{"code":"`+u.code(0)+`"}`)
	var enabled struct{ RecoveryCodes []string }
	if err := json.Unmarshal(w.Body.Bytes(), &enabled); err != nil || w.Code != http.StatusOK || len(enabled.RecoveryCodes) != auth.RecoveryCodeCount {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	u.recovery = enabled.RecoveryCodes
	u.s.nextStep() // the code that confirmed the setup is spent
}

// password signs in with the password and returns the browser and the challenge.
func (u *tfa) password() (*client, string, int) {
	b := &client{t: u.s.t, h: u.s.h}
	w := b.do("POST", "/api/auth/login", `{"username":"`+u.username+`","password":"`+goodPassword+`"}`)
	var got struct{ TwoFactor struct{ Challenge string } }
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	return b, got.TwoFactor.Challenge, w.Code
}

func (s *usersServer) status(t *testing.T, c *client, method, path, body string) int {
	t.Helper()
	return c.do(method, path, body).Code
}

func TestPasswordThenAppCodeSignsIn(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")

	b, challenge, code := ann.password()
	if code != http.StatusOK || challenge == "" {
		t.Fatalf("password step: %d", code)
	}
	if slices.ContainsFunc(b.cookies, func(c *http.Cookie) bool { return c.Name == auth.CookieName }) {
		t.Error("a password alone started a session")
	}
	if got := s.status(t, b, "GET", "/api/exporters", ""); got != http.StatusUnauthorized {
		t.Errorf("before the code: %d", got)
	}
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+challenge+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusOK {
		t.Fatalf("with the code: %d %s", w.Code, w.Body.String())
	}
	if got := s.status(t, b, "GET", "/api/exporters", ""); got != http.StatusOK {
		t.Errorf("after the code: %d", got)
	}

	// The same code works once: a second sign-in with it is refused, the next one is not.
	b2, ch2, _ := ann.password()
	if w := b2.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch2+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "already used") {
		t.Errorf("reused code: %d %s", w.Code, w.Body.String())
	}
	s.nextStep()
	if w := b2.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch2+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusOK {
		t.Errorf("next code: %d %s", w.Code, w.Body.String())
	}
}

func TestAppCodesAllowOneStepOfClockDrift(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	for _, tc := range []struct {
		offset int64
		want   int
	}{{3, http.StatusForbidden}, {1, http.StatusOK}} {
		b, ch, _ := ann.password()
		if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+ann.code(tc.offset)+`"}`); w.Code != tc.want {
			t.Errorf("offset %d: %d %s", tc.offset, w.Code, w.Body.String())
		}
	}
	// A code from before the last accepted one is stale even inside the window.
	s.nextStep()
	b, ch, _ := ann.password()
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+ann.code(-1)+`"}`); w.Code != http.StatusForbidden {
		t.Errorf("older step: %d", w.Code)
	}
}

func TestRecoveryCodeWorksOnceAndShowsInTheCount(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	spaced := strings.ToUpper(ann.recovery[0]) // case and dashes don't matter

	b, ch, _ := ann.password()
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+spaced+`"}`); w.Code != http.StatusOK {
		t.Fatalf("recovery code: %d %s", w.Code, w.Body.String())
	}
	var status struct{ RecoveryCodesLeft int }
	if err := json.Unmarshal(b.do("GET", "/api/me/2fa", "").Body.Bytes(), &status); err != nil || status.RecoveryCodesLeft != auth.RecoveryCodeCount-1 {
		t.Errorf("codes left: %+v %v", status, err)
	}

	b2, ch2, _ := ann.password()
	if w := b2.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch2+`","code":"`+ann.recovery[0]+`"}`); w.Code != http.StatusForbidden {
		t.Errorf("reused recovery code: %d %s", w.Code, w.Body.String())
	}
	if w := b2.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch2+`","code":"`+ann.recovery[1]+`"}`); w.Code != http.StatusOK {
		t.Errorf("another recovery code: %d %s", w.Code, w.Body.String())
	}
}

func TestWrongCodesAreRateLimitedAndEndThePendingLogin(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	b, ch, _ := ann.password()
	for i := 0; i < 5; i++ {
		if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"000000"}`); w.Code != http.StatusForbidden {
			t.Fatalf("wrong code %d: %d", i, w.Code)
		}
	}
	// The pending login is gone after five wrong codes, even for the right one.
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusGone {
		t.Errorf("used-up challenge: %d", w.Code)
	}
	// Starting over doesn't reset the user's failures: the right code is refused too.
	b2, ch2, _ := ann.password()
	if w := b2.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch2+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("after too many wrong codes: %d %s", w.Code, w.Body.String())
	}
	// It passes once the window does.
	s.now = s.now.Add(16 * time.Minute)
	b3, ch3, _ := ann.password()
	if w := b3.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch3+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusOK {
		t.Errorf("after the window: %d %s", w.Code, w.Body.String())
	}
}

func TestPendingLoginExpiresAndIsNotAGuessableSession(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	b, ch, _ := ann.password()
	s.now = s.now.Add(auth.PendingTTL + time.Second)
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusGone {
		t.Errorf("expired: %d", w.Code)
	}
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"made-up","code":"`+ann.code(0)+`"}`); w.Code != http.StatusGone {
		t.Errorf("unknown: %d", w.Code)
	}
}

func TestPendingLoginEndsWhenTheAccountChanges(t *testing.T) {
	ctx := context.Background()
	const newPassword = "another good password 1"
	for name, change := range map[string]func(s *usersServer, admin *client, ann *tfa, id string) error{
		"changed by the user": func(_ *usersServer, _ *client, ann *tfa, _ string) error {
			return answered(ann.browser.do("POST", "/api/me/password", `{"currentPassword":"`+goodPassword+`","newPassword":"`+newPassword+`"}`))
		},
		"reset by an admin": func(_ *usersServer, admin *client, _ *tfa, id string) error {
			return answered(admin.do("POST", "/api/users/"+id+"/password", `{"password":"`+newPassword+`"}`))
		},
		// `flowmon admin reset-password` writes to the App Store from another process.
		"reset from the command line": func(s *usersServer, _ *client, _ *tfa, id string) error {
			hash, err := auth.HashPassword(newPassword)
			if err != nil {
				return err
			}
			return s.holder.Get().SetPassword(ctx, id, hash)
		},
		"disabled": func(_ *usersServer, admin *client, _ *tfa, id string) error {
			return answered(admin.do("PUT", "/api/users/"+id, `{"disabled":true}`))
		},
		"disabled and enabled again": func(_ *usersServer, admin *client, _ *tfa, id string) error {
			return errors.Join(answered(admin.do("PUT", "/api/users/"+id, `{"disabled":true}`)), answered(admin.do("PUT", "/api/users/"+id, `{"disabled":false}`)))
		},
		"deleted": func(_ *usersServer, admin *client, _ *tfa, id string) error {
			return answered(admin.do("DELETE", "/api/users/"+id, ""))
		},
		"two-factor reset": func(s *usersServer, _ *client, _ *tfa, id string) error {
			return s.holder.Get().ClearTwoFactor(ctx, id)
		},
		"two-factor reset and set up again": func(s *usersServer, _ *client, ann *tfa, id string) error {
			if err := s.holder.Get().ClearTwoFactor(ctx, id); err != nil {
				return err
			}
			b, code := s.login("ann", goodPassword)
			if code != http.StatusOK {
				return fmt.Errorf("login: %d", code)
			}
			ann.browser = b
			ann.turnOn()
			return nil
		},
	} {
		for _, factor := range []string{"app code", "recovery code"} {
			t.Run(name+", "+factor, func(t *testing.T) {
				s := newUsersServer(t)
				ann := s.withTwoFactor("ann", "viewer")
				u, err := s.holder.Get().UserByUsername(ctx, "ann")
				if err != nil {
					t.Fatal(err)
				}
				b, ch, _ := ann.password()
				if err := change(s, s.admin, ann, u.ID); err != nil {
					t.Fatal(err)
				}
				code := ann.code(0)
				if factor == "recovery code" {
					code = ann.recovery[0]
				}
				if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+code+`"}`); w.Code != http.StatusGone {
					t.Errorf("the pending sign-in answered %d %s", w.Code, w.Body.String())
				}
				if got := s.status(t, b, "GET", "/api/exporters", ""); got != http.StatusUnauthorized {
					t.Errorf("after it: %d", got)
				}
			})
		}
	}
}

func answered(w *httptest.ResponseRecorder) error {
	if w.Code != http.StatusOK {
		return fmt.Errorf("%d %s", w.Code, w.Body.String())
	}
	return nil
}

func TestSecretsAreSealedAndRecoveryCodesHashed(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	st := s.holder.Get()
	u, _ := st.UserByUsername(context.Background(), "ann")
	state, err := st.TOTP(context.Background(), u.ID)
	if err != nil || !state.Enabled || !strings.HasPrefix(state.Sealed, "enc:v1:") || strings.Contains(state.Sealed, totp.EncodeSecret(ann.secret)) {
		t.Errorf("stored state %+v: %v", state, err)
	}
	// The stored form of a recovery code is not the code: using the plain text as a
	// hash finds nothing.
	for _, c := range ann.recovery {
		if used, _ := st.UseRecoveryCode(context.Background(), u.ID, c); used {
			t.Errorf("recovery code %s is stored in the clear", c)
		}
	}
	if n, _ := st.RecoveryCodesLeft(context.Background(), u.ID); n != auth.RecoveryCodeCount {
		t.Errorf("%d codes stored", n)
	}
}

func TestTurningOffNeedsPasswordAndCode(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	b, ch, _ := ann.password()
	b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+ann.code(0)+`"}`)
	s.nextStep()

	if w := b.do("POST", "/api/me/2fa/disable", `{"password":"nope nope nope","code":"`+ann.code(0)+`"}`); w.Code != http.StatusForbidden {
		t.Errorf("wrong password: %d", w.Code)
	}
	if w := b.do("POST", "/api/me/2fa/disable", `{"password":"`+goodPassword+`","code":"000000"}`); w.Code != http.StatusForbidden {
		t.Errorf("wrong code: %d", w.Code)
	}
	if w := b.do("POST", "/api/me/2fa/disable", `{"password":"`+goodPassword+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusOK {
		t.Fatalf("right ones: %d %s", w.Code, w.Body.String())
	}
	if _, _, code := ann.password(); code != http.StatusOK {
		t.Fatal("password step failed")
	}
	b2 := &client{t: t, h: s.h}
	if w := b2.do("POST", "/api/auth/login", `{"username":"ann","password":"`+goodPassword+`"}`); !strings.Contains(w.Body.String(), `"user"`) {
		t.Errorf("a password signs in once 2FA is off: %s", w.Body.String())
	}
}

func TestNewRecoveryCodesReplaceTheOldOnes(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	if w := ann.browser.do("POST", "/api/me/2fa/recovery-codes", `{"code":"000000"}`); w.Code != http.StatusForbidden {
		t.Errorf("wrong code: %d", w.Code)
	}
	w := ann.browser.do("POST", "/api/me/2fa/recovery-codes", `{"code":"`+ann.code(0)+`"}`)
	var got struct{ RecoveryCodes []string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.RecoveryCodes) != auth.RecoveryCodeCount {
		t.Fatalf("regenerate: %d %s", w.Code, w.Body.String())
	}
	b, ch, _ := ann.password()
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+ann.recovery[0]+`"}`); w.Code != http.StatusForbidden {
		t.Errorf("old code: %d", w.Code)
	}
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+got.RecoveryCodes[0]+`"}`); w.Code != http.StatusOK {
		t.Errorf("new code: %d %s", w.Code, w.Body.String())
	}
}

func TestAdminResetEndsSessionsAndLetsThePasswordIn(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	u, _ := s.holder.Get().UserByUsername(context.Background(), "ann")

	if w := s.admin.do("DELETE", "/api/users/"+u.ID+"/2fa", ""); w.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", w.Code, w.Body.String())
	}
	if got := s.status(t, ann.browser, "GET", "/api/exporters", ""); got != http.StatusUnauthorized {
		t.Errorf("session after reset: %d", got)
	}
	b, code := s.login("ann", goodPassword)
	if code != http.StatusOK || s.status(t, b, "GET", "/api/exporters", "") != http.StatusOK {
		t.Errorf("password only after reset: %d", code)
	}
	if w := s.admin.do("DELETE", "/api/users/"+u.ID+"/2fa", ""); w.Code != http.StatusConflict {
		t.Errorf("resetting again: %d", w.Code)
	}
	// Only admins may.
	if w := b.do("DELETE", "/api/users/"+u.ID+"/2fa", ""); w.Code != http.StatusForbidden {
		t.Errorf("as a viewer: %d", w.Code)
	}
}

func TestPolicyRequiresSetupBeforeAnythingElse(t *testing.T) {
	s := newUsersServer(t)
	s.addUser("vic", "viewer", "one-time password")
	vic, _ := s.login("vic", "one-time password")
	vic.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"`+goodPassword+`"}`)

	if w := s.admin.do("PUT", "/api/settings/two-factor", `{"require":"sometimes"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad policy: %d", w.Code)
	}
	if w := s.admin.do("PUT", "/api/settings/two-factor", `{"require":"admins"}`); w.Code != http.StatusOK {
		t.Fatalf("set admins: %d %s", w.Code, w.Body.String())
	}
	if got := s.status(t, vic, "GET", "/api/exporters", ""); got != http.StatusOK {
		t.Errorf("a viewer under an admins-only policy: %d", got)
	}
	// The admin, who has no 2FA, must set it up now.
	if w := s.admin.do("GET", "/api/exporters", ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "two-factor setup required") {
		t.Errorf("admin under the policy: %d %s", w.Code, w.Body.String())
	}
	if w := s.admin.do("GET", "/api/auth/session", ""); !strings.Contains(w.Body.String(), `"mustSetUpTwoFactor":true`) {
		t.Errorf("session: %s", w.Body.String())
	}
	admin := &tfa{s: s, username: "admin", browser: s.admin}
	admin.turnOn()
	if got := s.status(t, s.admin, "GET", "/api/exporters", ""); got != http.StatusOK {
		t.Errorf("after setting up: %d", got)
	}
	if w := s.admin.do("POST", "/api/me/2fa/disable", `{"password":"`+goodPassword+`","code":"`+admin.code(0)+`"}`); w.Code != http.StatusConflict {
		t.Errorf("turning off what the policy requires: %d", w.Code)
	}

	s.admin.do("PUT", "/api/settings/two-factor", `{"require":"all"}`)
	if w := vic.do("GET", "/api/exporters", ""); w.Code != http.StatusForbidden {
		t.Errorf("a viewer under the all policy: %d", w.Code)
	}
	if w := vic.do("POST", "/api/me/2fa/setup", "{}"); w.Code != http.StatusOK {
		t.Errorf("setup stays open: %d", w.Code)
	}
	if w := vic.do("GET", "/api/me/sessions", ""); w.Code != http.StatusForbidden {
		t.Errorf("everything else is closed: %d", w.Code)
	}
}

func TestSingleSignOnUsersAndTokensAreOutsideThePolicy(t *testing.T) {
	s := newUsersServer(t)
	ctx := context.Background()
	st := s.holder.Get()
	sso, err := st.CreateUserWithIdentity(ctx, "sso-user", "admin", "oidc", "subject-1", s.now)
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := issue(t, s.admin, "script", "30d", "read")
	s.admin.do("PUT", "/api/settings/two-factor", `{"require":"all"}`)
	if s.opts.Auth.MustSetUpTwoFactor(ctx, sso) {
		t.Error("a user with no password was sent to set up 2FA")
	}
	// A token of a user the policy covers still works: the policy governs sign-ins.
	if code := s.withToken(secret, "GET", "/api/exporters", ""); code != http.StatusOK {
		t.Errorf("token under the policy: %d", code)
	}
}

func TestTokensCannotChangeTwoFactor(t *testing.T) {
	s := newUsersServer(t)
	secret, _ := issue(t, s.admin, "script", "30d", "read", "preferences:write")
	for _, tc := range [][2]string{{"POST", "/api/me/2fa/setup"}, {"POST", "/api/me/2fa/enable"}, {"POST", "/api/me/2fa/disable"}, {"POST", "/api/me/2fa/recovery-codes"}} {
		if code := s.withToken(secret, tc[0], tc[1], `{"code":"123456","password":"x"}`); code != http.StatusForbidden {
			t.Errorf("%s %s with a token: %d", tc[0], tc[1], code)
		}
	}
}

func TestSetupNeedsAKeyAndAPassword(t *testing.T) {
	s := newUsersServer(t)
	if w := s.admin.do("POST", "/api/me/2fa/enable", `{"code":"123456"}`); w.Code != http.StatusConflict {
		t.Errorf("enable before setup: %d %s", w.Code, w.Body.String())
	}
	if w := s.admin.do("POST", "/api/me/2fa/setup", "{}"); w.Code != http.StatusOK {
		t.Fatalf("setup: %d", w.Code)
	}
	if w := s.admin.do("POST", "/api/me/2fa/enable", `{"code":"000000"}`); w.Code != http.StatusForbidden {
		t.Errorf("wrong code: %d", w.Code)
	}
	// An unconfirmed setup locks nobody out.
	if _, _, code := (&tfa{s: s, username: "admin"}).password(); code != http.StatusOK {
		t.Errorf("password step: %d", code)
	}
	b := &client{t: t, h: s.h}
	if w := b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+goodPassword+`"}`); !strings.Contains(w.Body.String(), `"user"`) {
		t.Errorf("an unconfirmed setup asked for a code: %s", w.Body.String())
	}
}

func TestTwoFactorEventsAreAudited(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer") // turned on

	b, ch, _ := ann.password()                                                                 // needed 2FA
	b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"000000"}`)              // failed
	b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"`+ann.recovery[0]+`"}`) // recovery code
	s.nextStep()
	ann.browser.do("POST", "/api/me/2fa/recovery-codes", `{"code":"`+ann.code(0)+`"}`) // regenerated
	u, _ := s.holder.Get().UserByUsername(context.Background(), "ann")
	s.admin.do("DELETE", "/api/users/"+u.ID+"/2fa", "") // admin reset
	s.admin.do("PUT", "/api/settings/two-factor", `{"require":"admins"}`)
	(&tfa{s: s, username: "admin", browser: s.admin}).turnOn() // the policy covers the admin now

	all := auditEntries(t, s.admin, "")
	has := func(action, username, summary string) {
		t.Helper()
		for _, e := range all {
			if e.Action == action && e.Username == username && strings.Contains(e.Summary, summary) {
				return
			}
		}
		t.Errorf("no %q entry by %q mentioning %q in %+v", action, username, summary, all)
	}
	has("preferences:write enable", "ann", "two-factor sign-in turned on")
	has("auth 2fa required", "ann", "waiting for a second factor")
	has("auth 2fa failed", "ann", "wrong authenticator code")
	has("auth login", "ann", "password and a recovery code")
	has("auth 2fa recovery code", "ann", "a recovery code was used; 9 left")
	has("preferences:write recovery-codes", "ann", "recovery codes regenerated")
	has("users:admin delete 2fa", "admin", "reset by an admin")
	has("users:admin update", "admin", "require two-factor sign-in: off → admins")
	for _, e := range all {
		if e.Action == "auth 2fa failed" && e.Outcome != appstore.AuditFailed {
			t.Errorf("a failed second factor is recorded as %q", e.Outcome)
		}
	}
}
