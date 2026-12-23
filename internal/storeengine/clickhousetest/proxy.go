package clickhousetest

import (
	"bytes"
	"maps"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

// Proxy stands between Flowmon and the test server, so a test can take the server away
// without stopping it for the other tests.
type Proxy struct {
	t        testing.TB
	addr, to string

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]bool
	// The next losing connections that send marker don't hear the server's answer to it.
	marker []byte
	losing int
	// Connections that send slow hear nothing back for delay.
	slow  []byte
	delay time.Duration
	// What has late in it reaches the server after lateBy, whether or not the client waits.
	late   []byte
	lateBy time.Duration
	// A silent proxy keeps connections open and passes nothing on.
	silent bool
}

// NewProxy starts a proxy to the server in v, and returns the settings that connect through
// it.
func NewProxy(t testing.TB, v storeengine.Values) (*Proxy, storeengine.Values) {
	t.Helper()
	p := &Proxy{t: t, addr: "127.0.0.1:0", to: net.JoinHostPort(v[clickhouse.Host], v[clickhouse.Port]), conns: map[net.Conn]bool{}}
	p.Up()
	t.Cleanup(p.Down)
	via := maps.Clone(v)
	via[clickhouse.Host], via[clickhouse.Port], _ = net.SplitHostPort(p.addr)
	return p, via
}

// Up accepts connections, on the same port every time.
func (p *Proxy) Up() {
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

// Down refuses connections and breaks the open ones.
func (p *Proxy) Down() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ln.Close()
	for c := range p.conns {
		c.Close()
	}
	clear(p.conns)
}

// Lose lets the server store the next insert that has marker in it, and loses its answer,
// as many times as given.
func (p *Proxy) Lose(marker string, times int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.marker, p.losing = []byte(marker), times
}

func (p *Proxy) Left() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.losing
}

// Slow makes the server look slow at the statements that have marker in them: their answer
// comes after delay, with nothing before it. An empty marker ends that.
func (p *Proxy) Slow(marker string, delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.slow, p.delay = []byte(marker), delay
}

// Late makes the statements that have marker in them reach the server only after delay, even
// when the client that sent them is gone by then. An empty marker ends that for new ones.
func (p *Proxy) Late(marker string, delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.late, p.lateBy = []byte(marker), delay
}

// Silence makes the server look gone without a word, as after a power cut: connections stay
// open, and nothing passes in either direction.
func (p *Proxy) Silence() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.silent = true
}

func (p *Proxy) isSilent() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.silent
}

// endOfStream is the last byte of the server's answer to a statement that went well.
const endOfStream = 5

func (p *Proxy) serve(c net.Conn) {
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
	var slowUntil atomic.Int64 // Unix nanoseconds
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
				if len(p.slow) > 0 && bytes.Contains(buf[:n], p.slow) {
					slowUntil.Store(time.Now().Add(p.delay).UnixNano())
				}
				var wait time.Duration
				if len(p.late) > 0 && bytes.Contains(buf[:n], p.late) {
					wait = p.lateBy
				}
				p.mu.Unlock()
				time.Sleep(wait)
				if p.isSilent() {
					continue
				}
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
			if buf[n-1] == endOfStream {
				return // the server has stored the insert, and the client never hears it
			}
			// It says other things first, and drops an insert whose client hangs up by then.
			_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
			continue
		default:
		}
		time.Sleep(time.Until(time.Unix(0, slowUntil.Load())))
		if p.isSilent() {
			continue
		}
		if _, err := c.Write(buf[:n]); err != nil {
			return
		}
	}
}
