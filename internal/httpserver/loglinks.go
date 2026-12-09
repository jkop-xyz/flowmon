package httpserver

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/oui"
)

// logLinkTTL is how long a Device lookup for the log routes is reused. A Device's
// addresses and names change over hours, and Live tail asks for every batch of lines.
const logLinkTTL = 30 * time.Second

// logDeviceJSON is the Device a Log Line came from.
type logDeviceJSON struct {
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

// logLinks joins Log Lines to the network (#220): the Device a line came from and the
// addresses it names. A Device is matched the way Flows are: the Flow Store keeps the
// addresses each Device used, which is what DevicesAt reads. It also turns a Device or
// an address into the Origin a Filter takes.
//
// It adds nothing a caller of the log routes couldn't read: every route that uses it
// needs logs:read, and Flowmon's own lines never get a Device or addresses.
type logLinks struct {
	opts Options

	mu     sync.Mutex
	loaded time.Time
	// names maps a lower-case Device name to its MAC; labels a MAC to its name.
	names   map[string]flow.MAC
	labels  map[flow.MAC]string
	merged  map[flow.MAC]flow.MAC
	senders map[string]senderDevice
}

type senderDevice struct {
	mac flow.MAC
	ok  bool
	at  time.Time
}

func newLogLinks(opts Options) *logLinks { return &logLinks{opts: opts} }

// refreshLocked reloads Device names and merges when they are older than logLinkTTL.
func (l *logLinks) refreshLocked(ctx context.Context) {
	now := l.opts.Now()
	if l.names != nil && now.Sub(l.loaded) < logLinkTTL {
		return
	}
	l.loaded = now
	l.names, l.labels, l.merged, l.senders = map[string]flow.MAC{}, map[flow.MAC]string{}, map[flow.MAC]flow.MAC{}, map[string]senderDevice{}
	if st := l.opts.AppStore; st != nil && st.Health().Available {
		if s := st.Get(); s != nil {
			if got, err := s.DeviceLabels(ctx); err != nil {
				l.opts.Logger.Warn("device labels for log lines", "err", err)
			} else {
				for k, name := range got {
					if m, err := flow.ParseMAC(strings.ToLower(k)); err == nil && name != "" {
						l.labels[m] = name
					}
				}
			}
		}
	}
	// Equal names keep the lowest MAC, so a line's Device doesn't change between reloads.
	for m, name := range l.labels {
		k := strings.ToLower(name)
		if prev, ok := l.names[k]; !ok || strings.Compare(m.String(), prev.String()) < 0 {
			l.names[k] = m
		}
	}
	if l.opts.Devices != nil {
		if ms, err := l.opts.Devices.DeviceMerges(ctx); err != nil {
			l.opts.Logger.Warn("device merges for log lines", "err", err)
		} else {
			for _, m := range ms {
				l.merged[m.MAC] = m.Into
			}
		}
	}
}

// canonical is the Device a MAC counts as, once merges are applied.
func (l *logLinks) canonical(m flow.MAC) flow.MAC {
	for range 8 {
		into, ok := l.merged[m]
		if !ok {
			return m
		}
		m = into
	}
	return m
}

// deviceAt is the Device that most recently used addr. Router hops are never Devices.
func (l *logLinks) deviceAt(ctx context.Context, addr netip.Addr) (flow.MAC, bool) {
	if l.opts.Devices == nil {
		return flow.MAC{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refreshLocked(ctx)
	key := addr.Unmap().String()
	if s, ok := l.senders[key]; ok {
		return s.mac, s.ok
	}
	var out senderDevice
	if at, err := l.opts.Devices.DevicesAt(ctx, addr); err != nil {
		l.opts.Logger.Warn("devices for log lines", "err", err)
		return flow.MAC{}, false // not cached: the next batch asks again
	} else {
		for _, d := range at {
			if router, err := l.opts.Devices.IsRouterMAC(ctx, d.MAC); err == nil && !router {
				out = senderDevice{mac: l.canonical(d.MAC), ok: true}
				break
			}
		}
	}
	l.senders[key] = out
	return out.mac, out.ok
}

// deviceOf is the Device a line came from: the one at its sender address, else the one
// named like its host.
func (l *logLinks) deviceOf(ctx context.Context, ln logstore.LogLine) (flow.MAC, bool) {
	if a, err := netip.ParseAddr(ln.Sender); err == nil {
		if m, ok := l.deviceAt(ctx, a); ok {
			return m, true
		}
	}
	if ln.Host == "" {
		return flow.MAC{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refreshLocked(ctx)
	m, ok := l.names[strings.ToLower(ln.Host)]
	if ok {
		m = l.canonical(m)
	}
	return m, ok
}

func (l *logLinks) describe(m flow.MAC) *logDeviceJSON {
	l.mu.Lock()
	label := l.labels[m]
	l.mu.Unlock()
	return &logDeviceJSON{MAC: m.String(), Label: label, Vendor: oui.Vendor(net.HardwareAddr(m[:]))}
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

// lines is logLinesJSON with each line's Device and addresses. Flowmon's own lines get
// neither.
func (l *logLinks) lines(ctx context.Context, ls []logstore.LogLine) []logLineJSON {
	out := logLinesJSON(ls)
	for i, ln := range ls {
		if ln.Source == logstore.FlowmonSource {
			continue
		}
		if m, ok := l.deviceOf(ctx, ln); ok {
			out[i].Device = l.describe(m)
		}
		out[i].IPs = l.ipsOf(ln)
	}
	return out
}

// originOf is the Origin of a Device: every address it and the Devices merged into it
// used, and its name.
func (l *logLinks) originOf(ctx context.Context, m flow.MAC) (logstore.Origin, error) {
	var o logstore.Origin
	if l.opts.Devices == nil {
		return o, badQuery("devices aren't available")
	}
	addrs, err := l.opts.Devices.DeviceAddressesOf(ctx, m)
	if err != nil {
		return o, err
	}
	for _, a := range addrs {
		o.Senders = append(o.Senders, a.Address.String())
	}
	l.mu.Lock()
	l.refreshLocked(ctx)
	if name := l.labels[m]; name != "" {
		o.Hosts = append(o.Hosts, name)
	}
	l.mu.Unlock()
	return o, nil
}

// apply adds the filters that need the Flow Store: device (a MAC) and address (an
// address, widened to its Device when it has one).
func (l *logLinks) apply(ctx context.Context, q *logQuery, v map[string][]string) error {
	device, address := first(v["device"]), first(v["address"])
	if device == "" && address == "" {
		return nil
	}
	if l == nil {
		return badQuery("device and address aren't filters here")
	}
	var o logstore.Origin
	if device != "" {
		m, err := flow.ParseMAC(strings.ToLower(device))
		if err != nil || m.IsZero() {
			return badQuery("device must be a MAC address such as aa:bb:cc:dd:ee:ff")
		}
		if o, err = l.originOf(ctx, m); err != nil {
			return err
		}
	}
	if address != "" {
		a, err := netip.ParseAddr(address)
		if err != nil || a.Zone() != "" {
			return badQuery("address must be an IP address")
		}
		o.Senders = append(o.Senders, a.Unmap().String())
		if m, ok := l.deviceAt(ctx, a); ok {
			more, err := l.originOf(ctx, m)
			if err != nil {
				return err
			}
			o.Senders, o.Hosts = append(o.Senders, more.Senders...), append(o.Hosts, more.Hosts...)
		}
	}
	slices.Sort(o.Senders)
	o.Senders, o.Hosts = slices.Compact(o.Senders), slices.Compact(o.Hosts)
	q.f.Origin = o
	return q.f.Validate()
}

func first(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return strings.TrimSpace(vals[0])
}

// logCountJSON is how many lines match a query.
type logCountJSON struct {
	Count    int64    `json:"count"`
	CutShort []string `json:"cutShort"`
}

// registerLogCount serves GET {prefix}/count: how many lines match, for the "Log lines"
// count on a Remote IP page and the Flow detail. It takes the same query as the search,
// so Flowmon's own lines stay out for anyone without system:logs.
func registerLogCount(rt *router, lr logRoutes, lim LogSearchLimits, opts Options) {
	rt.handle(lr.perm, "GET "+lr.prefix+"/count", func(w http.ResponseWriter, r *http.Request) {
		q, ok := logQueryOf(w, r, lr.links)
		if !ok {
			return
		}
		searched := capRegexRange(&q.f, opts.Now(), lim.RegexMaxRange)
		ctx, cancel := context.WithTimeout(r.Context(), lim.Timeout)
		defer cancel()
		fs, err := lr.src.facets(ctx, q.f, maxFacetLimit)
		if logEngineError(w, opts, "log count", err) {
			return
		}
		// Every line has a Data Source, so the sources add up to every matching line. The
		// list ignores the filter on sources, so a source filter is applied here.
		var n int64
		for _, s := range fs.Sources {
			if len(q.f.Sources) == 0 || slices.Contains(q.f.Sources, s.Value) {
				n += s.Count
			}
		}
		writeJSON(w, http.StatusOK, logCountJSON{Count: n, CutShort: cutShortList(fs.Incomplete, searched)})
	})
}
