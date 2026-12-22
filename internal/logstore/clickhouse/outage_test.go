package clickhouse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// proxy stands between Flowmon and the test server, so a test can take the server away
// without stopping it for the other tests.
type proxy struct {
	t        *testing.T
	addr, to string

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]bool
	// The next losing connections that send marker don't hear the server's answer to it.
	marker []byte
	losing int
}

func newProxy(t *testing.T, v storeengine.Values) (*proxy, storeengine.Values) {
	t.Helper()
	p := &proxy{t: t, addr: "127.0.0.1:0", to: net.JoinHostPort(v[chconn.Host], v[chconn.Port]), conns: map[net.Conn]bool{}}
	p.up()
	t.Cleanup(p.down)
	via := maps.Clone(v)
	via[chconn.Host], via[chconn.Port], _ = net.SplitHostPort(p.addr)
	return p, via
}

// up accepts connections, on the same port every time.
func (p *proxy) up() {
	p.t.Helper()
	ln, err := net.Listen("tcp", p.addr)
	if err != nil {
		p.t.Fatal(err)
	}
	p.mu.Lock()
	p.ln, p.addr = ln, ln.Addr().String()
	p.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
}

// down refuses connections and breaks the open ones.
func (p *proxy) down() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ln.Close()
	for c := range p.conns {
		c.Close()
	}
	clear(p.conns)
}

// lose lets the server store the next insert that has marker in it, and loses its answer,
// as many times as given.
func (p *proxy) lose(marker string, times int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.marker, p.losing = []byte(marker), times
}

func (p *proxy) left() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.losing
}

func (p *proxy) serve(c net.Conn) {
	defer c.Close()
	s, err := net.Dial("tcp", p.to)
	if err != nil {
		return
	}
	defer s.Close()
	p.mu.Lock()
	p.conns[c], p.conns[s] = true, true
	p.mu.Unlock()
	swallow := make(chan struct{})
	go func() {
		buf := make([]byte, 1<<20)
		for {
			n, err := c.Read(buf)
			if n > 0 {
				p.mu.Lock()
				if p.losing > 0 && bytes.Contains(buf[:n], p.marker) {
					p.losing--
					close(swallow)
				}
				p.mu.Unlock()
				if _, err := s.Write(buf[:n]); err != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		s.Close()
	}()
	buf := make([]byte, 64<<10)
	for {
		n, err := s.Read(buf)
		if err != nil {
			return
		}
		select {
		case <-swallow:
			return // the server has answered the insert, and the client never hears it
		default:
		}
		if _, err := c.Write(buf[:n]); err != nil {
			return
		}
	}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// messages are the messages of every line stored, sorted.
func messages(t *testing.T, e logstore.Engine) []string {
	t.Helper()
	days, err := e.Days(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range days {
		for l, err := range e.ExportDay(context.Background(), d) {
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, l.Message)
		}
	}
	slices.Sort(got)
	return got
}

// While the server can't be reached, lines the Queue took wait in it and are stored once,
// when it is back.
func TestQueueKeepsLinesThroughAnOutage(t *testing.T) {
	p, v := newProxy(t, clickhousetest.NewDatabase(t))
	e := open(t, v)
	q := logstore.NewQueue(logstore.NewRouter(e, quiet()), logstore.QueueOptions{Logger: quiet()})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var want []string
	send := func(n int) {
		t.Helper()
		for range n {
			m := fmt.Sprintf("line %03d", len(want))
			if err := q.Append("ds", []logstore.LogLine{{Message: m}}); err != nil {
				t.Fatalf("%s: %v", m, err)
			}
			want = append(want, m)
			time.Sleep(5 * time.Millisecond)
		}
	}
	send(10)
	if err := q.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	p.down()
	send(50)
	if got := q.Stats().Queued; got != 50 {
		t.Errorf("%d lines queued while the server is away, want 50", got)
	}
	p.up()
	send(10)
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got := messages(t, e); !slices.Equal(got, want) {
		t.Errorf("stored %d lines %v, want the %d accepted", len(got), got, len(want))
	}
	if c := q.Counts()["ds"]; c.Failed != 0 {
		t.Errorf("counts = %+v", c)
	}
}

// The server stores a batch and the answer never arrives, twice in a row. The batch, which
// spans several days, is stored once.
func TestLostAnswerStoresTheBatchOnce(t *testing.T) {
	p, v := newProxy(t, clickhousetest.NewDatabase(t))
	e := open(t, v)
	q := logstore.NewQueue(logstore.NewRouter(e, quiet()), logstore.QueueOptions{Logger: quiet()})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p.lose("7c1f-marker", 2)
	var ls []logstore.LogLine
	var want []string
	for i := range 40 {
		m := fmt.Sprintf("7c1f-marker %02d", i)
		ls = append(ls, logstore.LogLine{Time: time.Now().Add(-time.Duration(i%8) * 24 * time.Hour), Message: m})
		want = append(want, m)
	}
	if err := q.Append("ds", ls); err != nil {
		t.Fatal(err)
	}
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if left := p.left(); left != 0 {
		t.Fatalf("%d answers were not lost, so nothing was tested", left)
	}
	if got := messages(t, e); !slices.Equal(got, want) {
		t.Errorf("stored %d lines, want each of the %d once: %v", len(got), len(want), got)
	}
}

// Whatever a real server answers, the batch can be sent again and is stored once the server is
// mended. The error says whether the server answered and whether the batch may be stored.
func TestEveryFailureCanBeTriedAgain(t *testing.T) {
	admin := clickhousetest.NewDatabase(t)
	conn := clickhousetest.Open(t, admin)
	ctx := context.Background()
	user := clickhousetest.NewUser(t, admin, "pw")
	db, name := admin[chconn.Database], user[chconn.User]
	exec := func(q string) {
		t.Helper()
		if err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("GRANT ALL ON " + db + ".* TO " + name)
	exec("GRANT SELECT ON system.* TO " + name)
	p, v := newProxy(t, user)
	e := open(t, v)
	var want []string
	// A session keeps the settings and the login it began with.
	reconnect := func() { p.down(); p.up() }
	// Each step breaks something, and undo mends it.
	for _, s := range []struct {
		name            string
		do, undo        func()
		answered, maybe bool
	}{
		{"server away", p.down, p.up, false, false},
		{"over the memory limit", func() { exec("ALTER USER " + name + " SETTINGS max_memory_usage = 1"); reconnect() },
			func() { exec("ALTER USER " + name + " SETTINGS NONE"); reconnect() }, true, true},
		{"answer lost", func() { p.lose("answer lost", 1) }, func() {}, false, true},
		{"right taken away", func() { exec("REVOKE INSERT ON " + db + ".log_lines FROM " + name) },
			func() { exec("GRANT INSERT ON " + db + ".log_lines TO " + name) }, true, false},
		{"quota used up", func() {
			exec("CREATE QUOTA q_" + db + " FOR INTERVAL 1 hour MAX queries = 1 TO " + name)
			_, _ = e.CountDay(ctx, time.Now())
		},
			func() { exec("DROP QUOTA q_" + db) }, true, false},
		{"password changed", func() {
			exec("ALTER USER " + name + " IDENTIFIED BY 'other'")
			reconnect()
		}, func() { exec("ALTER USER " + name + " IDENTIFIED BY 'pw'") }, true, false},
		{"too many parts", func() {
			exec("ALTER TABLE " + db + ".log_lines MODIFY SETTING parts_to_throw_insert = 1, parts_to_delay_insert = 1")
		}, func() {
			exec("ALTER TABLE " + db + ".log_lines RESET SETTING parts_to_throw_insert, parts_to_delay_insert")
		}, true, false},
		{"table detached", func() { exec("DETACH TABLE " + db + ".log_lines") }, func() { exec("ATTACH TABLE " + db + ".log_lines") }, true, false},
	} {
		s.do()
		id := logstore.WithBatchID(ctx, strings.ReplaceAll(s.name, " ", "-"))
		batch := []logstore.LogLine{{Time: time.Now(), Message: s.name}}
		err := e.Append(id, batch)
		t.Logf("%s: %v", s.name, err)
		if err == nil || errors.Is(err, logstore.ErrInvalidLine) || errors.Is(err, logstore.ErrNoAnswer) == s.answered {
			t.Errorf("%s: err = %v, want one that came from the server: %v", s.name, err, s.answered)
		}
		if s.maybe != errors.Is(err, logstore.ErrMaybeStored) {
			t.Errorf("%s: err = %v, want an ErrMaybeStored: %v", s.name, err, s.maybe)
		}
		s.undo()
		if err := e.Append(id, batch); err != nil {
			t.Errorf("%s: %v after it was mended", s.name, err)
		}
		want = append(want, s.name)
	}
	slices.Sort(want)
	if got := messages(t, e); !slices.Equal(got, want) {
		t.Errorf("stored %q, want %q", got, want)
	}
}

// StoredDays finds which days of a batch are there, whatever the client was told.
func TestStoredDays(t *testing.T) {
	p, v := newProxy(t, clickhousetest.NewDatabase(t))
	e := open(t, v)
	ctx := context.Background()
	today := time.Now().UTC()
	if err := e.Append(logstore.WithBatchID(ctx, "before"), []logstore.LogLine{{Time: today.AddDate(0, 0, -5), Message: "before"}}); err != nil {
		t.Fatal(err)
	}
	batch := []logstore.LogLine{{Time: today, Message: "mark-1"}, {Time: today.AddDate(0, 0, -1), Message: "mark-2"}}
	id := logstore.WithBatchID(ctx, "b")
	p.down()
	if err := e.Append(id, batch); !errors.Is(err, logstore.ErrNoAnswer) {
		t.Fatal(err)
	}
	p.up()
	if days, err := e.StoredDays(ctx, "b"); err != nil || len(days) != 0 {
		t.Errorf("stored days %v, %v; want none", days, err)
	}
	p.lose("mark-1", 1)
	if err := e.Append(id, batch); !errors.Is(err, logstore.ErrMaybeStored) {
		t.Fatal(err)
	}
	// The server may still be at it, which is an error too.
	days, err := e.StoredDays(ctx, "b")
	for i := 0; err != nil && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
		days, err = e.StoredDays(ctx, "b")
	}
	if err != nil || len(days) != 2 {
		t.Errorf("stored days %v, %v; want both", days, err)
	}
	if _, err := e.StoredDays(ctx, "before"); err == nil {
		t.Error("an answer for a batch that isn't the last one")
	}
}

// The token works for a user whose profile turns deduplication off.
func TestDeduplicationIsOnWhateverTheProfileSays(t *testing.T) {
	admin := clickhousetest.NewDatabase(t)
	conn := clickhousetest.Open(t, admin)
	user := clickhousetest.NewUser(t, admin, "pw")
	for _, q := range []string{"GRANT ALL ON " + admin[chconn.Database] + ".* TO " + user[chconn.User], "GRANT SELECT ON system.* TO " + user[chconn.User],
		"ALTER USER " + user[chconn.User] + " SETTINGS insert_deduplicate = 0"} {
		if err := conn.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	e := open(t, user)
	id := logstore.WithBatchID(context.Background(), "b")
	for range 2 {
		if err := e.Append(id, []logstore.LogLine{{Time: time.Now(), Message: "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := messages(t, e); len(got) != 1 {
		t.Errorf("stored %d lines, want 1", len(got))
	}
}

// After an outage the queue holds far more than the server can take in one insert. It drains
// all the same, and each line is stored once.
func TestAFullQueueDrainsIntoASmallServer(t *testing.T) {
	admin := clickhousetest.NewDatabase(t)
	conn := clickhousetest.Open(t, admin)
	user := clickhousetest.NewUser(t, admin, "pw")
	name := user[chconn.User]
	for _, q := range []string{"GRANT ALL ON " + admin[chconn.Database] + ".* TO " + name, "GRANT SELECT ON system.* TO " + name,
		"ALTER USER " + name + " SETTINGS max_memory_usage = 45000000"} {
		if err := conn.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	p, v := newProxy(t, user)
	e := open(t, v)
	q := logstore.NewQueue(logstore.NewRouter(e, quiet()), logstore.QueueOptions{Logger: quiet()})
	p.down()
	var want []string
	for i := range 1200 {
		var b bytes.Buffer
		fmt.Fprintf(&b, "%06d ", i)
		for j := 0; b.Len() < 24<<10; j++ {
			fmt.Fprintf(&b, "at com.example.Handler%d.run(Handler.java:%d) ", i*j%977, j)
		}
		if err := q.Append("ds", []logstore.LogLine{{Time: time.Now().Add(-time.Duration(i%2) * 24 * time.Hour), Message: b.String()}}); err != nil {
			t.Fatal(err)
		}
		want = append(want, b.String())
	}
	p.up()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	tooBig := false
	for q.Stats().Queued > 0 && ctx.Err() == nil {
		var answer *ch.Exception
		tooBig = tooBig || errors.As(q.Stats().Retrying, &answer) && answer.Code == 241
		time.Sleep(10 * time.Millisecond)
	}
	if !tooBig {
		t.Error("the server took everything at once, so nothing was tested")
	}
	if err := q.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if got := messages(t, e); !slices.Equal(got, want) {
		t.Errorf("stored %d lines, want each of the %d once", len(got), len(want))
	}
	if c := q.Counts()["ds"]; c.Failed != 0 {
		t.Errorf("counts %+v", c)
	}
}
