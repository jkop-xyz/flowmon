package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/snmp"
)

// The combined Overview (ADR 0005, priority 3: "why is the internet slow right now?"):
// the WAN's load from Interface Counters, who is using it now, each SNMP device's health
// and its interface problems.

// UsageStore says who is using the internet now. A flowdata.Store implements it.
type UsageStore interface {
	UsageNow(ctx context.Context, from, to time.Time, groups []netip.Prefix, limit int, devs flowdata.Devices) (flowdata.NowResult, error)
}

// NowWindow is how far back "now" reaches.
const NowWindow = 5 * time.Minute

// recentlyPolled is how old a reading may be and still count as now.
const recentlyPolled = 5 * time.Minute

type wanInterfaceJSON struct {
	Source     string `json:"source"`
	SourceName string `json:"sourceName"`
	IfIndex    uint32 `json:"ifIndex"`
	Name       string `json:"name"`
	Speed      uint64 `json:"speed"`
}

type wanJSON struct {
	Interfaces  []wanInterfaceJSON `json:"interfaces"`
	Points      []wanPoint         `json:"points"`
	StepSeconds int                `json:"stepSeconds"`
	// Flows is set when the points carry Flow rates (FlowInBps, FlowOutBps).
	Flows bool `json:"flows"`
	// Exporters are the WAN Interfaces' Exporters, whose Flows the coverage counts.
	Exporters []netip.Addr `json:"exporters"`
	// FlowsIncompleteFrom is when Flows may still arrive: Flow rates after it can grow.
	FlowsIncompleteFrom *time.Time `json:"flowsIncompleteFrom,omitempty"`
	// Now is the latest minute, when it is recent.
	Now *wanPoint `json:"now,omitempty"`
	// Line is the speed WAN load is measured against: the one set in Settings, else the
	// interfaces' speed.
	Line struct {
		DownBps     uint64 `json:"downBps"`
		UpBps       uint64 `json:"upBps"`
		FromSetting bool   `json:"fromSetting"`
	} `json:"line"`
	// Total is what crossed the WAN over the range. Seconds is the polled time it
	// covers: per interface the sum of each bucket's coverage times its length, then the
	// most of any interface, so a second interface does not double it.
	Total struct {
		InBytes  float64 `json:"inBytes"`
		OutBytes float64 `json:"outBytes"`
		Seconds  float64 `json:"seconds"`
	} `json:"total"`
}

type wanPoint struct {
	T time.Time `json:"t"`
	// InBps is download (into the WAN interfaces), OutBps upload.
	InBps  float64 `json:"inBps"`
	OutBps float64 `json:"outBps"`
	// InBytes and OutBytes are the octets the router counted in the point's step.
	InBytes  float64 `json:"inBytes"`
	OutBytes float64 `json:"outBytes"`
	// FlowInBps and FlowOutBps are the Inbound and Outbound Network Totals in Flows from
	// the same Exporters in the same step; absent when wanJSON.Flows is false or zero.
	FlowInBps  float64 `json:"flowInBps,omitempty"`
	FlowOutBps float64 `json:"flowOutBps,omitempty"`
	// PeakInBps and PeakOutBps are the busiest single minute in the point's step, when
	// the step is longer than a minute and minute counters still cover it.
	PeakInBps  float64 `json:"peakInBps,omitempty"`
	PeakOutBps float64 `json:"peakOutBps,omitempty"`
}

type deviceHealthJSON struct {
	Source  string             `json:"source"`
	Name    string             `json:"name"`
	State   datasource.State   `json:"state"`
	At      *time.Time         `json:"at,omitempty"`
	Metrics map[string]float64 `json:"metrics"`
	// Restarts are those in the last day, newest first.
	Restarts []time.Time `json:"restarts"`
}

type interfaceProblemJSON struct {
	Source     string `json:"source"`
	SourceName string `json:"sourceName"`
	IfIndex    uint32 `json:"ifIndex"`
	Name       string `json:"name"`
	Alias      string `json:"alias,omitempty"`
	// Down is a named interface (one with an alias) that is down.
	Down     bool   `json:"down"`
	Errors   uint64 `json:"errors"`
	Discards uint64 `json:"discards"`
}

// usageNowRows is how many Devices and domains "Who is using it now" gets. The card shows
// five; the rest let it keep one that is close to the fifth.
const usageNowRows = 10

func registerOverview(rt *router, opts Options) {
	rt.handle(auth.Read, "GET /api/overview/now", func(w http.ResponseWriter, r *http.Request) {
		if opts.Usage == nil {
			errorJSON(w, http.StatusServiceUnavailable, "flow store not available")
			return
		}
		now := opts.Now()
		devices, err := deviceState(r.Context(), opts)
		if queryError(w, r, opts.Logger, "usage now", err) {
			return
		}
		res, err := opts.Usage.UsageNow(r.Context(), now.Add(-NowWindow), now, hostGroups(r.Context(), opts), usageNowRows, devices)
		if queryError(w, r, opts.Logger, "usage now", err) {
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	rt.handle(auth.Read, "GET /api/overview/network", func(w http.ResponseWriter, r *http.Request) {
		bq, err := bandwidthQuery(r, opts.Now())
		if err != nil {
			errorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		out := map[string]any{"wan": nil, "devices": []deviceHealthJSON{}, "problems": []interfaceProblemJSON{}}
		is := opts.InterfaceCounters
		if is == nil || opts.Sources == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		srcs := enabledSNMPSources(opts)
		wan, err := wanLoad(r.Context(), opts, srcs, bq.From, bq.To)
		if queryError(w, r, opts.Logger, "wan load", err) {
			return
		}
		if wan != nil {
			out["wan"] = wan
		}
		devs, problems, err := deviceStates(r.Context(), opts, srcs)
		if queryError(w, r, opts.Logger, "device health", err) {
			return
		}
		out["devices"], out["problems"] = devs, problems
		writeJSON(w, http.StatusOK, out)
	})
}

// wanLoad sums the WAN Interfaces of every Exporter an SNMP source polls; nil when none
// is known.
func wanLoad(ctx context.Context, opts Options, srcs []datasource.Status, from, to time.Time) (*wanJSON, error) {
	if opts.SNMP == nil || opts.SNMP.WAN == nil {
		return nil, nil
	}
	is := opts.InterfaceCounters
	wan := &wanJSON{Interfaces: []wanInterfaceJSON{}, Points: []wanPoint{}, StepSeconds: seriesStep(from, to)}
	byT := map[time.Time]*wanPoint{}
	// polled is the share of each step polling covered, which the points' rates are over.
	polled := map[time.Time]float64{}
	var now wanPoint
	fresh := 0
	var speed uint64
	var exporters []netip.Addr
	var refs []flowdata.InterfaceRef
	for _, src := range srcs {
		e, ok := snmp.ExporterOf(src.Settings)
		if !ok {
			continue
		}
		wans := opts.SNMP.WAN(e)
		if len(wans) == 0 {
			continue
		}
		ifs, err := is.SNMPInterfaces(ctx, src.ID)
		if err != nil {
			return nil, err
		}
		latest, err := is.InterfacesNow(ctx, src.ID, opts.Now())
		if err != nil {
			return nil, err
		}
		// Interface numbers mean something only on the Exporter this source polls. The numbers
		// an Interface has had each hold a part of its counters, and are one line.
		var numbers []uint32
		for _, w := range wans {
			rows := slices.DeleteFunc(w.SNMP(ifs), func(i flowstore.SNMPInterface) bool { return slices.Contains(numbers, i.IfIndex) })
			if len(rows) == 0 {
				continue
			}
			latest := slices.MaxFunc(rows, func(a, b flowstore.SNMPInterface) int { return a.LastSeen.Compare(b.LastSeen) })
			wan.Interfaces = append(wan.Interfaces, wanInterfaceJSON{src.ID, src.Name, latest.IfIndex, w.Name, latest.Speed})
			speed += latest.Speed
			for _, i := range rows {
				numbers = append(numbers, i.IfIndex)
				refs = append(refs, flowdata.InterfaceRef{Source: src.ID, IfIndex: i.IfIndex})
			}
			if !slices.Contains(exporters, e) {
				exporters = append(exporters, e)
			}
		}
		for _, number := range numbers {
			pts, step, err := is.InterfaceSeries(ctx, src.ID, number, from, to)
			if err != nil {
				return nil, err
			}
			// The same for every Interface: it depends on the range and on what is still kept.
			wan.StepSeconds = int(step.Seconds())
			var covered float64
			for _, p := range pts {
				wan.Total.InBytes += p.InOctets
				wan.Total.OutBytes += p.OutOctets
				covered += p.Coverage * float64(wan.StepSeconds)
				w := byT[p.T]
				if w == nil {
					w = &wanPoint{T: p.T}
					byT[p.T] = w
				}
				polled[p.T] = max(polled[p.T], p.Coverage)
				w.InBps += p.InBps
				w.OutBps += p.OutBps
				w.InBytes += p.InOctets
				w.OutBytes += p.OutOctets
			}
			wan.Total.Seconds = max(wan.Total.Seconds, covered)
			if n, ok := latest[number]; ok && opts.Now().Sub(n.At) < recentlyPolled {
				now.InBps += n.InBps
				now.OutBps += n.OutBps
				if n.At.After(now.T) {
					now.T = n.At
				}
				fresh++
			}
		}
	}
	if len(wan.Interfaces) == 0 {
		return nil, nil
	}
	wan.Exporters = exporters
	if wan.StepSeconds > 60 {
		peaks, err := is.InterfacePeaks(ctx, refs, from, to, time.Duration(wan.StepSeconds)*time.Second)
		if err != nil {
			return nil, err
		}
		for _, pk := range peaks {
			if w := byT[pk.T]; w != nil {
				w.PeakInBps, w.PeakOutBps = pk.InBps, pk.OutBps
			}
		}
	}
	if err := addFlowCoverage(ctx, opts, wan, byT, polled, exporters, from, to); err != nil {
		return nil, err
	}
	for _, p := range byT {
		wan.Points = append(wan.Points, *p)
	}
	sort.Slice(wan.Points, func(i, j int) bool { return wan.Points[i].T.Before(wan.Points[j].T) })
	if fresh > 0 {
		wan.Now = &now
	}
	wan.Line.DownBps, wan.Line.UpBps = speed, speed
	if opts.Settings != nil {
		if l := opts.Settings.Current().Line; l.Down > 0 || l.Up > 0 {
			wan.Line.DownBps, wan.Line.UpBps, wan.Line.FromSetting = l.Down, l.Up, true
		}
	}
	return wan, nil
}

// flowMaxPoints is the MaxPoints that makes Bandwidth pick step: StepFor takes the
// smallest nice step that fits, and every nice step below 1h at least doubles its
// predecessor's bucket count, so the count at step itself excludes the smaller ones.
func flowMaxPoints(from, to time.Time, step time.Duration) int {
	return max(1, int(to.Sub(from)/step))
}

// addFlowCoverage adds the Flow rates of the WAN Exporters to the points, so the UI can
// show how much of the SNMP total Flows account for. It leaves them off, rather than
// misalign, when Flows cannot answer in the SNMP step (ranges under a minute) or reject
// the range. Flow buckets without an SNMP point are dropped. Flow rates are over the
// part of the step in progress polling covered, as the counters' are: that hour is
// otherwise compared with a whole hour of Flows.
func addFlowCoverage(ctx context.Context, opts Options, wan *wanJSON, byT map[time.Time]*wanPoint, polled map[time.Time]float64, exporters []netip.Addr, from, to time.Time) error {
	if opts.Flows == nil || len(exporters) == 0 {
		return nil
	}
	step := time.Duration(wan.StepSeconds) * time.Second
	type rates struct{ in, out float64 }
	sums := map[time.Time]rates{}
	for _, e := range exporters {
		res, err := opts.Flows.Bandwidth(ctx, flowdata.BandwidthQuery{From: from, To: to, Exporter: e, MaxPoints: flowMaxPoints(from, to, step)})
		if errors.Is(err, flowdata.ErrInvalidRange) || err == nil && res.Step != step {
			return nil
		}
		if err != nil {
			return err
		}
		for _, p := range res.Points {
			r := sums[p.Time.UTC()]
			sums[p.Time.UTC()] = rates{r.in + p.InboundBps, r.out + p.OutboundBps}
		}
	}
	for t, r := range sums {
		if p := byT[t]; p != nil {
			// Only the step in progress: a past step polled in part had an SNMP gap
			// while Flows kept counting the whole step.
			if c := polled[t]; c > 0 && c < 1 && !t.Add(step).Before(opts.Now()) {
				r = rates{r.in / c, r.out / c}
			}
			p.FlowInBps, p.FlowOutBps = r.in, r.out
		}
	}
	wan.Flows = true
	at := incompleteFrom(opts)
	wan.FlowsIncompleteFrom = &at
	return nil
}

// deviceStates gives each SNMP device's health and restarts in the last day, and the
// interface problems on any of them: named interfaces that are down, and interfaces
// with errors or discards in the last hour, worst first.
func deviceStates(ctx context.Context, opts Options, srcs []datasource.Status) ([]deviceHealthJSON, []interfaceProblemJSON, error) {
	is := opts.InterfaceCounters
	now := opts.Now()
	latest, err := is.LatestHealth(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	devs, problems := []deviceHealthJSON{}, []interfaceProblemJSON{}
	for _, src := range srcs {
		d := deviceHealthJSON{Source: src.ID, Name: src.Name, State: src.Health.State, Metrics: map[string]float64{}, Restarts: []time.Time{}}
		if h, ok := latest[src.ID]; ok {
			at := h.At
			d.At, d.Metrics = &at, h.Metrics
		}
		rs, err := is.Restarts(ctx, src.ID, now.Add(-24*time.Hour), now.Add(time.Minute))
		if err != nil {
			return nil, nil, err
		}
		for i := len(rs) - 1; i >= 0; i-- {
			d.Restarts = append(d.Restarts, rs[i])
		}
		devs = append(devs, d)

		ifs, err := is.SNMPInterfaces(ctx, src.ID)
		if err != nil {
			return nil, nil, err
		}
		counts, err := is.InterfacesNow(ctx, src.ID, now)
		if err != nil {
			return nil, nil, err
		}
		for _, i := range ifs {
			p := interfaceProblemJSON{Source: src.ID, SourceName: src.Name, IfIndex: i.IfIndex, Name: i.Name, Alias: i.Alias, Down: !i.Up && i.Alias != ""}
			if c, ok := counts[i.IfIndex]; ok {
				p.Errors, p.Discards = c.HourErrors, c.HourDiscards
			}
			if p.Down || p.Errors > 0 || p.Discards > 0 {
				problems = append(problems, p)
			}
		}
	}
	sort.SliceStable(problems, func(i, j int) bool {
		a, b := problems[i], problems[j]
		if a.Down != b.Down {
			return a.Down
		}
		return a.Errors+a.Discards > b.Errors+b.Discards
	})
	return devs, problems, nil
}
