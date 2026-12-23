package notify

import (
	"context"
	"errors"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// DeviceSource is where Devices are first seen. *flowstore.Store implements it.
type DeviceSource interface {
	MACSpans(ctx context.Context) ([]flowstore.MACSpan, error)
	DeviceMerges(ctx context.Context) ([]flowstore.DeviceMerge, error)
	RouterMACs(ctx context.Context) ([]flowstore.RouterMAC, error)
}

// DeviceNamer says how a message names a Device.
type DeviceNamer func(ctx context.Context, mac flow.MAC) DeviceRef

// DefaultMergeGrace is how long a Private Address waits before it is announced. Flowmon
// looks every ten minutes for a Private Address that is an earlier Device under a new
// randomized MAC and merges it, so one that is announced sooner could be a Device that
// is known already.
const DefaultMergeGrace = 11 * time.Minute

// DevicesDetector reports a Device the first time Flowmon sees it. A MAC that is merged
// into a known Device is not new, and neither is a router hop.
type DevicesDetector struct {
	State   StateStore
	Emit    Emitter
	Devices DeviceSource
	Name    DeviceNamer
	// MergeGrace is how long a Private Address waits for its merge; zero uses DefaultMergeGrace.
	MergeGrace time.Duration
}

const (
	deviceStatePrefix = "device:"
	// deviceBaselineKey says the Devices Flowmon knew when it first looked were recorded
	// without a message.
	deviceBaselineKey = "devices_baseline"
)

// Check emits New Device for each MAC that wasn't known at the last check. The first check
// only records the Devices that exist, so an install that adds notifications doesn't
// announce its whole network.
func (d *DevicesDetector) Check(ctx context.Context, now time.Time) error {
	grace := d.MergeGrace
	if grace == 0 {
		grace = DefaultMergeGrace
	}
	known, err := d.State.NotificationState(ctx, deviceStatePrefix)
	if err != nil {
		return err
	}
	spans, err := d.Devices.MACSpans(ctx)
	if err != nil {
		return err
	}
	baseline, err := d.State.NotificationState(ctx, deviceBaselineKey)
	if err != nil {
		return err
	}
	merges, err := d.Devices.DeviceMerges(ctx)
	if err != nil {
		return err
	}
	merged := map[flow.MAC]bool{}
	for _, m := range merges {
		merged[m.MAC] = true
	}
	routers, err := d.Devices.RouterMACs(ctx)
	if err != nil {
		return err
	}
	for _, r := range routers {
		merged[r.MAC] = true
	}

	set := map[string]string{}
	first := baseline[deviceBaselineKey] == ""
	if first {
		set[deviceBaselineKey] = unixString(now)
	}
	var failed error
	for _, s := range spans {
		key := deviceStatePrefix + s.MAC.String()
		if known[key] != "" {
			continue
		}
		switch {
		case first || merged[s.MAC]:
			set[key] = "1"
		case s.MAC[0]&0x02 != 0 && now.Sub(s.FirstSeen) < grace:
			// A randomized MAC may be a known Device under a new address: wait for the merge.
		default:
			ref := d.Name(ctx, s.MAC)
			data := NewDeviceData{Device: ref, Seen: formatTime(s.FirstSeen)}
			if s.Latest.IsValid() {
				data.Address = s.Latest.String()
			}
			if err := d.Emit.Emit(ctx, Event{ID: "device:" + ref.MAC, Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: ref.MAC, Time: now, Data: data}); err != nil {
				failed = errors.Join(failed, err)
				continue // the next check tries it again
			}
			set[key] = "1"
		}
	}
	if len(set) == 0 {
		return failed
	}
	return errors.Join(failed, d.State.SetNotificationState(ctx, set))
}
