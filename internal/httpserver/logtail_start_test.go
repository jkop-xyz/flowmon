package httpserver

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// slowScan is a Log Store so large that reading all of it for the lines that match takes
// longer than a query may. A read bounded in time, or to what came after a cursor, is quick.
type slowScan struct {
	logstore.Engine
	// during runs while the long read does.
	during func()
}

func (e slowScan) Tail(ctx context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error) {
	if after == "" && f.From.IsZero() {
		e.during()
		<-ctx.Done()
		return logstore.TailPage{}, ctx.Err()
	}
	return e.Engine.Tail(ctx, f, after)
}

func nextEvent(t *testing.T, events <-chan []logLineJSON) []string {
	t.Helper()
	select {
	case ls := <-events:
		return messages(ls)
	case <-time.After(20 * time.Second):
		t.Fatal("no event")
		return nil
	}
}

// A search for old matches that runs out of time leaves them out: the tail still starts,
// and sends each new line, also one that arrived while the search ran.
func TestLogTailStartsWithoutABacklogThatTakesTooLong(t *testing.T) {
	var s *logServer
	early := func() {
		s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Host: "mail", Message: "smtp early"})
	}
	s = newLogServer(t, LogSearchLimits{Timeout: 2 * time.Second, TailPoll: 20 * time.Millisecond},
		func(o *Options) { o.LogStore.Engine = slowScan{o.LogStore.Engine, early} })
	s.seed()
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")
	events, _ := openTail(t, s, "/api/logs/tail?q=smtp", "Authorization", "Bearer "+secret)
	if got := nextEvent(t, events); !slices.Equal(got, []string{"smtp early"}) {
		t.Errorf("first event %v", got)
	}
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Host: "mail", Message: "imap"})
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Host: "mail", Message: "smtp fresh"})
	if got := nextEvent(t, events); !slices.Equal(got, []string{"smtp fresh"}) {
		t.Errorf("next event %v", got)
	}
}

// What a page reopens the stream with. The header is the browser's own, and newer than the
// address it was opened with.
func TestLogTailResumesFromTheNewestPlaceItWasGiven(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{TailPoll: 20 * time.Millisecond})
	s.seed()
	place := func() string {
		tp, err := s.eng.Tail(context.Background(), logstore.Filter{Limit: 1}, "")
		if err != nil {
			t.Fatal(err)
		}
		return string(tp.Next)
	}
	older := place()
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Message: "one"})
	newer := place()
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Message: "two"})
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")
	events, _ := openTail(t, s, "/api/logs/tail?after="+older, "Authorization", "Bearer "+secret)
	if got := nextEvent(t, events); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("from the address: %v", got)
	}
	events, _ = openTail(t, s, "/api/logs/tail?after="+older, "Authorization", "Bearer "+secret, "Last-Event-ID", newer)
	if got := nextEvent(t, events); !slices.Equal(got, []string{"two"}) {
		t.Errorf("from the header: %v", got)
	}
}

func TestLogTailRefusesABadFilter(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.seed()
	for _, q := range []string{"regex=(", "backlog=0&regex=(", "after=x"} {
		if w := s.operator.do("GET", "/api/logs/tail?"+q, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "error") {
			t.Errorf("%s: %d %s", q, w.Code, w.Body.String())
		}
	}
}
