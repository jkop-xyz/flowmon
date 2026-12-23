package notify

import (
	"context"
	"net/netip"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// DNSBypassDetector reports a Device that sends DNS to a server that isn't a DNS Data
// Source (AdGuard Home) or an Exporter, which is what the Devices page marks as bypassing.
type DNSBypassDetector struct {
	State StateStore
	Emit  Emitter
	// Uses lists which Devices sent DNS to which servers in [from, to).
	Uses func(ctx context.Context, from, to time.Time) ([]flowdata.DNSUse, error)
	// Sources returns where DNS is meant to go: the DNS Data Sources' addresses. With
	// none there is nothing to bypass. While settled is false some may be missing, and
	// nothing is reported: DNS to an unknown server may be DNS to AdGuard Home.
	Sources    func() (addrs map[netip.Addr]bool, settled bool)
	IsExporter func(netip.Addr) bool
	Name       DeviceNamer
	// Lookback is how far each check looks; zero uses DefaultBypassLookback.
	Lookback time.Duration
	// Remind is how long a Device must stop using a server before using it again is
	// reported again; zero uses DefaultBypassRemind.
	Remind time.Duration
}

// Defaults of DNSBypassDetector.
const (
	DefaultBypassLookback = 15 * time.Minute
	DefaultBypassRemind   = 24 * time.Hour
	bypassStatePrefix     = "bypass:"
	// bypassForget is how long a pair that isn't seen is kept.
	bypassForget = 7 * 24 * time.Hour
)

// Check emits DNS bypass for each Device and server that wasn't in use at the last check.
func (d *DNSBypassDetector) Check(ctx context.Context, now time.Time) error {
	lookback, remind := d.Lookback, d.Remind
	if lookback == 0 {
		lookback = DefaultBypassLookback
	}
	if remind == 0 {
		remind = DefaultBypassRemind
	}
	meant, settled := d.Sources()
	if !settled || len(meant) == 0 {
		return nil
	}
	uses, err := d.Uses(ctx, now.Add(-lookback), now.Add(time.Minute))
	if err != nil {
		return err
	}
	state, err := d.State.NotificationState(ctx, bypassStatePrefix)
	if err != nil {
		return err
	}
	set := map[string]string{}
	for _, u := range uses {
		if meant[u.Server] || (d.IsExporter != nil && d.IsExporter(u.Server)) {
			continue
		}
		key := bypassStatePrefix + u.MAC.String() + "|" + u.Server.String()
		last, seen := parseUnix(state[key])
		if !seen || u.Last.Sub(last) >= remind {
			protocol := "DNS"
			if u.Port == 853 {
				protocol = "DNS over TLS"
			}
			ref := d.Name(ctx, u.MAC)
			if err := d.Emit.Emit(ctx, Event{ID: key + ":" + unixString(u.Last), Rule: string(TemplateDNSBypass), Kind: KindDNSBypass, Subject: ref.MAC, Time: now,
				Data: DNSBypassData{Device: ref, Server: u.Server.String(), Protocol: protocol, Flows: u.Flows}}); err != nil {
				return err
			}
		}
		if !seen || u.Last.After(last) {
			set[key] = unixString(u.Last)
		}
	}
	for key, v := range state {
		if at, ok := parseUnix(v); ok && now.Sub(at) > bypassForget {
			set[key] = ""
		}
	}
	if len(set) == 0 {
		return nil
	}
	return d.State.SetNotificationState(ctx, set)
}
