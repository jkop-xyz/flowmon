package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// loginsAtOnce signs in n times at the same moment, the i-th as user(i) from
// remote(i), and counts the outcomes.
func loginsAtOnce(m *Manager, n int, user, remote func(int) string) map[string]int {
	var (
		mu    sync.Mutex
		got   = map[string]int{}
		wg    sync.WaitGroup
		start = make(chan struct{})
	)
	for i := range n {
		wg.Go(func() {
			<-start
			_, err := m.Login(context.Background(), httptest.NewRecorder(), req(remote(i), nil), user(i), "wrong password!")
			var rl RateLimitError
			outcome := "other: " + fmt.Sprint(err)
			switch {
			case errors.Is(err, ErrBadCredentials):
				outcome = "wrong"
			case errors.As(err, &rl):
				outcome = "limited"
			case errors.Is(err, ErrBusy):
				outcome = "busy"
			}
			mu.Lock()
			got[outcome]++
			mu.Unlock()
		})
	}
	close(start)
	wg.Wait()
	return got
}

func TestSimultaneousWrongPasswordsStayWithinTheLimits(t *testing.T) {
	m, _, _ := setup(t)
	// One account from one address: no more than the per-account-and-source limit get checked.
	got := loginsAtOnce(m, 8, func(int) string { return "admin" }, func(int) string { return "192.0.2.1:5000" })
	if got["wrong"] > m.AccountSourceLimiter.MaxFailures || got["wrong"]+got["limited"]+got["busy"] != 8 {
		t.Errorf("8 at once for one account from one address: %v, want at most %d checked", got, m.AccountSourceLimiter.MaxFailures)
	}
	// One account from many addresses: no more than the per-account limit.
	m, _, _ = setup(t)
	m.AccountLimiter.MaxFailures = 6
	got = loginsAtOnce(m, 10, func(int) string { return "admin" }, func(i int) string { return "192.0.2." + strconv.Itoa(i+1) + ":5000" })
	if got["wrong"] > 6 || got["wrong"]+got["limited"]+got["busy"] != 10 {
		t.Errorf("10 at once for one account: %v, want at most 6 checked", got)
	}
	// Many usernames from one address: no more than the per-address limit.
	got = loginsAtOnce(m, 12, func(i int) string { return "nobody" + strconv.Itoa(i) }, func(int) string { return "198.51.100.7:5000" })
	if got["wrong"] > m.IPLimiter.MaxFailures || got["wrong"]+got["limited"]+got["busy"] != 12 {
		t.Errorf("12 at once from one address: %v, want at most %d checked", got, m.IPLimiter.MaxFailures)
	}
}

func TestUsernameSpellingsShareOneLimit(t *testing.T) {
	m, _, _ := setup(t)
	for _, name := range []string{"admin", "Admin", "ADMIN", " admin", "admin "} {
		if _, err := login(m, name, "wrong password!"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("%q: %v", name, err)
		}
	}
	var rl RateLimitError
	if _, err := login(m, " AdMiN ", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("another spelling of a blocked username: %v, want refused", err)
	}
}

func TestFullLimiterMakesRoomForNewKeys(t *testing.T) {
	l := NewLimiter(5, time.Minute)
	l.MaxKeys = 100
	for range 5 {
		l.Fail("counted", t0)
	}
	for i := range l.MaxKeys - 1 {
		l.Fail("key"+strconv.Itoa(i), t0)
	}
	if ok, _ := l.Allowed("counted", t0.Add(time.Second)); ok {
		t.Error("a key at its limit is refused while the limiter is full")
	}
	if ok, _ := l.Allowed("new", t0.Add(time.Second)); !ok {
		t.Error("a new key while the limiter is full: refused, want allowed")
	}
	if ok, _ := l.Reserve("new", t0.Add(time.Second)); !ok {
		t.Error("reserving a new key while the limiter is full: refused, want allowed")
	}
	if n := len(l.failures); n > l.MaxKeys {
		t.Errorf("%d keys counted, want at most %d", n, l.MaxKeys)
	}
}

func TestSourceKey(t *testing.T) {
	for addr, want := range map[string]string{
		"192.0.2.7":          "192.0.2.7",
		"::ffff:192.0.2.7":   "192.0.2.7",
		"2001:db8:1::1":      "2001:db8:1::/64",
		"2001:db8:1::ffff:2": "2001:db8:1::/64",
		"2001:db8:2::1":      "2001:db8:2::/64",
	} {
		if got := SourceKey(netip.MustParseAddr(addr)); got != want {
			t.Errorf("SourceKey(%s) = %s, want %s", addr, got, want)
		}
	}
}

// loginFrom signs in from remote.
func loginFrom(m *Manager, remote, user, pass string) error {
	_, err := m.Login(context.Background(), httptest.NewRecorder(), req(remote, nil), user, pass)
	return err
}

func TestWrongPasswordsFromOneSourceLeaveOthersAlone(t *testing.T) {
	m, _, _ := setup(t)
	// Addresses in one IPv6 /64 are one source.
	for i := range m.AccountSourceLimiter.MaxFailures {
		if err := loginFrom(m, "[2001:db8:1::"+strconv.Itoa(i+1)+"]:5000", "admin", "wrong password!"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("wrong password %d: %v", i, err)
		}
	}
	var rl RateLimitError
	if err := loginFrom(m, "[2001:db8:1::99]:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("the source that used up its tries: %v, want refused", err)
	}
	if err := loginFrom(m, "[2001:db8:2::1]:5000", "admin", "correct horse battery"); err != nil {
		t.Errorf("another source: %v, want signed in", err)
	}
}

// shrinkLimiters makes every login limiter count at most n keys, so a flood fills them cheaply.
func shrinkLimiters(m *Manager, n int) {
	for _, l := range []*Limiter{m.IPLimiter, m.AccountSourceLimiter, m.AccountLimiter, m.TokenLimiter} {
		l.MaxKeys = n
	}
}

// junkLogins sends n wrong logins for made-up usernames, each from its own address.
// One can be refused when its username shares a count with a username tried before.
func junkLogins(t *testing.T, m *Manager, n int) {
	t.Helper()
	for i := range n {
		remote := "198.51.100." + strconv.Itoa(i+1) + ":5000"
		if err := loginFrom(m, remote, "junk"+strconv.Itoa(i), "wrong password!"); !errors.Is(err, ErrBadCredentials) && !errors.Is(err, ErrRateLimited) {
			t.Fatalf("junk login %d: %v", i, err)
		}
	}
}

func TestJunkUsernamesDontLockOutAFreshSource(t *testing.T) {
	m, _, _ := setup(t)
	shrinkLimiters(m, 10)
	junkLogins(t, m, 25)
	if err := loginFrom(m, "203.0.113.9:5000", "admin", "correct horse battery"); err != nil {
		t.Errorf("after a flood of made-up usernames: %v, want signed in", err)
	}
}

func TestJunkUsernamesDontClearAnAccountsCount(t *testing.T) {
	m, _, _ := setup(t)
	m.AccountLimiter.MaxFailures = 3
	// Shrink first: MaxKeys picks a username's bucket, so changing it later would move
	// admin's count to another bucket.
	shrinkLimiters(m, 10)
	for i := range 3 {
		if err := loginFrom(m, "192.0.2."+strconv.Itoa(i+1)+":5000", "admin", "wrong password!"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("wrong password %d: %v", i, err)
		}
	}
	junkLogins(t, m, 25)
	var rl RateLimitError
	if err := loginFrom(m, "203.0.113.9:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("after a flood of made-up usernames: %v, want the account still refused", err)
	}
}

func TestKnownAndUnknownUsernamesAreRefusedAlike(t *testing.T) {
	outcomes := func(username string) []string {
		m, _, _ := setup(t)
		m.AccountLimiter.MaxFailures = 7
		var got []string
		for _, remote := range []string{"192.0.2.1:5000", "198.51.100.1:5000"} {
			for range m.AccountSourceLimiter.MaxFailures + 1 {
				err := loginFrom(m, remote, username, "wrong password!")
				got = append(got, fmt.Sprint(err))
			}
		}
		return got
	}
	known, unknown := outcomes("admin"), outcomes("nobody")
	if fmt.Sprint(known) != fmt.Sprint(unknown) {
		t.Errorf("an existing username:\n%q\na made-up one:\n%q", known, unknown)
	}
}

func TestUsernameCountsDontRevealWhetherTheAccountExists(t *testing.T) {
	// The same username is tried in a world where its account exists and one where it
	// doesn't: a few wrong passwords, a flood of made-up usernames into full limiters,
	// then wrong passwords from fresh sources until refused.
	outcomes := func(exists bool) []string {
		m, s, _ := setup(t)
		if exists {
			hash, _ := HashPassword("carol's password")
			if _, err := s.CreateUser(context.Background(), "carol", hash, "viewer", t0); err != nil {
				t.Fatal(err)
			}
		}
		m.bucketKey = []byte("same buckets in both worlds")
		shrinkLimiters(m, 10)
		for i := range 3 {
			if err := loginFrom(m, "192.0.2."+strconv.Itoa(i+1)+":5000", "carol", "wrong password!"); !errors.Is(err, ErrBadCredentials) {
				t.Fatalf("wrong password %d: %v", i, err)
			}
		}
		junkLogins(t, m, 100)
		var got []string
		for i := range 60 {
			got = append(got, fmt.Sprint(loginFrom(m, "203.0.113."+strconv.Itoa(i+1)+":5000", "carol", "wrong password!")))
		}
		return got
	}
	known, unknown := outcomes(true), outcomes(false)
	if fmt.Sprint(known) != fmt.Sprint(unknown) {
		t.Errorf("after a flood, an existing username:\n%q\nthe same one without an account:\n%q", known, unknown)
	}
	if !slices.Contains(known, ErrRateLimited.Error()) {
		t.Errorf("60 wrong passwords from fresh sources were never refused: %q", known)
	}
}

func TestCheckPasswordSharesTheLoginLimits(t *testing.T) {
	m, s, _ := setup(t)
	admin, err := s.UserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	r := req("192.0.2.1:5000", nil)
	for i := range m.AccountSourceLimiter.MaxFailures {
		if err := m.CheckPassword(r, admin, "wrong password!"); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("wrong password %d: %v", i, err)
		}
	}
	var rl RateLimitError
	if err := loginFrom(m, "192.0.2.1:5000", "admin", "correct horse battery"); !errors.As(err, &rl) {
		t.Errorf("login after wrong passwords from the same source: %v, want refused", err)
	}
	if err := m.CheckPassword(req("198.51.100.1:5000", nil), admin, "correct horse battery"); err != nil {
		t.Errorf("another source: %v", err)
	}
}

func TestJunkTokensDontLockOutAFreshSource(t *testing.T) {
	m, s, _ := setup(t)
	ctx := context.Background()
	admin, err := s.UserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := m.IssueToken(ctx, admin.ID, RoleAdmin, "script", RoleAdmin.Permissions(), 0)
	if err != nil {
		t.Fatal(err)
	}
	shrinkLimiters(m, 10)
	for i := range 25 {
		remote := "198.51.100." + strconv.Itoa(i+1) + ":5000"
		if _, _, err := m.AuthenticateToken(ctx, req(remote, nil), TokenPrefix+"junk"); !errors.Is(err, ErrBadToken) {
			t.Fatalf("junk token %d: %v", i, err)
		}
	}
	if _, _, err := m.AuthenticateToken(ctx, req("203.0.113.9:5000", nil), token); err != nil {
		t.Errorf("after a flood of junk tokens: %v, want accepted", err)
	}
}
