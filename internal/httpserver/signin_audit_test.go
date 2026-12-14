package httpserver

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// countAudit counts the entries with the action whose summary contains text.
func countAudit(entries []auditEntryJSON, action, text string) int {
	n := 0
	for _, e := range entries {
		if e.Action == action && strings.Contains(e.Summary, text) {
			n++
		}
	}
	return n
}

func TestRefusedSignInsAreRecordedOncePerBlock(t *testing.T) {
	s := newUsersServer(t)
	for i := range 25 {
		want := http.StatusUnauthorized
		if i >= 5 {
			want = http.StatusTooManyRequests
		}
		if _, code := s.login("admin", "wrong password"); code != want {
			t.Fatalf("attempt %d: %d, want %d", i, code, want)
		}
	}
	s.now = s.now.Add(16 * time.Minute)
	admin, code := s.login("admin", goodPassword)
	if code != http.StatusOK {
		t.Fatalf("after the window: %d", code)
	}
	all := auditEntries(t, admin, "&user=admin")
	if n := countAudit(all, "auth login", "wrong username or password"); n != 5 {
		t.Errorf("%d entries for wrong passwords, want 5", n)
	}
	if n := countAudit(all, "auth login", "further attempts refused"); n != 1 {
		t.Errorf("%d entries say the sign-in was blocked, want 1: %+v", n, all)
	}
}

func TestRefusedCodesAreRecordedOncePerBlock(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	for range 3 {
		b, ch, _ := ann.password()
		for range 5 {
			b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"000000"}`)
		}
	}
	all := auditEntries(t, s.admin, "&user=ann")
	if n := countAudit(all, "auth 2fa failed", "wrong authenticator code"); n != 5 {
		t.Errorf("%d entries for wrong codes, want 5", n)
	}
	if n := countAudit(all, "auth 2fa failed", "further attempts refused"); n != 1 {
		t.Errorf("%d entries say the second factor was blocked, want 1: %+v", n, all)
	}
}
