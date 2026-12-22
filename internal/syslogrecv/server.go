package syslogrecv

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

const (
	// batchLines is the most lines of one TCP connection queued together.
	batchLines = 500
	// maxConns is the most connections one Source holds open at once. maxConnsPerSender is
	// the most one sender address may hold, and maxConnsPerNet the most one /24 (IPv4) or
	// /64 (IPv6) may hold, so that one sender or one network can't use every slot. At a
	// limit, the longest-idle connection in the way is closed to admit the new one.
	maxConns          = 256
	maxConnsPerSender = 16
	maxConnsPerNet    = 32
	// idleTimeout closes a connection that sent nothing for this long. Each read renews it.
	idleTimeout = 30 * time.Minute
	// firstLineTimeout is how long a new connection has to send its first valid line.
	// Unlike the idle timeout, bytes that aren't a valid line don't renew it.
	firstLineTimeout = 15 * time.Second
	// rebindEvery is how long a listener that couldn't bind waits before it tries again.
	rebindEvery = 15 * time.Second
	// fullStep is the longest pause between tries on a full queue.
	fullStep = 250 * time.Millisecond
	// minSleep is the shortest wait worth sleeping for; shorter debts add up to one.
	minSleep = 2 * time.Millisecond
	// handshakeTimeout bounds a TLS handshake.
	handshakeTimeout = 10 * time.Second
	// udpBuffer is the receive buffer asked for, so a burst isn't lost in the kernel.
	udpBuffer = 4 << 20
	// stalledFor is how long after the last full-queue wait the Source still says TCP
	// senders are being slowed.
	stalledFor = 15 * time.Second
)

// server is one running Source: its listeners and what it counts.
type server struct {
	sink logreceive.Sink
	id   string
	cfg  config
	log  *slog.Logger
	rep  datasource.Reporter
	now  func() time.Time
	dir  string
	lim  *limiter
	recv *logreceive.Receiver

	idle         time.Duration
	firstLine    time.Duration
	perSenderCap int
	listen       func(network, addr string) (net.Listener, error)

	// accepted counts lines queued since the last health report.
	accepted atomic.Int64
	// The totals below count since the Source started.
	notAllowed  atomic.Int64 // datagrams and connections from addresses off the allowlist
	rateDropped atomic.Int64 // UDP lines over the sender's limit
	refused     atomic.Int64 // UDP lines the Log Store's queue turned away
	failed      atomic.Int64 // lines the queue couldn't take for another reason
	evicted     atomic.Int64 // connections closed at a connection limit to admit a new one
	turnedAway  atomic.Int64 // connections refused because too many closing ones were still winding down
	lastBlocked atomic.Pointer[string]
	stalledAt   atomic.Int64 // unix nanos of the last wait on a full queue

	mu      sync.Mutex
	down    map[string]error      // listeners that aren't bound, by name, with why
	failing bool                  // Failed was reported and not yet followed by a Succeeded
	conns   map[*tcpConn]struct{} // TCP and TLS connections that count against the limits
	live    int                   // connection goroutines that have not exited, evicted ones included
	seq     uint64
	winding map[netip.Addr]int // evicted connections whose goroutines haven't exited, by sender
}

func newServer(o Options, c config, id string, rep datasource.Reporter) *server {
	return &server{sink: o.Sink, id: id, cfg: c, log: o.Logger.With("source", id), rep: rep, now: o.Now,
		dir: SelfSignedDir(o.DataDir, id), lim: newLimiter(c.rate), recv: logreceive.NewReceiver(id, rep),
		down: map[string]error{}, conns: map[*tcpConn]struct{}{}, winding: map[netip.Addr]int{},
		idle: or(o.IdleTimeout, idleTimeout), firstLine: or(o.FirstLineTimeout, firstLineTimeout), perSenderCap: int(or(time.Duration(o.MaxConnsPerSender), maxConnsPerSender)), listen: o.listen}
}

func or[T comparable](v, def T) T {
	var zero T
	if v == zero {
		return def
	}
	return v
}

func (s *server) run(ctx context.Context) {
	var wg sync.WaitGroup
	listen := func(name string, serve func(ctx context.Context, ready func()) error) {
		wg.Go(func() { s.supervise(ctx, name, serve) })
	}
	if s.cfg.udp {
		listen(fmt.Sprintf("UDP :%d", s.cfg.udpPort), s.serveUDP)
	}
	if s.cfg.tcp {
		listen(fmt.Sprintf("TCP :%d", s.cfg.tcpPort), func(ctx context.Context, ready func()) error {
			return s.serveTCP(ctx, s.cfg.tcpPort, nil, ready)
		})
	}
	if s.cfg.tls {
		listen(fmt.Sprintf("TLS :%d", s.cfg.tlsPort), func(ctx context.Context, ready func()) error {
			p, err := newCertProvider(s.cfg.tlsCert, s.cfg.tlsKey, s.dir, s.now, s.log)
			if err != nil {
				return fmt.Errorf("certificate: %w", err)
			}
			return s.serveTCP(ctx, s.cfg.tlsPort, &tls.Config{GetCertificate: p.get, MinVersion: tls.VersionTLS12}, ready)
		})
	}
	wg.Go(func() { s.report(ctx) })
	wg.Wait()
}

// supervise runs serve, and runs it again after rebindEvery when it ends before ctx does:
// a port taken by another program, or one that needs privileges, can be freed later.
func (s *server) supervise(ctx context.Context, name string, serve func(context.Context, func()) error) {
	for ctx.Err() == nil {
		err := serve(ctx, func() { s.markUp(name) })
		if ctx.Err() != nil {
			return
		}
		s.markDown(name, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(rebindEvery):
		}
	}
}

func (s *server) markDown(name string, err error) {
	if err == nil {
		err = errors.New("stopped")
	}
	s.log.Warn("syslog listener is down", "listener", name, "err", err)
	s.mu.Lock()
	s.down[name] = fmt.Errorf("%s: %w", name, err)
	s.failing = true
	why := s.downLocked()
	s.mu.Unlock()
	s.rep.Failed(why)
}

// downLocked is the failure of every listener that is down, in name order. s.mu must be
// held. It is the Source's one error: the UI shows it as a diagnosis, so the listeners
// aren't repeated as warnings.
func (s *server) downLocked() error {
	errs := make([]error, 0, len(s.down))
	for _, name := range slices.Sorted(maps.Keys(s.down)) {
		errs = append(errs, s.down[name])
	}
	return errors.Join(errs...)
}

func (s *server) markUp(name string) {
	s.log.Info("syslog listening", "listener", name)
	s.mu.Lock()
	_, wasDown := s.down[name]
	delete(s.down, name)
	recovered := wasDown && len(s.down) == 0 && s.failing
	if recovered {
		s.failing = false
	}
	var still error
	if wasDown && len(s.down) > 0 {
		still = s.downLocked()
	}
	s.mu.Unlock()
	if still != nil {
		s.rep.Failed(still)
	}
	if recovered {
		s.rep.Succeeded("listening on " + strings.Join(s.cfg.listeners(), ", "))
	}
}

// report tells the Source's health once a second: lines that arrived, and the counts of
// what was dropped, as warnings.
func (s *server) report(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var last []string
	sweeps := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := s.now()
		// While a listener is down the Source stays Failing: Received would report a
		// success and flip it to OK. The count is kept and reported once all are up.
		if !s.anyDown() {
			if n := s.accepted.Swap(0); n > 0 {
				s.recv.Received(int(n))
			}
		}
		if sweeps++; sweeps%30 == 0 {
			s.lim.sweep(now)
		}
		if w := s.warnings(now); !slices.Equal(w, last) {
			s.rep.Warn(w)
			last = w
		}
	}
}

func (s *server) anyDown() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.down) > 0
}

func (s *server) warnings(now time.Time) []string {
	var w []string
	if n := s.notAllowed.Load(); n > 0 {
		last := ""
		if p := s.lastBlocked.Load(); p != nil {
			last = " The latest was from " + *p + "."
		}
		w = append(w, fmt.Sprintf("%d datagrams or connections from senders outside the allowlist were dropped since this Source started.%s", n, last))
	}
	if n := s.rateDropped.Load(); n > 0 {
		w = append(w, fmt.Sprintf("%d UDP lines over the limit of %d lines a second per sender were dropped. Send over TCP or TLS to be slowed down instead, or raise the limit.", n, int(s.cfg.rate)))
	}
	if n := s.refused.Load(); n > 0 {
		w = append(w, fmt.Sprintf("%d UDP lines were refused because Flowmon's log queue was full or the Log Store is unavailable.", n))
	}
	if n := s.failed.Load(); n > 0 {
		w = append(w, fmt.Sprintf("%d lines could not be queued.", n))
	}
	if n := s.turnedAway.Load(); n > 0 {
		w = append(w, fmt.Sprintf("%d connections were turned away while closed connections were still winding down.", n))
	}
	if n := s.evicted.Load(); n > 0 {
		w = append(w, fmt.Sprintf("%d idle connections were closed to make room: %d are open already, %d from one sender, or %d from one network.", n, maxConns, s.perSenderCap, maxConnsPerNet))
	}
	if at := s.stalledAt.Load(); at > 0 && now.Sub(time.Unix(0, at)) < stalledFor {
		w = append(w, "TCP and TLS senders are being slowed down: Flowmon's log queue is full or the Log Store is unavailable.")
	}
	return w
}

func (s *server) context(sender netip.Addr, now time.Time) ParseContext {
	return ParseContext{Sender: sender, Now: now, Zone: s.cfg.zone}
}

// block counts a datagram or connection from an address the allowlist doesn't list.
func (s *server) block(a netip.Addr) {
	s.notAllowed.Add(1)
	str := canon(a).String()
	s.lastBlocked.Store(&str)
}

// ---- UDP ----

func (s *server) serveUDP(ctx context.Context, ready func()) error {
	pc, err := net.ListenPacket("udp", fmt.Sprintf(":%d", s.cfg.udpPort))
	if err != nil {
		return err
	}
	conn := pc.(*net.UDPConn)
	defer conn.Close()
	_ = conn.SetReadBuffer(udpBuffer)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	ready()
	buf := make([]byte, 64<<10)
	for {
		n, ap, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		s.datagram(buf[:n], canon(ap.Addr()))
	}
}

// datagram handles one UDP message from a. Whatever can't be queued is counted.
func (s *server) datagram(b []byte, a netip.Addr) {
	if !allowed(s.cfg.allow, a) {
		s.block(a)
		return
	}
	now := s.now()
	if !s.lim.allow(a, now) {
		s.rateDropped.Add(1)
		return
	}
	line, ok := Parse(b, s.context(a, now))
	if !ok {
		return
	}
	switch err := s.sink.Append(s.id, []logstore.LogLine{line}); {
	case err == nil:
		s.accepted.Add(1)
	case errors.Is(err, logstore.ErrFull), errors.Is(err, logstore.ErrUnavailable), errors.Is(err, logstore.ErrTooLarge), errors.Is(err, logstore.ErrClosed):
		s.refused.Add(1)
	default:
		s.failed.Add(1)
		s.log.Error("queuing a syslog line", "err", err)
	}
}

// ---- TCP and TLS ----

// serveTCP accepts connections on port; with a TLS config, they are TLS connections.
func (s *server) serveTCP(ctx context.Context, port int, tlsCfg *tls.Config, ready func()) error {
	listen := s.listen
	if listen == nil {
		listen = net.Listen
	}
	ln, err := listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return err
	}
	cctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	// On any way out the listener and the connections are closed before waiting for them,
	// so a listener that failed is reported at once and can bind again.
	defer func() {
		_ = ln.Close()
		cancel()
		wg.Wait()
	}()
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	ready()
	var backoff time.Duration
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			if temporaryAccept(err) {
				// Out of file descriptors, or a connection reset before it was accepted:
				// wait and go on, as net/http does.
				backoff = min(max(2*backoff, 5*time.Millisecond), time.Second)
				s.log.Warn("syslog accept failed; retrying", "err", err, "in", backoff)
				if !sleep(ctx, backoff) {
					return nil
				}
				continue
			}
			return err
		}
		backoff = 0
		ap, ok := netip.AddrPort{}, false
		if ta, isTCP := c.RemoteAddr().(*net.TCPAddr); isTCP {
			ap, ok = ta.AddrPort(), true
		}
		addr := canon(ap.Addr())
		if !ok || !allowed(s.cfg.allow, addr) {
			s.block(addr)
			_ = c.Close()
			continue
		}
		tc := s.admit(cctx, c, addr)
		if tc == nil {
			s.turnedAway.Add(1)
			_ = c.Close()
			continue
		}
		wg.Go(func() {
			defer s.release(tc)
			s.serveConn(tc, tlsCfg)
		})
	}
}

// temporaryAccept says whether an Accept error is one to wait out.
func temporaryAccept(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.ENOBUFS) || errors.Is(err, syscall.ENOMEM)
}

// liveCap is the most connection goroutines that may exist at once, evicted ones that are
// still winding down included.
const liveCap = 2 * maxConns

// tcpConn is one open TCP or TLS connection and what the limits need to know about it.
type tcpConn struct {
	conn   net.Conn
	sender netip.Addr
	net    netip.Prefix // the sender's /24 or /64
	seq    uint64       // admission order, to break ties
	// ctx ends the connection's goroutine; cancel is called when it is evicted.
	ctx    context.Context
	cancel context.CancelFunc
	// lastValid is when it last sent a valid line, or when it connected, in unix nanos.
	lastValid atomic.Int64
	// valid is set once it has sent a valid line. firstBy is when it must have by.
	valid   atomic.Bool
	firstBy time.Time
	// gone is set, under the server's lock, when it is evicted.
	gone bool
}

// netOf is the network a sender's connections are counted under.
func netOf(a netip.Addr) netip.Prefix {
	bits := 64
	if a.Is4() {
		bits = 24
	}
	p, _ := a.Prefix(bits)
	return p
}

// older orders the connections to close first: those that haven't sent a valid line, then
// the longest since a valid line, then the earliest admitted.
func (t *tcpConn) older(o *tcpConn) bool {
	if tv, ov := t.valid.Load(), o.valid.Load(); tv != ov {
		return !tv
	}
	if tl, ol := t.lastValid.Load(), o.lastValid.Load(); tl != ol {
		return tl < ol
	}
	return t.seq < o.seq
}

// windingDownMax is how many evicted connections of one address may still be ending
// before its new connections are refused.
const windingDownMax = 4

// admit registers c from a, or returns nil when it should be refused: too many connection
// goroutines exist, too many of the sender's evicted connections are still ending, or the
// limits are full of connections that have a better claim. At a limit it closes
// connections to make room, in this order:
//   - at the sender limit, the sender's own longest-idle connection;
//   - at the network and Source limits, the oldest connection that has not sent a valid
//     line, then one of the sender holding more connections than the new sender would hold,
//     the most recently admitted among those with the most, its longest-idle connection.
//
// A sender's established connections are never closed for senders that hold fewer.
func (s *server) admit(parent context.Context, c net.Conn, a netip.Addr) *tcpConn {
	now := time.Now()
	t := &tcpConn{conn: c, sender: a, net: netOf(a), firstBy: now.Add(s.firstLine)}
	t.lastValid.Store(now.UnixNano())
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live >= liveCap || s.winding[a] > windingDownMax {
		return nil
	}
	own := func(o *tcpConn) bool { return o.sender == a }
	for s.count(own) >= s.perSenderCap {
		s.evict(s.oldest(own))
	}
	inNet := func(o *tcpConn) bool { return o.net == t.net }
	all := func(*tcpConn) bool { return true }
	for _, scope := range []struct {
		match func(*tcpConn) bool
		limit int
	}{{inNet, maxConnsPerNet}, {all, maxConns}} {
		for s.count(scope.match) >= scope.limit {
			v := s.victim(scope.match, s.count(own)+1)
			if v == nil {
				return nil
			}
			s.evict(v)
		}
	}
	t.ctx, t.cancel = context.WithCancel(parent)
	s.seq++
	t.seq = s.seq
	s.conns[t] = struct{}{}
	s.live++
	return t
}

func (s *server) count(match func(*tcpConn) bool) int {
	n := 0
	for o := range s.conns {
		if match(o) {
			n++
		}
	}
	return n
}

// oldest is the connection among those matching that older puts first, or nil.
func (s *server) oldest(match func(*tcpConn) bool) *tcpConn {
	var v *tcpConn
	for o := range s.conns {
		if match(o) && (v == nil || o.older(v)) {
			v = o
		}
	}
	return v
}

// victim picks the connection to close among those matching to admit a sender that would
// then hold newHolds there, or nil when none has a worse claim. s.mu is held.
func (s *server) victim(match func(*tcpConn) bool, newHolds int) *tcpConn {
	per := map[netip.Addr]int{}
	newest := map[netip.Addr]uint64{}
	for o := range s.conns {
		if match(o) {
			per[o.sender]++
			newest[o.sender] = max(newest[o.sender], o.seq)
		}
	}
	// A connection that hasn't sent a valid line yet goes first, but only from a sender
	// holding at least as many as the newcomer would: a reconnecting sender's only
	// connection, still in its TLS handshake or before its first line, isn't taken by a
	// neighbour that already holds more.
	var unvalidated *tcpConn
	for o := range s.conns {
		if match(o) && !o.valid.Load() && per[o.sender] >= newHolds && (unvalidated == nil || o.seq < unvalidated.seq) {
			unvalidated = o
		}
	}
	if unvalidated != nil {
		return unvalidated
	}
	var top netip.Addr
	for a, n := range per {
		if n <= newHolds {
			continue
		}
		if !top.IsValid() || n > per[top] || n == per[top] && newest[a] > newest[top] {
			top = a
		}
	}
	if !top.IsValid() {
		return nil
	}
	return s.oldest(func(o *tcpConn) bool { return match(o) && o.sender == top })
}

// evict closes t and ends its goroutine. s.mu is held.
func (s *server) evict(t *tcpConn) {
	delete(s.conns, t)
	t.gone = true
	s.winding[t.sender]++
	s.evicted.Add(1)
	t.cancel()
	_ = t.conn.Close()
}

// release is called when t's goroutine has exited.
func (s *server) release(t *tcpConn) {
	t.cancel()
	s.mu.Lock()
	delete(s.conns, t)
	s.live--
	if t.gone {
		if s.winding[t.sender]--; s.winding[t.sender] <= 0 {
			delete(s.winding, t.sender)
		}
	}
	s.mu.Unlock()
}

// serveConn reads messages from one connection until it ends. It reads no faster than the
// sender's rate limit lets lines through, and not at all while the Log Store's queue is
// full: the sender's own buffer holds the rest.
func (s *server) serveConn(t *tcpConn, tlsCfg *tls.Config) {
	ctx, c, sender := t.ctx, t.conn, t.sender
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if tlsCfg != nil {
		tc := tls.Server(c, tlsCfg)
		_ = tc.SetDeadline(time.Now().Add(handshakeTimeout))
		if err := tc.Handshake(); err != nil {
			s.log.Debug("syslog TLS handshake failed", "sender", sender, "err", err)
			return
		}
		_ = tc.SetDeadline(time.Time{})
		c = tc
	}
	var batch []logstore.LogLine
	dead := false
	flush := func() {
		if len(batch) == 0 || dead {
			return
		}
		if !s.appendWaiting(ctx, batch) {
			dead = true
		}
		batch = batch[:0]
	}
	br := bufio.NewReaderSize(onBlock{c, flush, s.idle, t}, 64<<10)
	fr := newFrameReader(br)
	for !dead && ctx.Err() == nil {
		msg, cut, err := fr.Next()
		if len(msg) > 0 {
			now := s.now()
			if line, ok := Parse(msg, s.context(sender, now)); ok {
				t.valid.Store(true)
				t.lastValid.Store(time.Now().UnixNano())
				if cut {
					setField(&line, FieldCut, "message")
				}
				if w := s.lim.reserve(sender, now); w >= minSleep {
					flush()
					if !sleep(ctx, w) {
						return
					}
				}
				batch = append(batch, line)
				if len(batch) >= batchLines {
					flush()
				}
			}
		}
		if err != nil {
			flush()
			return
		}
	}
}

// onBlock runs flush before each read from the connection, which is when the reader would
// otherwise sit on lines it has parsed while it waits for more.
type onBlock struct {
	net.Conn
	flush func()
	idle  time.Duration
	t     *tcpConn
}

// Read also renews the idle deadline: a connection that sends nothing for r.idle is closed.
// Until its first valid line, the deadline is the one fixed when it connected instead.
func (r onBlock) Read(p []byte) (int, error) {
	r.flush()
	deadline := time.Now().Add(r.idle)
	if !r.t.valid.Load() && r.t.firstBy.Before(deadline) {
		deadline = r.t.firstBy
	}
	_ = r.Conn.SetReadDeadline(deadline)
	return r.Conn.Read(p)
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// appendWaiting queues lines, waiting while the queue is full. It returns false once the
// Source is stopping or the queue is closed: the lines then get one last try.
func (s *server) appendWaiting(ctx context.Context, lines []logstore.LogLine) bool {
	for {
		err := logreceive.Offer(s.sink, s.id, lines)
		var full *logstore.FullError
		switch {
		case err == nil:
			s.accepted.Add(int64(len(lines)))
			return true
		case errors.As(err, &full):
			s.stalledAt.Store(s.now().UnixNano())
			if !sleep(ctx, min(full.RetryAfter, fullStep)) {
				if s.sink.Append(s.id, lines) == nil {
					s.accepted.Add(int64(len(lines)))
				}
				return false
			}
		case errors.Is(err, logstore.ErrClosed):
			return false
		default:
			s.failed.Add(int64(len(lines)))
			s.log.Error("queuing syslog lines", "err", err)
			return true
		}
	}
}
