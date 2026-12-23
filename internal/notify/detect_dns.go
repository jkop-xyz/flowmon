package notify

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// DNSBypassDetector reports a Local Host that sends DNS to a server that isn't a DNS Data
// Source (AdGuard Home) or an Exporter, which is what the Devices page marks as bypassing.
//
// A bypass is one Local Host's, about its Device or else its address, and goes on until it
// stops for Remind. An Event tells when it begins and when it reaches servers it hadn't.
// While it goes on, one more Event a day is recorded but not sent, so that Activity shows
// the bypass on every day it went on.
type DNSBypassDetector struct {
	State StateStore
	Emit  Emitter
	// Enabled says whether the Rule is on. While it is off the detector forgets what it
	// saw, so switching it on reports the bypasses that go on then.
	Enabled func(ctx context.Context) (bool, error)
	// Uses lists which Local Hosts sent DNS to which servers in [from, to).
	Uses func(ctx context.Context, from, to time.Time) ([]flowdata.DNSUse, error)
	// Sources returns where DNS is meant to go: the DNS Data Sources' addresses. With
	// none there is nothing to bypass. While settled is false some may be missing, and
	// nothing is reported: DNS to an unknown server may be DNS to AdGuard Home.
	Sources    func() (addrs map[netip.Addr]bool, settled bool)
	IsExporter func(netip.Addr) bool
	Name       DeviceNamer
	// Lookback is how far each check looks; zero uses DefaultBypassLookback.
	Lookback time.Duration
	// Remind is how long a Local Host must stop using a server before using it again is
	// reported again; zero uses DefaultBypassRemind.
	Remind time.Duration
	// Location is the time zone whose days the daily Events are for; nil uses time.Local.
	Location *time.Location
}

// Defaults of DNSBypassDetector.
const (
	DefaultBypassLookback = 15 * time.Minute
	DefaultBypassRemind   = 24 * time.Hour
	bypassStatePrefix     = "bypass:"
	// maxBypassServers is how many servers of one bypass are told apart. A host that uses
	// more, such as one that resolves names itself, gets no Event for each further one.
	maxBypassServers = 100
)

// ReasonOngoing holds the daily Event of a bypass that was reported before.
const ReasonOngoing = "ongoing"

// bypass is what is kept of one Local Host's bypass, as JSON under bypassStatePrefix and
// the subject.
type bypass struct {
	// Since is when it began; zero when that isn't known.
	Since time.Time `json:"since,omitzero"`
	// Last is the last DNS seen, and Day the day of the last Event that covers a whole day.
	Last    time.Time                    `json:"last"`
	Day     string                       `json:"day,omitempty"`
	Servers map[netip.Addr]*bypassServer `json:"servers"`
	// More is set when servers past maxBypassServers were used since the last Event.
	More bool `json:"more,omitempty"`
	// Unsent are Events that are decided but may not have reached the Engine. They are saved
	// with the rest before they are emitted, so a crash neither loses nor repeats one.
	Unsent []bypassEvent `json:"unsent,omitempty"`
}

type bypassServer struct {
	Last time.Time `json:"last"`
	// Named is the last use an Event has told of.
	Named time.Time `json:"named"`
	// TLS is set while only DNS over TLS was seen.
	TLS bool `json:"tls,omitempty"`
}

type bypassEvent struct {
	ID   string        `json:"id"`
	Time time.Time     `json:"time"`
	Data DNSBypassData `json:"data"`
}

// bypassUse is a Local Host's DNS to one server in the look back.
type bypassUse struct {
	server netip.Addr
	last   time.Time
	flows  int
	tls    bool
}

// Check emits an Event for each bypass that began, reached new servers or went on into
// another day since the last check.
func (d *DNSBypassDetector) Check(ctx context.Context, now time.Time) error {
	on, err := d.Enabled(ctx)
	if err != nil {
		return err
	}
	stored, err := d.State.NotificationState(ctx, bypassStatePrefix)
	if err != nil {
		return err
	}
	if !on {
		if len(stored) == 0 {
			return nil
		}
		for key := range stored {
			stored[key] = ""
		}
		return d.State.SetNotificationState(ctx, stored)
	}
	meant, settled := d.Sources()
	if !settled || len(meant) == 0 {
		return nil
	}
	lookback, remind := cmp.Or(d.Lookback, DefaultBypassLookback), cmp.Or(d.Remind, DefaultBypassRemind)
	uses, err := d.Uses(ctx, now.Add(-lookback), now.Add(time.Minute))
	if err != nil {
		return err
	}
	state, set, err := loadBypasses(stored, now, remind)
	if err != nil {
		return err
	}
	// What a crash or a failed write left unsent goes first.
	errs := []error{d.flush(ctx, state)}

	devices := map[string]flow.MAC{}
	bySubject := map[string][]bypassUse{}
	for _, u := range uses {
		if d.isMeant(meant, u.Server) || d.isMeant(meant, u.Host) {
			continue // DNS where it belongs, or AdGuard Home's or a router's own lookups
		}
		subject := u.MAC.String()
		if u.MAC.IsZero() {
			if !u.Host.IsValid() {
				continue
			}
			subject = u.Host.String()
		}
		devices[subject] = u.MAC
		bySubject[subject] = addBypassUse(bySubject[subject], u, now)
	}
	for _, subject := range slices.Sorted(maps.Keys(bySubject)) {
		b := state[subject]
		if b == nil {
			b = &bypass{}
			state[subject] = b
		}
		who := DNSBypassData{Device: DeviceRef{Name: subject}, Host: subject}
		if mac := devices[subject]; !mac.IsZero() {
			who = DNSBypassData{Device: d.Name(ctx, mac)}
		}
		b.see(subject, who, bySubject[subject], remind, d.location())
		if err := putBypass(set, subject, b); err != nil {
			return err
		}
	}
	for subject, b := range state {
		if now.Sub(b.Last) > remind+lookback && len(b.Unsent) == 0 {
			set[bypassStatePrefix+subject] = ""
		}
	}
	if len(set) > 0 {
		if err := d.State.SetNotificationState(ctx, set); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	return errors.Join(append(errs, d.flush(ctx, state))...)
}

func (d *DNSBypassDetector) isMeant(meant map[netip.Addr]bool, a netip.Addr) bool {
	return meant[a] || d.IsExporter != nil && d.IsExporter(a)
}

func (d *DNSBypassDetector) location() *time.Location { return cmp.Or(d.Location, time.Local) }

// flush emits the Events that are saved but not known to have reached the Engine, and saves
// that they have. The Engine drops an Event whose id it has already.
func (d *DNSBypassDetector) flush(ctx context.Context, state map[string]*bypass) error {
	var errs []error
	set := map[string]string{}
	for _, subject := range slices.Sorted(maps.Keys(state)) {
		b := state[subject]
		if len(b.Unsent) == 0 {
			continue
		}
		for len(b.Unsent) > 0 {
			e := b.Unsent[0]
			ev := Event{ID: e.ID, Rule: string(TemplateDNSBypass), Kind: KindDNSBypass, Subject: subject, Time: e.Time, Data: e.Data}
			if e.Data.Ongoing {
				ev.Hold = ReasonOngoing
			}
			if a, err := netip.ParseAddr(subject); err == nil && a.Is6() {
				// Hosts change their IPv6 address, daily with privacy extensions, and without a
				// MAC nothing says that it is the same host.
				ev.Network, _ = a.Prefix(64)
			}
			if err := d.Emit.Emit(ctx, ev); err != nil {
				errs = append(errs, err)
				break
			}
			b.Unsent = b.Unsent[1:]
		}
		if err := putBypass(set, subject, b); err != nil {
			return err
		}
	}
	if len(set) > 0 {
		errs = append(errs, d.State.SetNotificationState(ctx, set))
	}
	return errors.Join(errs...)
}

// addBypassUse adds u to a Local Host's uses, one for each server.
func addBypassUse(uses []bypassUse, u flowdata.DNSUse, now time.Time) []bypassUse {
	last := u.Last
	if last.After(now) {
		last = now // an Exporter's clock can be ahead
	}
	tls := u.Port == 853
	for i := range uses {
		if p := &uses[i]; p.server == u.Server {
			p.flows += u.Flows
			p.tls = p.tls && tls
			if last.After(p.last) {
				p.last = last
			}
			return uses
		}
	}
	return append(uses, bypassUse{u.Server, last, u.Flows, tls})
}

// see takes in what a Local Host did since the last check and adds the Events it calls for
// to b.Unsent. who holds whom they are about.
func (b *bypass) see(subject string, who DNSBypassData, uses []bypassUse, remind time.Duration, loc *time.Location) {
	slices.SortFunc(uses, func(x, y bypassUse) int {
		return cmp.Or(cmp.Compare(y.flows, x.flows), x.server.Compare(y.server))
	})
	first, last := uses[0].last, uses[0].last
	for _, u := range uses {
		if u.last.Before(first) {
			first = u.last
		}
		if u.last.After(last) {
			last = u.last
		}
	}
	if b.Servers == nil || last.Sub(b.Last) >= remind {
		*b = bypass{Since: first, Servers: map[netip.Addr]*bypassServer{}, Unsent: b.Unsent}
	}
	if last.After(b.Last) {
		b.Last = last
	}
	maps.DeleteFunc(b.Servers, func(_ netip.Addr, s *bypassServer) bool { return b.Last.Sub(s.Last) >= remind })

	flows := map[netip.Addr]int{}
	var fresh, untold []netip.Addr
	for _, u := range uses {
		flows[u.server] = u.flows
		s := b.Servers[u.server]
		switch {
		case s != nil:
			s.TLS = s.TLS && u.tls
			if u.last.After(s.Last) {
				s.Last = u.last
			}
		case len(b.Servers) < maxBypassServers:
			b.Servers[u.server] = &bypassServer{Last: u.last, TLS: u.tls}
			fresh = append(fresh, u.server)
		default:
			b.More = true
		}
	}
	day := b.Last.In(loc).Format(time.DateOnly)
	if len(fresh) > 0 {
		// Not the day's id: a bypass can reach new servers several times a day, and begin
		// again on the same day when the Rule is switched off and on.
		b.tell(bypassStatePrefix+subject+":"+newID(), who, fresh, flows)
	}
	if b.Day == day {
		return
	}
	for a, s := range b.Servers {
		if s.Last.After(s.Named) {
			untold = append(untold, a)
		}
	}
	if len(untold) == 0 && len(fresh) == 0 {
		// Only servers past maxBypassServers were used.
		for _, u := range uses {
			untold = append(untold, u.server)
		}
	}
	if len(untold) > 0 {
		slices.SortFunc(untold, func(x, y netip.Addr) int { return cmp.Or(cmp.Compare(flows[y], flows[x]), x.Compare(y)) })
		who.Ongoing = true
		b.tell(bypassStatePrefix+subject+":"+day, who, untold, nil)
	}
	b.Day = day
}

// tell adds an Event that names servers, the busiest first. flows counts each one's Flows;
// nil for an Event about a day, which a check sees only the end of.
func (b *bypass) tell(id string, data DNSBypassData, servers []netip.Addr, flows map[netip.Addr]int) {
	servers = servers[:min(len(servers), maxBypassServers)]
	data.More, b.More = b.More, false
	tls := true
	var last time.Time
	for _, a := range servers {
		data.Servers = append(data.Servers, a.String())
		data.Flows += flows[a]
		at := b.Last
		if s := b.Servers[a]; s != nil {
			s.Named = s.Last
			at, tls = s.Last, tls && s.TLS
		} else {
			tls = false
		}
		if at.After(last) {
			last = at
		}
	}
	data.Server, data.Protocol = data.Servers[0], "DNS"
	if tls {
		data.Protocol = "DNS over TLS"
	}
	if !b.Since.IsZero() {
		data.Since = b.Since.UTC().Format(time.RFC3339)
	}
	b.Unsent = append(b.Unsent, bypassEvent{ID: id, Time: last, Data: data})
}

func putBypass(set map[string]string, subject string, b *bypass) error {
	v, err := json.Marshal(b)
	if err != nil {
		return err
	}
	set[bypassStatePrefix+subject] = string(v)
	return nil
}

// loadBypasses reads the stored state. Flowmon 2.8.0 kept the last use of each Device and
// server under "bypass:<mac>|<server>". Such pairs become one bypass that goes on and was
// reported, so an upgrade doesn't send every bypass again; set holds what to save for that.
func loadBypasses(stored map[string]string, now time.Time, remind time.Duration) (state map[string]*bypass, set map[string]string, err error) {
	state, set = map[string]*bypass{}, map[string]string{}
	old := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(stored)) {
		subject, server, pair := strings.Cut(strings.TrimPrefix(key, bypassStatePrefix), "|")
		if !pair {
			b := &bypass{}
			if json.Unmarshal([]byte(stored[key]), b) != nil {
				set[key] = "" // unreadable: a bypass that goes on is reported as new
				continue
			}
			state[subject] = b
			continue
		}
		set[key] = ""
		last, ok := parseUnix(stored[key])
		addr, err := netip.ParseAddr(server)
		if !ok || err != nil || now.Sub(last) >= remind {
			continue
		}
		b := state[subject]
		if b == nil {
			b = &bypass{Servers: map[netip.Addr]*bypassServer{}}
			state[subject], old[subject] = b, true
		}
		if len(b.Servers) < maxBypassServers {
			b.Servers[addr] = &bypassServer{Last: last, Named: last}
		}
		if last.After(b.Last) {
			b.Last = last
		}
	}
	for subject := range old {
		if err := putBypass(set, subject, state[subject]); err != nil {
			return nil, nil, err
		}
	}
	return state, set, nil
}
