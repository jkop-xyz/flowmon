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
	return &server{conns: map[*tcpConn]struct{}{}, winding: map[netip.Addr]int{}, perSenderCap: maxConnsPerSender, firstLine: firstLineTimeout}
}

func pipeConn(t *testing.T) net.Conn {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	return a
}

// tryAdmit admits a connection from ip and returns it, or nil when it was refused.
func (s *server) tryAdmit(t *testing.T, ip string) *tcpConn {
	t.Helper()
	return s.admit(context.Background(), pipeConn(t), netip.MustParseAddr(ip))
}

func (s *server) admitAt(t *testing.T, ip string) *tcpConn {
	t.Helper()
	tc := s.tryAdmit(t, ip)
	if tc == nil {
		t.Fatalf("connection from %s refused", ip)
	}
	return tc
}

// established admits a connection from ip that has sent a valid line, and has since been quiet.
func (s *server) established(t *testing.T, ip string) *tcpConn {
	t.Helper()
	tc := s.admitAt(t, ip)
	tc.valid.Store(true)
	tc.lastValid.Store(time.Now().Add(-time.Hour).UnixNano())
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
	router := s.established(t, "192.168.1.1")
	for range 16 {
		s.admitAt(t, "192.168.1.50")
	}
	for range 20 {
		s.tryAdmit(t, "192.168.1.51")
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

// Neighbours that each hold one connection can't displace an established sender, whichever
// address is lower, in IPv4 and IPv6.
func TestEqualNeighboursDoNotDisplaceAnEstablishedSender(t *testing.T) {
	for name, addr := range map[string]func(host int) string{
		"IPv4": func(h int) string { return fmt.Sprintf("192.0.2.%d", h) },
		"IPv6": func(h int) string { return fmt.Sprintf("2001:db8::%x", h) },
	} {
		for _, each := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s with %d each", name, each), func(t *testing.T) {
				s := limitsServer()
				var router []*tcpConn
				for range each {
					router = append(router, s.established(t, addr(1)))
				}
				for h := 2; len(s.conns) < maxConnsPerNet; h++ {
					for range each {
						s.established(t, addr(h))
					}
				}
				for h := 100; h < 140; h++ {
					if n := s.tryAdmit(t, addr(h)); n != nil {
						n.valid.Store(true)
					}
				}
				kept := 0
				for _, r := range router {
					if _, ok := s.conns[r]; ok {
						kept++
					}
				}
				// A sender holding more than a new one may give up connections, never its last.
				if want := min(each, 1); kept < want || each == 1 && kept != 1 {
					t.Errorf("the established sender kept %d of %d connections", kept, each)
				}
			})
		}
	}
}

// A sender reconnecting into a full /24 keeps its new connection before its first line,
// even when a neighbour holding more reconnects right after it.
func TestReconnectingSenderKeepsItsPendingConnection(t *testing.T) {
	s := limitsServer()
	for range maxConnsPerSender {
		s.established(t, "192.0.2.10")
		s.established(t, "192.0.2.11")
	}
	if n := len(s.conns); n != maxConnsPerNet {
		t.Fatalf("setup: %d open, want a full /24 of %d", n, maxConnsPerNet)
	}
	router := s.admitAt(t, "192.0.2.1")
	s.tryAdmit(t, "192.0.2.11")
	if _, ok := s.conns[router]; !ok {
		t.Error("the reconnecting sender's only connection was closed for a neighbour holding more")
	}
}

// One address that keeps connecting can't use up the goroutine limit for the others.
func TestChurningAddressDoesNotRefuseOthers(t *testing.T) {
	s := limitsServer()
	var refused int
	for range 200 {
		if s.tryAdmit(t, "198.51.100.7") == nil {
			refused++
		}
	}
	if refused == 0 {
		t.Error("an address with many connections still ending was admitted without limit")
	}
	if s.live > maxConnsPerSender+windingDownMax+2 {
		t.Errorf("%d goroutines for one address", s.live)
	}
	if s.tryAdmit(t, "203.0.113.9") == nil {
		t.Error("another address was refused")
	}
}
