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
