package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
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
	// One username from many addresses: no more than the per-user limit get checked.
	got := loginsAtOnce(m, 8, func(int) string { return "admin" }, func(i int) string { return "192.0.2." + strconv.Itoa(i+1) + ":5000" })
	if got["wrong"] > m.UserLimiter.MaxFailures || got["wrong"]+got["limited"]+got["busy"] != 8 {
		t.Errorf("8 at once for one username: %v, want at most %d checked", got, m.UserLimiter.MaxFailures)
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

func TestFullLimiterRefusesNewKeys(t *testing.T) {
	l := NewLimiter(5, time.Minute)
	for i := range maxKeys {
		l.Fail("key"+strconv.Itoa(i), t0)
	}
	if ok, wait := l.Allowed("new", t0.Add(time.Second)); ok || wait <= 0 {
		t.Errorf("a new key while the limiter is full: %v %v, want refused", ok, wait)
	}
	if ok, _ := l.Allowed("key7", t0.Add(time.Second)); !ok {
		t.Error("a key already counted keeps its own budget")
	}
	if ok, _ := l.Allowed("new", t0.Add(61*time.Second)); !ok {
		t.Error("once the counted failures age out, new keys are allowed again")
	}
}
