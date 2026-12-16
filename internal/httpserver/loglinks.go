package httpserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/oui"
)

const (
	// logLinkTTL is how long the Device snapshot for the log routes is reused.
	logLinkTTL = 30 * time.Second
	// logLinkRetry is how soon a failed reload is tried again.
	logLinkRetry = 5 * time.Second
	// logLinkLoadTimeout bounds a reload, which runs apart from the request that asked.
	logLinkLoadTimeout = 10 * time.Second
	// logMatchSlack is how far either side of the span Flows saw a Device at an address a
	// log line still counts as from it: Flows are exported after the fact, so a line can
	// be newer than the last Flow seen.
	logMatchSlack = 10 * time.Minute
	// deviceNameMaxAge is how long after a Device last held an address that address still
	// shows the Device's name: past it the address has most likely passed on, and a name
	// would claim a holder nobody has seen in a week.
	deviceNameMaxAge = 7 * 24 * time.Hour
	// cutShortDeviceAddresses says a Device filter used only the newest addresses.
	cutShortDeviceAddresses = "deviceAddresses"
)

// errLogForbidden is a filter the caller may not use.
var errLogForbidden = errors.New("forbidden")

// errLogLookup is a Device lookup that failed; the cause is logged, not sent.
var errLogLookup = errors.New("looking up Devices failed")

// deviceRefJSON is a Device as a Log Line or a Host Name refers to it.
type deviceRefJSON struct {
	MAC    string `json:"mac"`
	Label  string `json:"label,omitempty"`
	Vendor string `json:"vendor,omitempty"`
}

// logIPJSON is an address a line names, with the field it is in ("sender" for the
// address the line came from).
type logIPJSON struct {
	Field   string `json:"field"`
	Address string `json:"address"`
	// Local says the address is in the Local Networks: it has a Local Host page, not a
	// Remote IP page.
	Local bool `json:"local"`
}

// linkSnapshot is what the Flow Store knows about Devices, read once and reused.
type linkSnapshot struct {
	labels  map[flow.MAC]string
	merged  map[flow.MAC]flow.MAC
	routers map[flow.MAC]bool
	byAddr  map[netip.Addr][]flowstore.DeviceAddress
	all     []flowstore.DeviceAddress
	// names maps a lower-case Device name to its Device. A name two Devices share is not in it.
	names map[string]flow.MAC
}

func (s *linkSnapshot) canonical(m flow.MAC) flow.MAC {
	for range 8 {
		into, ok := s.merged[m]
		if !ok {
			return m
		}
		m = into
	}
	return m
}

// spanTouches says whether a Device's span at an address reaches [from, to], with the
// slack; a zero bound is open.
func spanTouches(a flowstore.DeviceAddress, from, to time.Time) bool {
	return (to.IsZero() || !a.FirstSeen.Add(-logMatchSlack).After(to)) && (from.IsZero() || !a.LastSeen.Add(logMatchSlack).Before(from))
}

// deviceAt is the Device that held addr at the time: of those whose span, with slack,
// holds it, the one that started last (DHCP gives an address to the next Device).
func (s *linkSnapshot) deviceAt(addr netip.Addr, at time.Time) (flow.MAC, bool) {
	var best flowstore.DeviceAddress
	found := false
	for _, a := range s.byAddr[addr.Unmap()] {
		if s.routers[a.MAC] || !spanTouches(a, at, at) {
			continue
		}
		if !found || a.FirstSeen.After(best.FirstSeen) {
			best, found = a, true
		}
	}
	return s.canonical(best.MAC), found
}

// lastDeviceAt is the Device that held addr most recently, if that was within
// deviceNameMaxAge of now: the name an address has in a list that spans a time range.
func (s *linkSnapshot) lastDeviceAt(addr netip.Addr, now time.Time) (flow.MAC, bool) {
	var best flowstore.DeviceAddress
	found := false
	for _, a := range s.byAddr[addr.Unmap()] {
		if s.routers[a.MAC] || a.LastSeen.Before(now.Add(-deviceNameMaxAge)) {
			continue
		}
		if !found || a.LastSeen.After(best.LastSeen) || (a.LastSeen.Equal(best.LastSeen) && a.FirstSeen.After(best.FirstSeen)) {
			best, found = a, true
		}
	}
	return s.canonical(best.MAC), found
}

// deviceRef is m as a Log Line or a Host Name refers to it.
func (s *linkSnapshot) deviceRef(m flow.MAC) *deviceRefJSON {
	return &deviceRefJSON{MAC: m.String(), Label: s.labels[m], Vendor: oui.Vendor(net.HardwareAddr(m[:]))}
}

// logLinks joins Log Lines to the network (#220): the Device a line came from and the
// addresses it names. A Device is matched the way Flows are: the Flow Store keeps the
// addresses each Device used and when, and a line belongs to the Device that held its
// sender address at its time, else to the Device named like its host (never for a
// sender that is a trusted proxy, which stands for many senders). It also turns a
// Device or an address into the Origin a Filter takes, and names the Device behind an
// address for Host Names (#312).
//
// A Device or its addresses reach the caller only when it holds read, the permission the
// Devices pages need; the log routes also need logs:read.
type logLinks struct {
	opts Options

	mu       sync.Mutex
	snap     *linkSnapshot
	loadedAt time.Time
	failedAt time.Time
	// reloading is non-nil while a reload runs, and closed when it ends.
	reloading chan struct{}
}

func newLogLinks(opts Options) *logLinks {
	return &logLinks{opts: opts}
}

// snapshot is the current Device snapshot, or nil when there is none. Once there is one,
// a stale one is served as it is while a single reload runs in the background, so no
// request waits on a reload; only the first load is waited for, and ctx ends that wait.
// The reload runs apart from ctx, so a cancelled request never leaves a half-loaded one.
func (l *logLinks) snapshot(ctx context.Context) *linkSnapshot {
	if l.opts.Devices == nil {
		return nil
	}
	l.mu.Lock()
	now := l.opts.Now()
	snap := l.snap
	stale := snap == nil || now.Sub(l.loadedAt) >= logLinkTTL
	retry := !l.failedAt.IsZero() && now.Sub(l.failedAt) < logLinkRetry
	if !stale || retry {
		l.mu.Unlock()
		return snap
	}
	done := l.reloading
	if done == nil {
		done = make(chan struct{})
		l.reloading = done
		go l.reload(done)
	}
	l.mu.Unlock()
	if snap != nil {
		return snap
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snap
}

// reload loads the snapshot and closes done when it is stored.
func (l *logLinks) reload(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), logLinkLoadTimeout)
	defer cancel()
	next, err := l.load(ctx)
	l.mu.Lock()
	defer close(done)
	defer l.mu.Unlock()
	l.reloading = nil
	if err != nil {
		l.opts.Logger.Warn("loading Devices for log lines", "err", err)
		l.failedAt = l.opts.Now() // the old snapshot, if any, is better than none
		return
	}
	l.snap, l.loadedAt, l.failedAt = next, l.opts.Now(), time.Time{}
}

func (l *logLinks) load(ctx context.Context) (*linkSnapshot, error) {
	ds := l.opts.Devices
	s := &linkSnapshot{labels: map[flow.MAC]string{}, merged: map[flow.MAC]flow.MAC{}, routers: map[flow.MAC]bool{},
		byAddr: map[netip.Addr][]flowstore.DeviceAddress{}, names: map[string]flow.MAC{}}
	var err error
	if s.all, err = ds.DeviceAddresses(ctx); err != nil {
		return nil, err
	}
	merges, err := ds.DeviceMerges(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range merges {
		s.merged[m.MAC] = m.Into
	}
	routers, err := ds.RouterMACs(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range routers {
		s.routers[r.MAC] = true
	}
	for _, a := range s.all {
		s.byAddr[a.Address.Unmap()] = append(s.byAddr[a.Address.Unmap()], a)
	}
	if st := l.opts.AppStore; st != nil && st.Health().Available {
		if app := st.Get(); app != nil {
			got, err := app.DeviceLabels(ctx)
			if err != nil {
				return nil, err
			}
			for k, name := range got {
				if m, err := flow.ParseMAC(strings.ToLower(k)); err == nil && name != "" {
					s.labels[m] = name
				}
			}
		}
	}
	shared := map[string]bool{}
	for m, name := range s.labels {
		k, c := strings.ToLower(name), s.canonical(m)
		if prev, ok := s.names[k]; ok && prev != c {
			shared[k] = true
		}
		s.names[k] = c
	}
	for k := range shared {
		delete(s.names, k)
	}
	return s, nil
}

// proxy says whether addr is a trusted proxy: it stands for every client behind it, so
// it names no Device. (The receivers record the proxy's address as the sender.)
func (l *logLinks) proxy(addr netip.Addr) bool {
	return l.opts.Auth != nil && l.opts.Auth.Proxies().Trusts(addr)
}

// deviceOf is the Device a line came from: the one that held its sender address then,
// else, for a sender no Device held, the one named like its host.
func (l *logLinks) deviceOf(s *linkSnapshot, ln logstore.LogLine) (flow.MAC, bool) {
	if a, err := netip.ParseAddr(ln.Sender); err == nil {
		if l.proxy(a) {
			return flow.MAC{}, false
		}
		if m, ok := s.deviceAt(a, ln.Time); ok {
			return m, true
		}
	}
	if ln.Host == "" {
		return flow.MAC{}, false
	}
	m, ok := s.names[strings.ToLower(ln.Host)]
	return m, ok
}

// isLocal says whether addr is in the Local Networks.
func (l *logLinks) isLocal(addr netip.Addr) bool {
	addr = addr.Unmap()
	if l.opts.Settings != nil {
		return slices.ContainsFunc(l.opts.Settings.Current().LocalNetworks, func(p netip.Prefix) bool { return p.Contains(addr) })
	}
	return addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast()
}

// ipsOf lists the addresses a line names: where it came from, and each IPFields field
// that holds one.
func (l *logLinks) ipsOf(ln logstore.LogLine) []logIPJSON {
	var out []logIPJSON
	add := func(field, s string) {
		if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" && a.String() == s {
			out = append(out, logIPJSON{Field: field, Address: s, Local: l.isLocal(a)})
		}
	}
	add("sender", ln.Sender)
	for _, name := range logstore.IPFields {
		add(name, ln.Fields[name])
	}
	return out
}

// lines is logLinesJSON with each line's addresses and, for a caller who holds read,
// its Device. Flowmon's own lines get neither.
func (l *logLinks) lines(ctx context.Context, ls []logstore.LogLine) []logLineJSON {
	out := logLinesJSON(ls)
	p, _ := auth.PrincipalFrom(ctx)
	var snap *linkSnapshot
	if p.Can(auth.Read) {
		snap = l.snapshot(ctx)
	}
	for i, ln := range ls {
		if ln.Source == logstore.FlowmonSource {
			continue
		}
		out[i].IPs = l.ipsOf(ln)
		if snap == nil {
			continue
		}
		if m, ok := l.deviceOf(snap, ln); ok {
			out[i].Device = snap.deviceRef(m)
		}
	}
	return out
}

// originOf is the Origin of a Device over [from, to]: the addresses it and the Devices
// merged into it held then (the newest MaxOriginSenders), and its name and those of its
// merged MACs. A host name only counts for a sender no other Device held then (the
// newest MaxOriginExcept of those). cut says when a limit applied.
func (l *logLinks) originOf(s *linkSnapshot, m flow.MAC, from, to time.Time) (o logstore.Origin, cut []string) {
	var mine, others []flowstore.DeviceAddress
	for _, a := range s.all {
		if s.routers[a.MAC] || !spanTouches(a, from, to) {
			continue
		}
		if s.canonical(a.MAC) == m {
			mine = append(mine, a)
		} else {
			others = append(others, a)
		}
	}
	newest := func(as []flowstore.DeviceAddress, max int) (out []string, cut bool) {
		slices.SortFunc(as, func(a, b flowstore.DeviceAddress) int { return b.LastSeen.Compare(a.LastSeen) })
		seen := map[string]bool{}
		for _, a := range as {
			k := a.Address.Unmap().String()
			if seen[k] || (a.Address.IsValid() && l.proxy(a.Address)) {
				continue
			}
			if len(out) == max {
				return out, true
			}
			seen[k] = true
			out = append(out, k)
		}
		return out, false
	}
	var c1, c2 bool
	o.Senders, c1 = newest(mine, logstore.MaxOriginSenders)
	for k, c := range s.names {
		if c == m {
			o.Hosts = append(o.Hosts, k)
		}
	}
	slices.Sort(o.Hosts)
	if len(o.Hosts) > 0 {
		o.HostsExceptSenders, c2 = newest(others, logstore.MaxOriginExcept)
	}
	if c1 || c2 {
		cut = []string{cutShortDeviceAddresses}
	}
	return o, cut
}

// deviceAtWindow is the Device that held addr during [from, to]: of those whose span
// touches it, the one seen last.
func (s *linkSnapshot) deviceAtWindow(addr netip.Addr, from, to time.Time) (flow.MAC, bool) {
	var best flowstore.DeviceAddress
	found := false
	for _, a := range s.byAddr[addr.Unmap()] {
		if s.routers[a.MAC] || !spanTouches(a, from, to) {
			continue
		}
		if !found || a.LastSeen.After(best.LastSeen) {
			best, found = a, true
		}
	}
	return s.canonical(best.MAC), found
}

func first(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return strings.TrimSpace(vals[0])
}

// intersect keeps what both Origins keep. Host names are dropped from it: an address
// holds no host name.
func intersect(a, b logstore.Origin) logstore.Origin {
	out := logstore.Origin{None: true}
	if !a.None && !b.None {
		var senders []string
		for _, s := range a.Senders {
			if slices.Contains(b.Senders, s) {
				senders = append(senders, s)
			}
		}
		if len(senders) > 0 {
			out = logstore.Origin{Senders: senders}
		}
	}
	return out
}

// apply adds the filters that need the Flow Store: device (a MAC) and address (an
// address, widened to the Device that held it in the query's time range). Both given,
// a line must satisfy both. They are for callers who hold read.
func (l *logLinks) apply(ctx context.Context, q *logQuery, v map[string][]string) error {
	device, address := first(v["device"]), first(v["address"])
	if device == "" && address == "" {
		return nil
	}
	if l == nil {
		return badQuery("device and address aren't filters here")
	}
	if p, _ := auth.PrincipalFrom(ctx); !p.Can(auth.Read) {
		return errLogForbidden
	}
	var m flow.MAC
	var addr netip.Addr
	if device != "" {
		var err error
		if m, err = flow.ParseMAC(strings.ToLower(device)); err != nil || m.IsZero() {
			return badQuery("device must be a MAC address such as aa:bb:cc:dd:ee:ff")
		}
	}
	if address != "" {
		var err error
		if addr, err = netip.ParseAddr(address); err != nil || addr.Zone() != "" {
			return badQuery("address must be an IP address")
		}
		addr = addr.Unmap()
	}
	snap := l.snapshot(ctx)
	if snap == nil {
		if l.opts.Devices == nil && device == "" {
			q.f.Origin = logstore.Origin{Senders: []string{addr.String()}}
			return q.f.Validate()
		}
		return errLogLookup
	}
	f := &q.f
	var o logstore.Origin
	switch {
	case device != "" && address != "":
		d, cut := l.originOf(snap, snap.canonical(m), f.From, f.To)
		q.cut = append(q.cut, cut...)
		o = intersect(d, logstore.Origin{Senders: []string{addr.String()}})
	case device != "":
		var cut []string
		o, cut = l.originOf(snap, snap.canonical(m), f.From, f.To)
		q.cut = append(q.cut, cut...)
	default:
		o = logstore.Origin{Senders: []string{addr.String()}}
		if d, ok := snap.deviceAtWindow(addr, f.From, f.To); ok {
			more, cut := l.originOf(snap, d, f.From, f.To)
			q.cut = append(q.cut, cut...)
			o.Senders = append(o.Senders, more.Senders...)
			o.Hosts, o.HostsExceptSenders = more.Hosts, more.HostsExceptSenders
			slices.Sort(o.Senders)
			o.Senders = slices.Compact(o.Senders)
			if len(o.Senders) > logstore.MaxOriginSenders {
				o.Senders = o.Senders[:logstore.MaxOriginSenders]
				q.cut = append(q.cut, cutShortDeviceAddresses)
			}
		}
	}
	if o.IsZero() {
		o = logstore.Origin{None: true} // a Device with no address in the range keeps no line
	}
	f.Origin = o
	return f.Validate()
}

// logCountJSON is how many lines match, or at least that many when cutShort says so.
type logCountJSON struct {
	Count    int64    `json:"count"`
	CutShort []string `json:"cutShort"`
}

// registerLogCount serves GET {prefix}/count: how many lines match, for the "Log lines"
// count on a Remote IP page and the Flow detail. It takes the same filters as the search,
// so Flowmon's own lines stay out for anyone without system:logs. It counts day by day,
// newest first, with one count(*) per day, and when the time limit hits it answers what
// it has counted with cutShort "timeout" (the range is not capped). Only the Logs route
// has it.
func registerLogCount(rt *router, lr logRoutes, lim LogSearchLimits, opts Options) {
	rt.handle(lr.perm, "GET "+lr.prefix+"/count", func(w http.ResponseWriter, r *http.Request) {
		q, ok := logQueryOf(w, r, lr.links)
		if !ok {
			return
		}
		searched := capRegexRange(&q.f, opts.Now(), lim.RegexMaxRange)
		ctx, cancel := context.WithTimeout(r.Context(), lim.Timeout)
		defer cancel()
		eng := opts.LogStore.Engine
		days, err := eng.Days(ctx)
		if logEngineError(w, opts, "log count", err) {
			return
		}
		var n int64
		cut := false
		for i := len(days) - 1; i >= 0; i-- {
			start, end := days[i], days[i].Add(24*time.Hour)
			if (!q.f.To.IsZero() && !start.Before(q.f.To)) || !end.After(q.f.From) {
				continue
			}
			f := q.f
			f.From, f.To = start, end
			if !q.f.From.IsZero() && q.f.From.After(start) {
				f.From = q.f.From
			}
			if !q.f.To.IsZero() && q.f.To.Before(end) {
				f.To = q.f.To
			}
			b, err := eng.Count(ctx, f, 0)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				cut = true
				break
			}
			if logEngineError(w, opts, "log count", err) {
				return
			}
			for _, x := range b {
				n += x.Count
			}
		}
		writeJSON(w, http.StatusOK, logCountJSON{Count: n, CutShort: append(cutShortList(cut, searched), q.cut...)})
	})
}
