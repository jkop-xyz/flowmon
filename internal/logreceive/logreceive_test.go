package logreceive_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

type reporter struct {
	mu      sync.Mutex
	details []string
	failed  error
}

func (r *reporter) Succeeded(d string) { r.mu.Lock(); r.details = append(r.details, d); r.mu.Unlock() }
func (r *reporter) Failed(err error)   { r.mu.Lock(); r.failed = err; r.mu.Unlock() }
func (r *reporter) Warn([]string)      {}

func runSource(t *testing.T, rs *logreceive.Receivers, id, key string, rep *reporter) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	go rs.Run(ctx, datasource.Source{ID: id, Settings: datasource.Settings{"key": key}}, rep)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := rs.Authenticate(key); ok {
			return cancel
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the Source never started")
	return nil
}

func TestAuthenticateFindsTheSourceByItsKey(t *testing.T) {
	rs := logreceive.New(nil)
	cancelA := runSource(t, rs, "a", "flm_aaaa", &reporter{})
	defer cancelA()
	cancelB := runSource(t, rs, "b", "flm_bbbb", &reporter{})
	defer cancelB()
	if r, ok := rs.Authenticate("flm_bbbb"); !ok || r.ID != "b" {
		t.Errorf("%v %v", r, ok)
	}
	for _, k := range []string{"", "flm_bbb", "flm_bbbbb", "flm_aaaA"} {
		if _, ok := rs.Authenticate(k); ok {
			t.Errorf("%q was accepted", k)
		}
	}
}

func TestAStoppedSourceHasNoKeyAndIsReported(t *testing.T) {
	rs := logreceive.New(nil)
	stopped := make(chan string, 1)
	rs.OnStop = func(id string) { stopped <- id }
	cancel := runSource(t, rs, "a", "flm_aaaa", &reporter{})
	cancel()
	select {
	case id := <-stopped:
		if id != "a" {
			t.Errorf("stopped %q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnStop never ran")
	}
	if _, ok := rs.Authenticate("flm_aaaa"); ok {
		t.Error("the key still works")
	}
}

func TestASourceWithoutAKeyFails(t *testing.T) {
	rs := logreceive.New(nil)
	rep := &reporter{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rs.Run(ctx, datasource.Source{ID: "a"}, rep); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rep.mu.Lock()
		failed := rep.failed
		rep.mu.Unlock()
		if failed != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if rep.failed == nil {
		t.Error("no failure reported")
	}
}

func TestReceivedReportsTheLinesOfTheLastMinute(t *testing.T) {
	rs := logreceive.New(nil)
	rep := &reporter{}
	cancel := runSource(t, rs, "a", "flm_aaaa", rep)
	defer cancel()
	r, _ := rs.Authenticate("flm_aaaa")
	t0 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	r.Received(3, t0)
	r.Received(4, t0.Add(30*time.Second))
	r.Received(1, t0.Add(70*time.Second)) // the first 3 are over a minute old now
	want := []string{"3 lines in the last minute", "7 lines in the last minute", "5 lines in the last minute"}
	if strings.Join(rep.details, "|") != strings.Join(want, "|") {
		t.Errorf("details = %v", rep.details)
	}
}

func TestRefusals(t *testing.T) {
	full := logreceive.RefusalFor(&logstore.FullError{RetryAfter: 1500 * time.Millisecond})
	if full.Status != http.StatusServiceUnavailable || full.RetryAfter != 2 || full.Internal {
		t.Errorf("full: %+v", full)
	}
	if r := logreceive.RefusalFor(logstore.ErrTooLarge); r.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: %+v", r)
	}
	if r := logreceive.RefusalFor(logstore.ErrClosed); r.Status != http.StatusServiceUnavailable || r.RetryAfter != 5 {
		t.Errorf("closed: %+v", r)
	}
	if r := logreceive.RefusalFor(errors.New("disk")); r.Status != http.StatusInternalServerError || !r.Internal {
		t.Errorf("other: %+v", r)
	}
	h := http.Header{}
	full.SetRetryAfter(h)
	if h.Get("Retry-After") != "2" {
		t.Errorf("header %v", h)
	}
}

type collect struct{ lines []logstore.LogLine }

func (c *collect) Append(_ string, lines []logstore.LogLine) error {
	c.lines = append(c.lines, lines...)
	return nil
}

// A key as Flowmon makes them: "flm_" and 43 URL-safe base64 characters.
const realKey = "flm_Zz9-_kAbCdEfGhIjKlMnOpQrStUvWxYz0123456"

func TestKeysAreRedactedInEveryText(t *testing.T) {
	c := &collect{}
	sink := logreceive.RedactingSink(c)
	shared := map[string]string{"cmd": "x --url=http://h/journal/" + realKey + "/upload", "plain": "nothing here", realKey: "a name"}
	err := sink.Append("s", []logstore.LogLine{
		{Message: "Bearer " + realKey + " used", Host: realKey, App: "a " + realKey, Fields: shared},
		{Message: "no key", Fields: map[string]string{"k": "v"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	l := c.lines[0]
	if strings.Contains(l.Message+l.Host+l.App+l.Fields["cmd"], "Zz9") || l.App != "a "+logreceive.Redacted {
		t.Errorf("line = %+v", l)
	}
	for name := range l.Fields {
		if strings.Contains(name, "Zz9") {
			t.Errorf("a field name still holds the key: %q", name)
		}
	}
	if l.Fields[logreceive.Redacted] != "a name" || l.Fields["plain"] != "nothing here" || c.lines[1].Message != "no key" || c.lines[1].Fields["k"] != "v" {
		t.Errorf("lines = %+v", c.lines)
	}
}

func TestRedactionLeavesOrdinaryNamesAlone(t *testing.T) {
	for _, s := range []string{"flm_web_1", "libflm_core.so", "self.flm_head", "xflm_" + realKey[4:], "flm_short", "the flm_ prefix"} {
		if got := logreceive.RedactString(s); got != s {
			t.Errorf("%q became %q", s, got)
		}
	}
	for in, want := range map[string]string{
		realKey:                           logreceive.Redacted,
		"a=" + realKey + ",b":             "a=" + logreceive.Redacted + ",b",
		"(" + realKey[:30] + ")":          "(" + logreceive.Redacted + ")", // a key cut short
		realKey + " " + realKey:           logreceive.Redacted + " " + logreceive.Redacted,
		"/journal/" + realKey + "/upload": "/journal/" + logreceive.Redacted + "/upload",
	} {
		if got := logreceive.RedactString(in); got != want {
			t.Errorf("%q became %q", in, got)
		}
		if got := string(logreceive.RedactBytes([]byte(in))); got != want {
			t.Errorf("bytes %q became %q", in, got)
		}
	}
}
