// Package collector receives flow export datagrams, decodes them per transport
// session, and keeps the per-Exporter state shown on the Sources page.
package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jkop-xyz/flowmon/internal/capture"
	"github.com/jkop-xyz/flowmon/internal/ipfix"
)

// Collector-level deviations, reported alongside ipfix.Deviation values.
const (
	DevUnknownVersion ipfix.Deviation = "unknown_version"
	DevDecoderPanic   ipfix.Deviation = "decoder_panic"
)

// RecordSink receives decoded records. It is called outside the collector's lock and
// must not keep the slice beyond the call (the records themselves may be kept).
type RecordSink interface {
	Records(exporter netip.Addr, records []ipfix.Record)
}

// DiscardSink drops records. It is used until the Flow Store exists.
type DiscardSink struct{}

// Records implements RecordSink.
func (DiscardSink) Records(netip.Addr, []ipfix.Record) {}

// Admission is what the collector does with an Exporter's datagrams.
type Admission uint8

// Admissions.
const (
	// AdmitPending decodes (so Templates are kept) but drops and counts the data.
	AdmitPending Admission = iota
	AdmitAccept
	// AdmitIgnore drops datagrams without decoding.
	AdmitIgnore
)

func (a Admission) String() string {
	switch a {
	case AdmitAccept:
		return "approved"
	case AdmitIgnore:
		return "ignored"
	}
	return "pending"
}

// Gate decides admission per Exporter. It is asked for every datagram, so decisions
// apply at once; it must be fast and must not depend on the App Store.
type Gate interface {
	Admission(exporter netip.Addr) Admission
}

// GateFunc adapts a function to Gate.
type GateFunc func(netip.Addr) Admission

// Admission implements Gate.
func (f GateFunc) Admission(a netip.Addr) Admission { return f(a) }

// Options configure a Collector.
type Options struct {
	Limits ipfix.Limits
	// MaxExporters caps how many Exporters are tracked, so spoofed sources can't exhaust memory.
	MaxExporters int
	// MaxSessionsPerExporter caps transport sessions (source ports) kept per Exporter.
	MaxSessionsPerExporter int
	// MaxPending caps Pending Exporters, so spoofed sources can't fill the list.
	MaxPending int
	// NewExportersPerMinute rate-limits how fast unknown sources become Exporters.
	NewExportersPerMinute int
	// ReceiveBuffer is the socket receive buffer to ask for; 0 means 8 MiB.
	ReceiveBuffer int
	// Gate decides admission; nil accepts every Exporter.
	Gate    Gate
	Sink    RecordSink
	Capture *capture.Writer
	Logger  *slog.Logger
	// Now returns the current time; tests replace it.
	Now func() time.Time
}

// Collector is safe for concurrent use.
type Collector struct {
	opts      Options
	mu        sync.Mutex
	exporters map[netip.Addr]*exporter
	listeners []*listener
	// lastAccepted is when records from an approved Exporter last went to the sink.
	lastAccepted     time.Time
	lastAcceptedFrom netip.Addr
	overLimit        uint64 // datagrams dropped because MaxExporters was reached
	// overPending counts datagrams dropped because MaxPending was reached.
	overPending uint64
	// rateLimited counts datagrams from new sources dropped by NewExportersPerMinute.
	rateLimited uint64
	newTokens   float64
	newRefill   time.Time
	started     time.Time
	// win counts what arrived in the current minute, for one Debug summary a minute.
	win debugWindow
}

// debugWindow is a minute of datagram counts. Debug logging says what arrived in it as
// one record instead of one record per datagram, so the volume stays bounded.
type debugWindow struct {
	start                                           time.Time
	datagrams, bytes, records, templates, redefined int
	exporters                                       map[netip.Addr]struct{}
}

// roll starts the window a datagram at now belongs to. It returns the finished minute
// when this datagram opens the next, and starts an empty one when there is none, so
// counters never carry over from an earlier window.
func (w *debugWindow) roll(now time.Time) (done *debugWindow) {
	if !w.start.IsZero() && now.Sub(w.start) < time.Minute {
		return nil
	}
	if !w.start.IsZero() {
		prev := *w
		done = &prev
	}
	*w = debugWindow{start: now, exporters: map[netip.Addr]struct{}{}}
	return done
}

// add counts one datagram into the open window.
func (w *debugWindow) add(src netip.Addr, bytes, records int) {
	w.datagrams++
	w.bytes += bytes
	w.records += records
	w.exporters[src] = struct{}{}
}

func (c *Collector) logWindow(w *debugWindow) {
	c.opts.Logger.Debug("datagrams in the last minute", "datagrams", w.datagrams, "bytes", w.bytes, "records", w.records,
		"templates", w.templates, "template_redefinitions", w.redefined, "exporters", len(w.exporters))
}

// New returns a Collector. Zero option values get defaults.
func New(opts Options) *Collector {
	if opts.Limits == (ipfix.Limits{}) {
		opts.Limits = ipfix.DefaultLimits()
	}
	if opts.MaxExporters <= 0 {
		opts.MaxExporters = 64
	}
	if opts.MaxSessionsPerExporter <= 0 {
		opts.MaxSessionsPerExporter = 8
	}
	if opts.MaxPending <= 0 {
		opts.MaxPending = 16
	}
	if opts.NewExportersPerMinute <= 0 {
		opts.NewExportersPerMinute = 10
	}
	if opts.ReceiveBuffer <= 0 {
		opts.ReceiveBuffer = 8 << 20
	}
	if opts.Gate == nil {
		opts.Gate = GateFunc(func(netip.Addr) Admission { return AdmitAccept })
	}
	if opts.Sink == nil {
		opts.Sink = DiscardSink{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	now := opts.Now()
	return &Collector{opts: opts, exporters: map[netip.Addr]*exporter{}, started: now,
		newTokens: float64(opts.NewExportersPerMinute), newRefill: now}
}

// listener is one socket the collector receives on.
type listener struct {
	address      string
	requested    int
	granted      int
	dropsCounted bool
	datagrams    atomic.Uint64
	kernelDrops  atomic.Uint64
}

// ListenerStatus describes one collector socket.
type ListenerStatus struct {
	Address string `json:"address"`
	// RequestedBuffer and GrantedBuffer are the receive buffer asked for and what the
	// kernel gave (0 when unknown).
	RequestedBuffer int `json:"requestedBuffer"`
	GrantedBuffer   int `json:"grantedBuffer"`
	// KernelDrops counts datagrams the kernel dropped because the buffer was full;
	// DropsCounted is false where the kernel can't report them.
	KernelDrops  uint64 `json:"kernelDrops"`
	DropsCounted bool   `json:"dropsCounted"`
	Datagrams    uint64 `json:"datagrams"`
}

func (l *listener) status() ListenerStatus {
	return ListenerStatus{Address: l.address, RequestedBuffer: l.requested, GrantedBuffer: l.granted,
		KernelDrops: l.kernelDrops.Load(), DropsCounted: l.dropsCounted, Datagrams: l.datagrams.Load()}
}

// ListenUDP receives datagrams on addr until ctx is done. It returns once the socket is
// bound (or binding failed); receiving continues in a goroutine.
func (c *Collector) ListenUDP(ctx context.Context, addr string) error {
	conn, err := net.ListenPacket("udp", addr)
	if err != nil {
		return fmt.Errorf("listening on %s/udp: %w", addr, err)
	}
	udp := conn.(*net.UDPConn)
	local := udp.LocalAddr().(*net.UDPAddr).AddrPort()
	l := &listener{address: local.String() + "/udp", requested: c.opts.ReceiveBuffer}
	l.granted, l.dropsCounted = tuneSocket(udp, c.opts.ReceiveBuffer)

	c.mu.Lock()
	c.listeners = append(c.listeners, l)
	c.mu.Unlock()
	c.opts.Logger.Info("collector listening", "addr", local.String(), "transport", "udp", "receive_buffer", l.granted)
	if l.granted > 0 && l.granted < l.requested {
		c.opts.Logger.Warn("the kernel granted a smaller UDP receive buffer than asked for; bursts may be dropped. Raise net.core.rmem_max on the host",
			"addr", local.String(), "asked", l.requested, "granted", l.granted)
	}

	go func() {
		<-ctx.Done()
		_ = udp.Close()
	}()
	go func() {
		buf := make([]byte, 65535)
		oob := make([]byte, oobSize)
		for {
			n, oobn, _, src, err := udp.ReadMsgUDPAddrPort(buf, oob)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				c.opts.Logger.Warn("udp read", "addr", local.String(), "err", err)
				continue
			}
			l.datagrams.Add(1)
			if drops, ok := socketDrops(oob[:oobn]); ok {
				// The kernel reports its running total for the socket.
				l.kernelDrops.Store(uint64(drops))
			}
			c.HandleDatagram(src, local, buf[:n])
		}
	}()
	return nil
}

// HandleDatagram processes one datagram from src received on the collector socket local.
// The buffer may be reused as soon as it returns.
func (c *Collector) HandleDatagram(src, local netip.AddrPort, data []byte) {
	now := c.opts.Now()
	src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())

	if c.opts.Capture != nil {
		if err := c.opts.Capture.Write(now, src, local, data); err != nil && !errors.Is(err, capture.ErrStopped) {
			c.opts.Logger.Warn("debug capture stopped", "err", err)
		}
	}

	admission := c.opts.Gate.Admission(src.Addr())

	c.mu.Lock()
	exp, ok := c.exporterLocked(src.Addr(), admission, now)
	if !ok {
		c.mu.Unlock()
		return
	}
	c.admitLocked(exp, admission)
	exp.lastSeen = now
	exp.datagrams++
	exp.bytes += uint64(len(data))
	exp.lastSource = src
	if admission == AdmitIgnore {
		exp.ignoredDatagrams++
		c.mu.Unlock()
		return
	}

	// Debug counts a minute at a time, and only while Debug is on: turning it off drops
	// the window, so turning it on again never reports a stale one.
	var finished *debugWindow
	debug := c.opts.Logger.Enabled(context.Background(), slog.LevelDebug)
	if debug {
		finished = c.win.roll(now)
	} else {
		c.win = debugWindow{}
	}

	var records []ipfix.Record
	switch ipfix.PeekVersion(data) {
	case ipfix.Version, ipfix.VersionNetFlowV9, ipfix.VersionNetFlowV5:
		records = c.decodeLocked(exp, src, local, data, now)
		if admission == AdmitPending {
			// Templates are kept so approval decodes at once; the data isn't held.
			exp.pendingDropped += uint64(len(records))
			records = nil
		}
	default:
		exp.deviation(DevUnknownVersion, fmt.Sprintf("version %d", ipfix.PeekVersion(data)), now)
	}
	if len(records) > 0 {
		c.lastAccepted, c.lastAcceptedFrom = now, src.Addr()
	}
	if debug {
		c.win.add(src.Addr(), len(data), len(records))
	}
	c.mu.Unlock()
	if finished != nil {
		c.logWindow(finished)
	}

	if len(records) > 0 {
		c.opts.Sink.Records(src.Addr(), records)
	}
}

func (c *Collector) exporterLocked(addr netip.Addr, admission Admission, now time.Time) (*exporter, bool) {
	if exp, ok := c.exporters[addr]; ok {
		return exp, true
	}
	c.forgetIdleLocked(now)
	if len(c.exporters) >= c.opts.MaxExporters {
		c.overLimit++
		return nil, false
	}
	if admission == AdmitPending {
		pending := 0
		for _, e := range c.exporters {
			if e.admission == AdmitPending {
				pending++
			}
		}
		if pending >= c.opts.MaxPending {
			c.overPending++
			return nil, false
		}
	}
	// Token bucket for new sources: a flood of spoofed addresses can't create Exporters fast.
	rate := float64(c.opts.NewExportersPerMinute)
	c.newTokens = min(rate, c.newTokens+now.Sub(c.newRefill).Minutes()*rate)
	c.newRefill = now
	if c.newTokens < 1 {
		c.rateLimited++
		return nil, false
	}
	c.newTokens--
	exp := newExporter(addr, now)
	c.exporters[addr] = exp
	c.opts.Logger.Info("new exporter", "addr", addr.String())
	return exp, true
}

// unapprovedIdle is how long an Exporter that isn't approved may stay silent before the
// collector forgets it, so sources that stopped sending don't keep its slots. It comes
// back if it sends again.
const unapprovedIdle = 5 * time.Minute

func (c *Collector) forgetIdleLocked(now time.Time) {
	for a, e := range c.exporters {
		if e.admission != AdmitAccept && now.Sub(e.lastSeen) > unapprovedIdle {
			delete(c.exporters, a)
		}
	}
}

// Decided applies a changed decision about an Exporter at once, instead of at its next
// datagram. An Exporter that is pending again, because its entry was deleted, is
// forgotten, so it no longer holds a pending slot.
func (c *Collector) Decided(addr netip.Addr) {
	addr = addr.Unmap()
	admission := c.opts.Gate.Admission(addr)
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.exporters[addr]
	switch {
	case !ok:
	case admission == AdmitPending:
		delete(c.exporters, addr)
	default:
		c.admitLocked(exp, admission)
	}
}

// Anyone who can reach the collector port can make an Exporter that isn't approved, so
// those keep far less Template state than approved ones. A real Exporter that is
// waiting for approval still keeps the Templates it uses.
const (
	unapprovedMaxTemplates = 32
	unapprovedMaxSessions  = 2
)

// sessionLimits are what each of exp's sessions may keep, and how many sessions it may have.
func (c *Collector) sessionLimits(exp *exporter) (ipfix.Limits, int) {
	limits, sessions := c.opts.Limits, c.opts.MaxSessionsPerExporter
	if exp.admission != AdmitAccept {
		limits.MaxTemplates = min(limits.MaxTemplates, unapprovedMaxTemplates)
		sessions = min(sessions, unapprovedMaxSessions)
	}
	return limits, sessions
}

// admitLocked records exp's admission. An ignored Exporter keeps no Templates; otherwise
// its sessions keep what they hold under the limits of the new admission. On approval,
// the Template limit deviations counted under the smaller limits are cleared.
func (c *Collector) admitLocked(exp *exporter, a Admission) {
	if exp.admission == a {
		return
	}
	exp.admission = a
	if a == AdmitIgnore {
		clear(exp.sessions)
		return
	}
	if a == AdmitAccept {
		delete(exp.deviations, ipfix.DevTooManyTemplates)
	}
	limits, _ := c.sessionLimits(exp)
	for _, s := range exp.sessions {
		s.s.SetLimits(limits)
	}
}

// decodeLocked decodes an IPFIX message or NetFlow v9 or v5 packet, recovering from any panic so one bad packet
// can't stop collection.
func (c *Collector) decodeLocked(exp *exporter, src, local netip.AddrPort, data []byte, now time.Time) (records []ipfix.Record) {
	limits, maxSessions := c.sessionLimits(exp)
	sess := exp.session(sessionKey{remote: src, local: local}, now, limits, maxSessions)
	h := &decodeHandler{exp: exp, now: now, win: &c.win, counting: c.win.exporters != nil}

	defer func() {
		if r := recover(); r != nil {
			exp.deviation(DevDecoderPanic, fmt.Sprint(r), now)
			c.opts.Logger.Error("decoder panic", "exporter", exp.addr.String(), "panic", r, "stack", string(debug.Stack()))
			records = nil
		}
	}()

	if _, err := sess.s.Decode(data, now, h); err == nil {
		exp.messages++
	}
	exp.records += uint64(len(h.records))
	return h.records
}

type decodeHandler struct {
	exp *exporter
	now time.Time
	win *debugWindow
	// counting is set while a Debug window is open; Template events count into it only then.
	counting bool
	records  []ipfix.Record
}

func (h *decodeHandler) Template(od uint32, t *ipfix.Template, ev ipfix.TemplateEvent) {
	if h.counting {
		h.win.templates++
	}
	if ev == ipfix.TemplateRedefined {
		h.exp.templateRedefinitions++
		if h.counting {
			h.win.redefined++
		}
	}
}

func (h *decodeHandler) Records(recs []ipfix.Record) { h.records = append(h.records, recs...) }

func (h *decodeHandler) Deviation(d ipfix.Deviation, detail string) {
	h.exp.deviation(d, detail, h.now)
}

// Listeners returns the sockets the collector receives on.
func (c *Collector) Listeners() []ListenerStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ListenerStatus, len(c.listeners))
	for i, l := range c.listeners {
		out[i] = l.status()
	}
	return out
}

// Status is a snapshot for the Sources page.
type Status struct {
	Listeners []ListenerStatus `json:"listeners"`
	// Started is when the collector started; LastAccepted when records from an
	// approved Exporter last arrived (zero if none yet), and from which.
	Started          time.Time  `json:"started"`
	LastAccepted     *time.Time `json:"lastAccepted,omitempty"`
	LastAcceptedFrom string     `json:"lastAcceptedFrom,omitempty"`
	// DroppedOverExporterLimit counts datagrams from new sources ignored because the
	// Exporter limit was reached.
	DroppedOverExporterLimit uint64 `json:"droppedOverExporterLimit"`
	MaxExporters             int    `json:"maxExporters"`
	// DroppedOverPendingLimit counts datagrams from new sources ignored because the
	// Pending Exporter limit was reached.
	DroppedOverPendingLimit uint64 `json:"droppedOverPendingLimit"`
	MaxPending              int    `json:"maxPending"`
	// DroppedNewExporterRate counts datagrams from new sources ignored by the rate limit.
	DroppedNewExporterRate uint64           `json:"droppedNewExporterRate"`
	Exporters              []ExporterStatus `json:"exporters"`
}

// Status returns the current state of every Exporter, ordered by address, with the
// Templates each lists.
func (c *Collector) Status() Status { return c.status(true) }

// Summary is Status without the Templates' contents: each Exporter's TemplateCount is
// set and its Templates list is empty.
func (c *Collector) Summary() Status { return c.status(false) }

func (c *Collector) status(withTemplates bool) Status {
	c.mu.Lock()
	now := c.opts.Now()
	c.forgetIdleLocked(now)
	st := Status{
		Listeners:                make([]ListenerStatus, len(c.listeners)),
		Started:                  c.started,
		DroppedOverExporterLimit: c.overLimit,
		MaxExporters:             c.opts.MaxExporters,
		DroppedOverPendingLimit:  c.overPending,
		MaxPending:               c.opts.MaxPending,
		DroppedNewExporterRate:   c.rateLimited,
		Exporters:                make([]ExporterStatus, 0, len(c.exporters)),
	}
	for i, l := range c.listeners {
		st.Listeners[i] = l.status()
	}
	if !c.lastAccepted.IsZero() {
		t := c.lastAccepted
		st.LastAccepted, st.LastAcceptedFrom = &t, c.lastAcceptedFrom.String()
	}
	templates := make([][]ipfix.TemplateInfo, 0, len(c.exporters))
	for _, exp := range c.exporters {
		es, ts := exp.status(now, withTemplates)
		st.Exporters = append(st.Exporters, es)
		templates = append(templates, ts)
	}
	c.mu.Unlock()

	// Formatting Templates is the slow part, so it happens after the lock is released.
	if withTemplates {
		for i := range st.Exporters {
			listTemplates(&st.Exporters[i], templates[i])
		}
	}
	sort.Slice(st.Exporters, func(i, j int) bool { return st.Exporters[i].Address < st.Exporters[j].Address })
	return st
}

// Quiet says whether approved Exporters exist but no Flows arrived for warnAfter, counting
// from start-up when none arrived since, and returns the time it counts from. It is false
// when warnAfter is 0, which turns the check off.
func (s Status) Quiet(now time.Time, warnAfter time.Duration) (since time.Time, quiet bool) {
	approved := 0
	for _, e := range s.Exporters {
		if e.Approval == "approved" {
			approved++
		}
	}
	since = s.Started
	if s.LastAccepted != nil {
		since = *s.LastAccepted
	}
	return since, warnAfter > 0 && approved > 0 && now.Sub(since) > warnAfter
}
