package syslogrecv

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
)

func limitsServer() *server {
	return &server{conns: map[*tcpConn]struct{}{}, perSenderCap: maxConnsPerSender, firstLine: firstLineTimeout}
}

func pipeConn(t *testing.T) net.Conn {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	return a
}

func (s *server) admitAt(t *testing.T, ip string) *tcpConn {
	t.Helper()
	tc := s.admit(context.Background(), pipeConn(t), netip.MustParseAddr(ip))
	if tc == nil {
		t.Fatal("refused")
	}
	return tc
}

// At the Source limit one new connection closes one connection, not a network's worth.
func TestSourceLimitClosesOneConnection(t *testing.T) {
	s := limitsServer()
	for n := range 8 {
		for h := range 2 {
			for range 16 {
				s.admitAt(t, fmt.Sprintf("10.0.%d.%d", n, h+1))
			}
		}
	}
	if len(s.conns) != maxConns {
		t.Fatalf("setup: %d", len(s.conns))
	}
	s.admitAt(t, "10.9.9.9")
	if got := s.evicted.Load(); got != 1 || len(s.conns) != maxConns {
		t.Errorf("evicted %d, %d open", got, len(s.conns))
	}
}

// A quiet sender's only connection is kept while neighbours in its /24 hold several each.
func TestNeighboursDoNotCloseAQuietSender(t *testing.T) {
	s := limitsServer()
	router := s.admitAt(t, "192.168.1.1")
	router.valid.Store(true)
	router.lastValid.Store(time.Now().Add(-time.Hour).UnixNano())
	for range 16 {
		s.admitAt(t, "192.168.1.50")
	}
	for range 20 {
		s.admitAt(t, "192.168.1.51")
	}
	if _, ok := s.conns[router]; !ok {
		t.Error("the quiet sender's connection was closed to make room for its neighbours")
	}
	if n := s.count(func(o *tcpConn) bool { return o.net == netOf(router.sender) }); n > maxConnsPerNet {
		t.Errorf("%d connections in one /24", n)
	}
}

// The same holds when the Source as a whole is full.
func TestBusiestSenderLosesAtTheSourceLimit(t *testing.T) {
	s := limitsServer()
	quiet := s.admitAt(t, "172.16.0.1")
	quiet.valid.Store(true)
	quiet.lastValid.Store(time.Now().Add(-time.Hour).UnixNano())
	for n := range 7 {
		for h := range 2 {
			for range 16 {
				s.admitAt(t, fmt.Sprintf("10.0.%d.%d", n, h+1))
			}
		}
	}
	for range 16 {
		s.admitAt(t, "10.8.0.1")
	}
	for range 15 {
		s.admitAt(t, "10.8.1.1")
	}
	if len(s.conns) != maxConns {
		t.Fatalf("setup: %d", len(s.conns))
	}
	s.admitAt(t, "10.9.9.9")
	if _, ok := s.conns[quiet]; !ok {
		t.Error("a sender with one connection was closed while others held many")
	}
}

// Connections without a valid line go before ones that have sent one.
func TestUnvalidatedConnectionsAreClosedFirst(t *testing.T) {
	s := limitsServer()
	s.perSenderCap = 2
	a := s.admitAt(t, "10.0.0.1")
	a.valid.Store(true)
	b := s.admitAt(t, "10.0.0.1")
	s.admitAt(t, "10.0.0.1")
	if _, ok := s.conns[b]; ok {
		t.Error("the connection with no valid line stayed")
	}
	if _, ok := s.conns[a]; !ok {
		t.Error("the connection with a valid line was closed first")
	}
}

// Connection goroutines are bounded even while evicted ones are still ending.
func TestNewConnectionsAreRefusedAtTheGoroutineLimit(t *testing.T) {
	s := limitsServer()
	s.live = liveCap
	if tc := s.admit(context.Background(), pipeConn(t), netip.MustParseAddr("10.0.0.1")); tc != nil {
		t.Error("admitted above the goroutine limit")
	}
}

// An evicted connection's goroutine ends even while it waits on the rate limit.
func TestEvictedConnectionsEndWhileWaiting(t *testing.T) {
	port := freePort(t)
	sk := &sink{}
	startWith(t, Options{Sink: sk, DataDir: t.TempDir()}, settings(datasource.Settings{FieldTCP: "true", FieldTCPPort: strconv.Itoa(port), FieldRate: "1"}))
	base := runtime.NumGoroutine()
	payload := strings.Repeat("<14>a: b\n", 200)
	for range 150 {
		c := dialTCP(t, port)
		fmt.Fprint(c, payload)
		time.Sleep(5 * time.Millisecond)
		defer c.Close()
	}
	eventually(t, "evicted goroutines to end", func() bool {
		return runtime.NumGoroutine()-base <= 3*maxConnsPerSender
	})
}
