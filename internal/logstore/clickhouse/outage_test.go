package clickhouse

import (
	"bytes"
	"context"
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
	// loseAnswer, when set, is a text: the next loseTimes connections that send it get no
	// further answer, and break once the server has answered.
	loseAnswer []byte
	loseTimes  int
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
				if p.loseTimes > 0 && bytes.Contains(buf[:n], p.loseAnswer) {
					p.loseTimes--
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
	p.mu.Lock()
	p.loseAnswer, p.loseTimes = []byte("7c1f-marker"), 2
	p.mu.Unlock()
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
	p.mu.Lock()
	left := p.loseTimes
	p.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d answers were not lost, so nothing was tested", left)
	}
	if got := messages(t, e); !slices.Equal(got, want) {
		t.Errorf("stored %d lines, want each of the %d once: %v", len(got), len(want), got)
	}
}
