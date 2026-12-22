package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/secret"
)

// withDeviceCookies gives m a secret key, which device cookies need.
func withDeviceCookies(t *testing.T, m *Manager) {
	t.Helper()
	box, err := secret.LoadOrCreate(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	m.opts.Box = box
}

// deviceCookie signs user in with password from remote and returns the device cookie set.
func deviceCookie(t *testing.T, m *Manager, user, password string) *http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	if _, err := m.Login(context.Background(), w, req("192.0.2.200:5000", nil), user, password); err != nil {
		t.Fatalf("signing in as %s: %v", user, err)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == DeviceCookieName {
			return c
		}
	}
	t.Fatalf("signing in as %s set no device cookie", user)
	return nil
}

// loginWith signs in from remote, carrying cookie if it isn't nil.
func loginWith(m *Manager, cookie *http.Cookie, remote, user, pass string) error {
	r := req(remote, nil)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	_, err := m.Login(context.Background(), httptest.NewRecorder(), r, user, pass)
	return err
}

// lockAccount sends 50 wrong passwords for user, five from each of ten IPv6 /64s in one /60.
func lockAccount(t *testing.T, m *Manager, user string) {
	t.Helper()
	perSource := m.AccountSourceLimiter.MaxFailures
	for i := range m.AccountLimiter.MaxFailures {
		remote := fmt.Sprintf("[2001:db8:0:%x::1]:5000", i/perSource)
		if err := loginFrom(m, remote, user, "wrong password!"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("wrong password %d from %s: %v", i, remote, err)
		}
	}
}

func TestDeviceCookieSignsItsAccountInWhileOthersLockIt(t *testing.T) {
	m, _, _ := setup(t)
	withDeviceCookies(t, m)
	cookie := deviceCookie(t, m, "admin", "correct horse battery")
	lockAccount(t, m, "admin")
	var rl RateLimitError
	if err := loginWith(m, nil, "198.51.100.9:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("a fresh source without the device cookie: %v, want refused", err)
	}
	if err := loginWith(m, cookie, "203.0.113.9:5000", "admin", "correct horse battery"); err != nil {
		t.Errorf("a fresh source with the device cookie: %v, want signed in", err)
	}
}

func TestDeviceCookieIsSetHttpOnlyStrictForAYear(t *testing.T) {
	m, _, _ := setup(t)
	withDeviceCookies(t, m)
	c := deviceCookie(t, m, "admin", "correct horse battery")
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure || !c.Expires.Equal(t0.Add(DeviceTTL).Truncate(time.Second)) {
		t.Errorf("device cookie %+v", c)
	}
	m.opts.SecureCookies = SecureAlways
	if c := deviceCookie(t, m, "admin", "correct horse battery"); !c.Secure {
		t.Errorf("device cookie over HTTPS %+v, want Secure", c)
	}
}

func TestDeviceCookieNeverSkipsThePasswordOrLetsAnotherAccountIn(t *testing.T) {
	m, s, _ := setup(t)
	withDeviceCookies(t, m)
	hash, _ := HashPassword("carol's password")
	if _, err := s.CreateUser(context.Background(), "carol", hash, "viewer", t0); err != nil {
		t.Fatal(err)
	}
	carols := deviceCookie(t, m, "carol", "carol's password")
	admins := deviceCookie(t, m, "admin", "correct horse battery")
	if err := loginWith(m, admins, "203.0.113.9:5000", "admin", "wrong password!"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("the device cookie with a wrong password: %v, want refused as wrong", err)
	}
	lockAccount(t, m, "admin")
	var rl RateLimitError
	if err := loginWith(m, carols, "203.0.113.9:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("another account's device cookie: %v, want refused", err)
	}
	forged := *admins
	// A character in the middle: the last one may carry unused bits, so changing it can
	// leave the decoded bytes the same.
	i := len(forged.Value) / 2
	flip := byte('A')
	if forged.Value[i] == 'A' {
		flip = 'B'
	}
	forged.Value = forged.Value[:i] + string(flip) + forged.Value[i+1:]
	if err := loginWith(m, &forged, "203.0.113.9:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("a changed device cookie: %v, want refused", err)
	}
}

func TestDeviceCookieStopsHelpingAfterItsOwnWrongPasswords(t *testing.T) {
	m, _, now := setup(t)
	withDeviceCookies(t, m)
	cookie := deviceCookie(t, m, "admin", "correct horse battery")
	lockAccount(t, m, "admin")
	for i := range m.DeviceLimiter.MaxFailures {
		remote := "203.0.113." + strconv.Itoa(i+1) + ":5000"
		if err := loginWith(m, cookie, remote, "admin", "wrong password!"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("wrong password %d with the device cookie: %v", i, err)
		}
	}
	var rl RateLimitError
	if err := loginWith(m, cookie, "203.0.113.99:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("the device cookie after its own wrong passwords: %v, want refused", err)
	}
	// Once the window passes, the cookie helps again even while the account is locked anew.
	*now = now.Add(m.DeviceLimiter.Window)
	lockAccount(t, m, "admin")
	if err := loginWith(m, cookie, "203.0.113.99:5000", "admin", "correct horse battery"); err != nil {
		t.Errorf("the device cookie after the window: %v, want signed in", err)
	}
	// Past its expiry it doesn't.
	*now = t0.Add(DeviceTTL)
	lockAccount(t, m, "admin")
	if err := loginWith(m, cookie, "203.0.113.99:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("an expired device cookie: %v, want refused", err)
	}
}

func TestDeviceCookieKeepsCheckPasswordWorkingWhileOthersLockTheAccount(t *testing.T) {
	m, s, _ := setup(t)
	withDeviceCookies(t, m)
	admin, err := s.UserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	cookie := deviceCookie(t, m, "admin", "correct horse battery")
	lockAccount(t, m, "admin")
	r := req("203.0.113.9:5000", nil)
	var rl RateLimitError
	if err := m.CheckPassword(r, admin, "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("without the device cookie: %v, want refused", err)
	}
	r.AddCookie(cookie)
	if err := m.CheckPassword(r, admin, "correct horse battery"); err != nil {
		t.Errorf("with the device cookie: %v, want accepted", err)
	}
}

func TestDeviceCookieEndsWhenThePasswordChanges(t *testing.T) {
	m, s, _ := setup(t)
	withDeviceCookies(t, m)
	ctx := context.Background()
	admin, err := s.UserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	cookie := deviceCookie(t, m, "admin", "correct horse battery")
	hash, _ := HashPassword("a new password set by an admin")
	if err := s.SetPassword(ctx, admin.ID, hash); err != nil {
		t.Fatal(err)
	}
	lockAccount(t, m, "admin")
	var rl RateLimitError
	if err := loginWith(m, cookie, "203.0.113.9:5000", "admin", "a new password set by an admin"); !errors.As(err, &rl) {
		t.Errorf("a device cookie from before the password change: %v, want refused", err)
	}
	admin.PasswordHash = hash
	r := req("203.0.113.10:5000", nil)
	r.AddCookie(cookie)
	if err := m.CheckPassword(r, admin, "a new password set by an admin"); !errors.As(err, &rl) {
		t.Errorf("checking the password with a device cookie from before the change: %v, want refused", err)
	}
}
