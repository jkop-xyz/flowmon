package httpserver

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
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

// untilEvent reads a stream up to the first event of that name and returns its id.
func untilEvent(t *testing.T, sc *bufio.Scanner, name string) string {
	t.Helper()
	id := ""
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
			id = v
		} else if sc.Text() == "event: "+name {
			return id
		} else if sc.Text() == "" {
			id = ""
		}
	}
	t.Fatalf("the stream ended without a %s event: %v", name, sc.Err())
	return ""
}

// A stream says where it is before any line matched, and again while none does, so that one
// that ends then is resumed without a gap.
func TestLogTailGivesItsPositionWithoutALine(t *testing.T) {
	// Finding the older lines runs out of time. The stream then ends before the client has to.
	s := newLogServer(t, LogSearchLimits{Timeout: 2 * time.Second, TailPoll: 20 * time.Millisecond, TailKeepAlive: 50 * time.Millisecond},
		func(o *Options) { o.LogStore.Engine = slowScan{o.LogStore.Engine, func() {}} })
	s.seed()
	secret, _ := issue(t, s.admin, "tail", "30d", "read", "logs:read")
	srv := httptest.NewServer(s.h)
	defer srv.Close()
	resp := getAs(t, srv.URL+"/api/logs/tail?q=smtp", secret)
	defer time.AfterFunc(time.Minute, func() { resp.Body.Close() }).Stop()
	sc := bufio.NewScanner(resp.Body)
	first := untilEvent(t, sc, "position")
	if first == "" {
		t.Fatal("the position has no id")
	}
	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Host: "mail", Message: "imap"})
	moved := first
	for moved == first {
		moved = untilEvent(t, sc, "position")
	}
	resp.Body.Close()

	s.append(logstore.LogLine{Time: s.now, Source: "ds-otlp", Host: "mail", Message: "smtp in the gap"})
	for _, id := range []string{first, moved} {
		events, _ := openTail(t, s, "/api/logs/tail?q=smtp", "Authorization", "Bearer "+secret, "Last-Event-ID", id)
		if got := nextEvent(t, events); !slices.Equal(got, []string{"smtp in the gap"}) {
			t.Errorf("resumed with %v", got)
		}
	}
}
