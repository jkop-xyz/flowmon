package datasource_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/ownlog/ownlogtest"
)

// pushKind is a log Data Source kind whose Run hands its Reporter to the test.
type pushKind struct{ reps chan datasource.Reporter }

func (k *pushKind) Info() datasource.KindInfo {
	return datasource.KindInfo{Name: "pushy", Title: "Pushy", Category: datasource.CategoryLogs, Push: true}
}
func (k *pushKind) Validate(datasource.Settings) error { return nil }
func (k *pushKind) Test(context.Context, datasource.Settings) (string, error) {
	return "", nil
}
func (k *pushKind) Run(ctx context.Context, _ datasource.Source, r datasource.Reporter) {
	k.reps <- r
	<-ctx.Done()
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// pushSource starts one Source of pushKind with the quiet setting ("" is the default).
func pushSource(t *testing.T, quiet string) (*datasource.Manager, string, datasource.Reporter, *clock) {
	t.Helper()
	e := newEnv(t)
	k := &pushKind{reps: make(chan datasource.Reporter, 1)}
	c := &clock{t: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	m, err := datasource.New(datasource.Options{Store: e.store, Box: e.box, Kinds: []datasource.Kind{k}, Now: c.now, Logger: ownlogtest.Logger(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m.Start(ctx)
	settings := datasource.Settings{}
	if quiet != "" {
		settings[datasource.QuietAfterKey] = quiet
	}
	st, err := m.Create(ctx, datasource.Source{Kind: "pushy", Name: "Router", Enabled: true, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	return m, st.ID, <-k.reps, c
}

func TestQuietSourceTurnsUnhealthyAfterTheDefault(t *testing.T) {
	m, id, rep, c := pushSource(t, "")
	rep.Received(5)
	if h := state(t, m, id); h.State != datasource.StateOK || h.Detail != "5 lines in the last minute" {
		t.Fatalf("after lines: %+v", h)
	}
	c.add(29 * time.Minute)
	m.CheckPush()
	if h := state(t, m, id); h.State != datasource.StateOK || h.Detail != "0 lines in the last minute" {
		t.Fatalf("after 29 minutes: %+v; want OK with the count aged to 0", h)
	}
	c.add(time.Minute)
	m.CheckPush()
	h := state(t, m, id)
	if h.State != datasource.StateFailing || h.Error != "No lines for 30 minutes" || !h.Since.Equal(c.now()) {
		t.Fatalf("after 30 minutes: %+v", h)
	}
	c.add(12 * time.Minute)
	m.CheckPush()
	h2 := state(t, m, id)
	if h2.Error != "No lines for 42 minutes" || !h2.Since.Equal(h.Since) {
		t.Errorf("later: %+v; want the text to follow the time and Since to stay", h2)
	}
	rep.Received(1)
	if h := state(t, m, id); h.State != datasource.StateOK || h.Error != "" || h.Detail != "1 line in the last minute" {
		t.Errorf("after a line: %+v", h)
	}
}

func TestQuietSourceThatNeverSentGoesUnhealthyFromItsStart(t *testing.T) {
	m, id, _, c := pushSource(t, "5m")
	c.add(4 * time.Minute)
	m.CheckPush()
	if h := state(t, m, id); h.State != datasource.StateStarting {
		t.Fatalf("at 4 minutes: %+v", h)
	}
	c.add(time.Minute)
	m.CheckPush()
	if h := state(t, m, id); h.State != datasource.StateFailing || h.Error != "No lines for 5 minutes" {
		t.Fatalf("at 5 minutes: %+v", h)
	}
}

func TestNeverStaysHealthy(t *testing.T) {
	m, id, rep, c := pushSource(t, "never")
	rep.Received(1)
	c.add(1000 * time.Hour)
	m.CheckPush()
	if h := state(t, m, id); h.State != datasource.StateOK {
		t.Errorf("%+v", h)
	}
}

func TestQuietAfterIsChecked(t *testing.T) {
	e := newEnv(t)
	m, err := datasource.New(datasource.Options{Store: e.store, Box: e.box, Kinds: []datasource.Kind{&pushKind{}}, Logger: ownlogtest.Logger(t)})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"soon", "30s", "-5m", "0"} {
		_, err := m.Create(context.Background(), datasource.Source{Kind: "pushy", Name: "X", Settings: datasource.Settings{datasource.QuietAfterKey: bad}})
		var inv *datasource.InvalidError
		if !errors.As(err, &inv) || inv.Field != datasource.QuietAfterKey {
			t.Errorf("%q: err = %v, want an InvalidError on quiet_after", bad, err)
		}
	}
	for in, want := range map[string]string{"": "30m", "Never": "never", "2h": "2h", "1d": "1d"} {
		st, err := m.Create(context.Background(), datasource.Source{Kind: "pushy", Name: "X", Settings: datasource.Settings{datasource.QuietAfterKey: in}})
		if err != nil || st.Settings[datasource.QuietAfterKey] != want {
			t.Errorf("%q: %v, %v; want %q", in, st.Settings, err, want)
		}
	}
}

func TestAnotherFailureIsNotHiddenByLinesOrQuiet(t *testing.T) {
	m, id, rep, c := pushSource(t, "5m")
	rep.Failed(errors.New("UDP :514: address in use"))
	rep.Received(3) // a line that got through on a listener that is up
	h := state(t, m, id)
	if h.State != datasource.StateFailing || h.Error != "UDP :514: address in use" {
		t.Fatalf("after a line: %+v; want the listener's failure to stay", h)
	}
	c.add(time.Hour)
	m.CheckPush()
	if h := state(t, m, id); h.Error != "UDP :514: address in use" {
		t.Errorf("after the quiet time: %+v; want the listener's failure to stay", h)
	}
	rep.Succeeded("listening")
	if h := state(t, m, id); h.State != datasource.StateOK {
		t.Errorf("after the listener is back: %+v", h)
	}
	m.CheckPush() // quiet for an hour with the last line: unhealthy again, for being quiet
	if h := state(t, m, id); h.State != datasource.StateFailing || h.Error != "No lines for 60 minutes" {
		t.Errorf("then: %+v", h)
	}
}
