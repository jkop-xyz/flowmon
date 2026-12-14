package httpserver

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/auth"
)

func hasDeviceCookie(c *client) bool {
	return slices.ContainsFunc(c.cookies, func(ck *http.Cookie) bool { return ck.Name == auth.DeviceCookieName })
}

// lockOut sends enough wrong passwords for username, five from each of several IPv6
// /64s, that a sign-in without its device cookie is refused.
func (s *usersServer) lockOut(username string) {
	s.t.Helper()
	m := s.opts.Auth
	perSource := m.AccountSourceLimiter.MaxFailures
	for i := range m.AccountLimiter.MaxFailures {
		c := &client{t: s.t, h: s.h, from: fmt.Sprintf("[2001:db8:0:%x::1]:5000", i/perSource)}
		if w := c.do("POST", "/api/auth/login", `{"username":"`+username+`","password":"wrong password!"}`); w.Code != http.StatusUnauthorized {
			s.t.Fatalf("wrong password %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	fresh := &client{t: s.t, h: s.h, from: "198.51.100.9:5000"}
	if w := fresh.do("POST", "/api/auth/login", `{"username":"`+username+`","password":"`+goodPassword+`"}`); w.Code != http.StatusTooManyRequests {
		s.t.Fatalf("a fresh browser after the wrong passwords: %d, want 429", w.Code)
	}
}

func TestDeviceCookieWaitsForTheSecondFactor(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	b, challenge, code := ann.password()
	if code != http.StatusOK || challenge == "" {
		t.Fatalf("password step: %d", code)
	}
	if hasDeviceCookie(b) {
		t.Error("the password step alone set a device cookie")
	}
	if w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+challenge+`","code":"`+ann.code(0)+`"}`); w.Code != http.StatusOK {
		t.Fatalf("with the code: %d %s", w.Code, w.Body.String())
	}
	if !hasDeviceCookie(b) {
		t.Fatal("signing in with the code set no device cookie")
	}
	s.lockOut("ann")
	b.from = "203.0.113.9:5000"
	if w := b.do("POST", "/api/auth/login", `{"username":"ann","password":"`+goodPassword+`"}`); w.Code != http.StatusOK {
		t.Errorf("the browser that signed in with the code: %d %s, want the password step passed", w.Code, w.Body.String())
	}
}

func TestOwnPasswordChangeKeepsTheBrowsersDeviceCookie(t *testing.T) {
	s := newUsersServer(t)
	s.addUser("bob", "viewer", "one-time password")
	b, code := s.login("bob", "one-time password")
	if code != http.StatusOK || !hasDeviceCookie(b) {
		t.Fatalf("first sign-in: %d, device cookie %v", code, hasDeviceCookie(b))
	}
	if w := b.do("POST", "/api/me/password", `{"currentPassword":"one-time password","newPassword":"`+goodPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("password change: %d %s", w.Code, w.Body.String())
	}
	s.lockOut("bob")
	b.from = "203.0.113.9:5000"
	if w := b.do("POST", "/api/auth/login", `{"username":"bob","password":"`+goodPassword+`"}`); w.Code != http.StatusOK {
		t.Errorf("the browser that changed its password: %d %s, want signed in", w.Code, w.Body.String())
	}
}
