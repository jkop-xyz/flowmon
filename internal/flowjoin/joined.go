// Package flowjoin answers the questions that need Flow Data and the Flow Store's state
// together. Queries that count by Device can't join the two in SQL (an external Flow Data
// engine has no router_macs or device_merges), so each reads the Device state first and
// passes it in.
package flowjoin

import (
	"context"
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

func (j Joined) DNSUses(ctx context.Context, from, to time.Time) ([]flowdata.DNSUse, error) {
	devs, err := j.State.DeviceState(ctx)
	if err != nil {
		return nil, err
	}
	return j.Store.DNSUses(ctx, from, to, devs)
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
