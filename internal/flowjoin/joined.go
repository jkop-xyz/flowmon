// Package flowjoin answers the questions that need Flow Data and the Flow Store's state
// together. Queries that count by Device can't join the two in SQL (an external Flow Data
// engine has no router_macs or device_merges), so each reads the Device state first and
// passes it in.
package flowjoin

import (
	"context"
	"slices"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// Joined is the Flow Data with the queries that count by Device joined to the state.
// What the detectors and Reports ask the Flow Data goes through it.
type Joined struct {
	flowdata.Store
	State *flowstore.Store
}

func (j Joined) MinuteTraffic(ctx context.Context, kind flowdata.TrafficKind, from, to time.Time, byPeer bool, only string) ([]flowdata.TrafficRow, error) {
	devs, err := j.State.DeviceState(ctx)
	if err != nil {
		return nil, err
	}
	return j.Store.MinuteTraffic(ctx, kind, from, to, byPeer, only, devs)
}

// addressHeld is how long an address counts as the Device's that used it last.
const addressHeld = 24 * time.Hour

// DNSUses lists which Local Hosts sent DNS to which servers. A use whose Flows carry no MAC
// is the Device's that had the address, so a phone whose traffic two Exporters see, only one
// of them with MACs, is one Device.
func (j Joined) DNSUses(ctx context.Context, from, to time.Time) ([]flowdata.DNSUse, error) {
	devs, err := j.State.DeviceState(ctx)
	if err != nil {
		return nil, err
	}
	uses, err := j.Store.DNSUses(ctx, from, to, devs)
	if err != nil || !slices.ContainsFunc(uses, func(u flowdata.DNSUse) bool { return u.MAC.IsZero() }) {
		return uses, err
	}
	held, err := j.State.DevicesByAddress(ctx, from.Add(-addressHeld))
	if err != nil {
		return nil, err
	}
	for i := range uses {
		u := &uses[i]
		if m := held[u.Host]; u.MAC.IsZero() && !slices.Contains(devs.Routers, m) {
			if into, ok := devs.Merged[m]; ok {
				m = into
			}
			u.MAC = m
		}
	}
	return uses, nil
}

// ObserveSeen returns what each MAC did, a merged one under its own MAC, not its Device's:
// that is how first-seen rows are stored, so that they stay right when it is split off again.
func (j Joined) ObserveSeen(ctx context.Context, src flowdata.SeenSource, g flowdata.Granularity, from, to time.Time) ([]flowdata.Seen, error) {
	devs, err := j.State.DeviceState(ctx)
	if err != nil {
		return nil, err
	}
	return j.Store.ObserveSeen(ctx, src, g, from, to, flowdata.Devices{Routers: devs.Routers})
}

func (j Joined) UnseenOf(ctx context.Context, obs []flowdata.Seen, knownBy time.Time) ([]flowdata.Seen, map[string]bool, error) {
	devs, err := j.State.DeviceState(ctx)
	if err != nil {
		return nil, nil, err
	}
	return j.Store.UnseenOf(ctx, obs, knownBy, devs)
}

func (j Joined) Top(ctx context.Context, q flowdata.TopQuery) (flowdata.TopResult, error) {
	if q.Dimension == flowdata.TopDevices {
		devs, err := j.State.DeviceState(ctx)
		if err != nil {
			return flowdata.TopResult{}, err
		}
		q.Devices = devs
	}
	return j.Store.Top(ctx, q)
}
