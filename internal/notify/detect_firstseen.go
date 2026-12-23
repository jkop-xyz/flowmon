package notify

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// SeenStore reads and keeps first-seen rows. *flowstore.Store implements it.
type SeenStore interface {
	// ObserveSeen returns what each MAC did, a merged one under its own MAC.
	ObserveSeen(ctx context.Context, src flowdata.SeenSource, g flowdata.Granularity, from, to time.Time) ([]flowdata.Seen, error)
	// UnseenOf returns what is new to a Device with all the MACs merged into it, under the
	// Device's MAC, and the Devices with a row first seen by knownBy.
	UnseenOf(ctx context.Context, obs []flowdata.Seen, knownBy time.Time) ([]flowdata.Seen, map[string]bool, error)
	RecordSeen(ctx context.Context, obs []flowdata.Seen) error
	OldestRollup(ctx context.Context) (time.Time, error)
	DomainRollupsBuilt(ctx context.Context) (time.Time, error)
}

// FirstSeenDetector reports the first time a Device talks to an ASN Owner or country,
// uses a Registrable Domain, or receives traffic on a Service Port.
//
// It reads Rollups only behind the Watermark, where late Flows can no longer add a
// bucket, so a Flow that arrives late doesn't make something look new. On its first
// run it reads the hour Rollups (up to BackfillSpan) without a message, so an existing
// install doesn't announce what it has always done. A Device first seen in the last day is a
// new Device: what it does is recorded without a message too, because the New Device Rule
// says it already. A new install learns for LearningDays after its first Flows:
// Events are recorded, not sent.
type FirstSeenDetector struct {
	State StateStore
	Emit  Emitter
	Seen  SeenStore
	Name  DeviceNamer
	// ASNOwner names an ASN Owner; "" when unknown.
	ASNOwner func(asn uint32) string
	// Watermark is how long after a bucket ends its data may still change.
	Watermark func() time.Duration
	// LearningDays is the learning period in days; 0 turns it off.
	LearningDays func() int
}

// Defaults of FirstSeenDetector.
const (
	// BackfillSpan is how far back the first run reads hour Rollups.
	BackfillSpan = 730 * 24 * time.Hour
	// NewDeviceGrace is how long a Device is new: what it does for the first time in its
	// first day is recorded without a message, because a new Device does everything for
	// the first time.
	NewDeviceGrace = 24 * time.Hour
	// seenReadChunk bounds how much one check reads after Flowmon was off for a while.
	seenReadChunk = 6 * time.Hour

	seenStatePrefix = "firstseen:"
	seenOriginKey   = seenStatePrefix + "origin"
)

// seenSource is a set of Rollup tables the detector reads.
type seenSource struct {
	name string
	src  flowdata.SeenSource
}

var seenSources = []seenSource{{"rollups", flowdata.SeenFromRollups}, {"domains", flowdata.SeenFromDomains}, {"flows", flowdata.SeenFromFlows}}

// Check reads what became settled since the last check.
func (d *FirstSeenDetector) Check(ctx context.Context, now time.Time) error {
	state, err := d.State.NotificationState(ctx, seenStatePrefix)
	if err != nil {
		return err
	}
	settled := now.Add(-d.Watermark()).UTC().Truncate(time.Minute)
	if state[seenOriginKey] == "" {
		origin, err := d.Seen.OldestRollup(ctx)
		if err != nil {
			return err
		}
		if origin.IsZero() || origin.After(now) {
			origin = now
		}
		if err := d.State.SetNotificationState(ctx, map[string]string{seenOriginKey: unixString(origin)}); err != nil {
			return err
		}
		state[seenOriginKey] = unixString(origin)
	}
	origin, _ := parseUnix(state[seenOriginKey])
	learning := false
	if days := d.LearningDays(); days > 0 {
		learning = now.Before(origin.Add(time.Duration(days) * 24 * time.Hour))
	}
	for _, s := range seenSources {
		through := settled
		if s.src == flowdata.SeenFromDomains {
			// Domain Rollups count Flows some minutes after they arrive.
			built, err := d.Seen.DomainRollupsBuilt(ctx)
			if err != nil {
				return err
			}
			if built.IsZero() {
				continue
			}
			through = minTime(through, built.UTC().Truncate(time.Minute))
		}
		if err := d.checkSource(ctx, s, state, through, now, learning); err != nil {
			return fmt.Errorf("first-time detection from %s: %w", s.name, err)
		}
	}
	return nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func (d *FirstSeenDetector) checkSource(ctx context.Context, s seenSource, state map[string]string, through, now time.Time, learning bool) error {
	cursorKey := seenStatePrefix + s.name + ":cursor"
	cursor, ok := parseUnix(state[cursorKey])
	if !ok {
		// Backfill from hour Rollups, up to the last whole hour behind the Watermark.
		end := through.Truncate(time.Hour)
		obs, err := d.Seen.ObserveSeen(ctx, s.src, flowdata.Hour, end.Add(-BackfillSpan), end)
		if err != nil {
			return err
		}
		if err := d.Seen.RecordSeen(ctx, obs); err != nil {
			return err
		}
		return d.State.SetNotificationState(ctx, map[string]string{cursorKey: unixString(end)})
	}
	if !through.After(cursor) {
		return nil
	}
	to := minTime(through, cursor.Add(seenReadChunk))
	obs, err := d.Seen.ObserveSeen(ctx, s.src, flowdata.Minute, cursor, to)
	if err != nil {
		return err
	}
	fresh, known, err := d.Seen.UnseenOf(ctx, obs, now.Add(-NewDeviceGrace))
	if err != nil {
		return err
	}
	if err := d.emit(ctx, fresh, known, now, cursor, to, learning); err != nil {
		return err
	}
	if err := d.Seen.RecordSeen(ctx, obs); err != nil {
		return err
	}
	return d.State.SetNotificationState(ctx, map[string]string{cursorKey: unixString(to)})
}

// emit reports fresh, one Event per Device and Rule. known are the Devices that had
// first-seen rows before this check.
func (d *FirstSeenDetector) emit(ctx context.Context, fresh []flowdata.Seen, known map[string]bool, now, from, to time.Time, learning bool) error {
	type group struct {
		mac  string
		rule TemplateID
	}
	var order []group
	byGroup := map[group][]flowdata.Seen{}
	for _, o := range fresh {
		if !known[o.MAC] {
			continue
		}
		g := group{o.MAC, ruleOf(o.Dimension)}
		if _, seen := byGroup[g]; !seen {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], o)
	}
	for _, g := range order {
		mac, err := flow.ParseMAC(g.mac)
		if err != nil {
			continue
		}
		ref := d.Name(ctx, mac)
		ev := Event{ID: fmt.Sprintf("firstseen:%s:%s:%d-%d", g.mac, g.rule, from.Unix(), to.Unix()), Rule: string(g.rule), Subject: g.mac,
			Time: now}
		if learning {
			ev.Hold = ReasonLearning
		}
		items := byGroup[g]
		switch g.rule {
		case TemplateNewDestination:
			data := NewDestinationsData{Device: ref}
			for _, o := range items {
				switch o.Dimension {
				case flowdata.SeenASN:
					n, _ := strconv.ParseUint(o.Value, 10, 32)
					owner := ""
					if d.ASNOwner != nil {
						owner = d.ASNOwner(uint32(n))
					}
					data.ASNs = append(data.ASNs, ASNRef{ASN: uint32(n), Owner: owner})
				case flowdata.SeenCountry:
					data.Countries = append(data.Countries, o.Value)
				}
			}
			ev.Kind, ev.Data = KindNewDestination, data
		case TemplateNewDomain:
			data := NewDomainsData{Device: ref}
			for _, o := range items {
				data.Domains = append(data.Domains, o.Value)
			}
			ev.Kind, ev.Data = KindNewDomain, data
		default:
			data := NewInboundPortsData{Device: ref}
			for _, o := range items {
				data.Ports = append(data.Ports, o.Value)
			}
			ev.Kind, ev.Data = KindNewInboundPort, data
		}
		if err := d.Emit.Emit(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

func ruleOf(dim flowdata.SeenDimension) TemplateID {
	switch dim {
	case flowdata.SeenDomain:
		return TemplateNewDomain
	case flowdata.SeenInboundPort:
		return TemplateNewInboundPort
	}
	return TemplateNewDestination
}
