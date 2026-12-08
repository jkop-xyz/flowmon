package httpserver

import (
	"context"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/notify"
)

// enabledSNMPSources returns the SNMP Data Sources that are on, by name.
func enabledSNMPSources(opts Options) []datasource.Status {
	var srcs []datasource.Status
	if opts.Sources == nil {
		return srcs
	}
	for _, s := range opts.Sources.List() {
		if s.Kind == "snmp" && s.Enabled {
			srcs = append(srcs, s)
		}
	}
	sort.Slice(srcs, func(i, j int) bool { return srcs[i].Name < srcs[j].Name })
	return srcs
}

// NewWANReader reads the WAN load the way the Overview's WAN load chart does, so a Rule
// about the line sees the same rates and the same line speed as the chart. It uses
// opts.SNMP, InterfaceCounters, Sources, Settings and Now.
func NewWANReader(opts Options) notify.WANReader {
	return func(ctx context.Context, from, to time.Time) (*notify.WANLoad, error) {
		if opts.InterfaceCounters == nil || opts.Sources == nil {
			return nil, nil
		}
		wan, err := wanLoad(ctx, opts, enabledSNMPSources(opts), from, to)
		if err != nil || wan == nil {
			return nil, err
		}
		out := &notify.WANLoad{DownBps: wan.Line.DownBps, UpBps: wan.Line.UpBps, Points: make([]notify.WANPoint, 0, len(wan.Points))}
		for _, p := range wan.Points {
			out.Points = append(out.Points, notify.WANPoint{T: p.T, InBps: p.InBps, OutBps: p.OutBps})
		}
		return out, nil
	}
}

// NewWANUsageReader reads what crossed the WAN in a period for a Report, with the numbers
// the Overview's WAN load chart totals for the same window. It uses the same options as
// NewWANReader.
func NewWANUsageReader(opts Options) func(ctx context.Context, from, to time.Time) (*notify.WANUsage, error) {
	return func(ctx context.Context, from, to time.Time) (*notify.WANUsage, error) {
		if opts.InterfaceCounters == nil || opts.Sources == nil {
			return nil, nil
		}
		srcs := enabledSNMPSources(opts)
		wan, err := wanLoad(ctx, opts, srcs, from, to)
		if err != nil || wan == nil {
			return nil, err
		}
		u := &notify.WANUsage{InBytes: wan.Total.InBytes, OutBytes: wan.Total.OutBytes}
		var peak *wanPoint
		var peakIn, peakOut float64
		for i := range wan.Points {
			p := wan.Points[i]
			u.Points = append(u.Points, notify.UsagePoint{T: p.T, InBytes: p.InBytes, OutBytes: p.OutBytes})
			in, out := max(p.InBps, p.PeakInBps), max(p.OutBps, p.PeakOutBps)
			if peak == nil || in+out > peakIn+peakOut {
				peak, peakIn, peakOut = &wan.Points[i], in, out
			}
		}
		if peak == nil {
			return u, nil
		}
		u.PeakAt, u.PeakInBps, u.PeakOutBps = peak.T, peakIn, peakOut
		if wan.StepSeconds > 60 {
			// The busiest step is an hour; its busiest minute is in it.
			end := peak.T.Add(time.Duration(wan.StepSeconds) * time.Second)
			if end.After(to) {
				end = to
			}
			if minute, err := wanLoad(ctx, opts, srcs, peak.T, end); err == nil && minute != nil {
				var best *wanPoint
				for i := range minute.Points {
					if m := minute.Points[i]; best == nil || m.InBps+m.OutBps > best.InBps+best.OutBps {
						best = &minute.Points[i]
					}
				}
				if best != nil {
					u.PeakAt, u.PeakInBps, u.PeakOutBps = best.T, best.InBps, best.OutBps
				}
			}
		}
		return u, nil
	}
}
