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
	"sync"
	"testing"
	"time"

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

// Which failures of a real server a retry can fix.
func TestWhichFailuresPass(t *testing.T) {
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
	// Each step breaks something, and undo mends it.
	for _, s := range []struct {
		name            string
		do, undo        func()
		retry, unstored bool
	}{
		{"server away", p.down, p.up, true, true},
		{"over the memory limit", func() { exec("ALTER USER " + name + " SETTINGS max_memory_usage = 1") },
			func() { exec("ALTER USER " + name + " SETTINGS NONE") }, true, false},
		{"answer lost", func() { p.lose("answer lost", 1) }, func() {}, true, false},
		{"right taken away", func() { exec("REVOKE INSERT ON " + db + ".log_lines FROM " + name) },
			func() { exec("GRANT INSERT ON " + db + ".log_lines TO " + name) }, false, true},
		{"column gone", func() { exec("ALTER TABLE " + db + ".log_lines DROP COLUMN sender") },
			func() { exec("ALTER TABLE " + db + ".log_lines ADD COLUMN sender String") }, false, true},
		{"password changed", func() {
			exec("ALTER USER " + name + " IDENTIFIED BY 'other'")
			p.down()
			p.up()
		}, func() { exec("ALTER USER " + name + " IDENTIFIED BY 'pw'") }, false, true},
		{"table gone", func() { exec("DROP TABLE " + db + ".log_lines SYNC") }, func() {}, false, true},
	} {
		s.do()
		err := e.Append(ctx, []logstore.LogLine{{Time: time.Now(), Message: s.name}})
		t.Logf("%s: %v", s.name, err)
		if err == nil || errors.Is(err, logstore.ErrRetry) != s.retry {
			t.Errorf("%s: err = %v, want an ErrRetry: %v", s.name, err, s.retry)
		}
		if s.unstored && errors.Is(err, logstore.ErrMaybeStored) {
			t.Errorf("%s: %v, but nothing was stored", s.name, err)
		}
		s.undo()
	}
}
