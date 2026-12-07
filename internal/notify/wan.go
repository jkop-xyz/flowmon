package notify

import (
	"context"
	"time"
)

// WANPoint is the WAN's rate in one minute, summed over its Interfaces.
type WANPoint struct {
	T time.Time
	// InBps is download, OutBps upload, in bits per second.
	InBps, OutBps float64
}

// WANLoad is the WAN as the Overview's WAN load chart reads it.
type WANLoad struct {
	Points []WANPoint
	// DownBps and UpBps are the line speed the load is measured against: the one set in
	// Settings, else the Interfaces' speed. Zero when neither is known.
	DownBps, UpBps uint64
}

// WANReader returns the WAN's per-minute load in [from, to), from SNMP Interface Counters,
// or nil when no WAN Interface is known. A range of 12 hours or less keeps one point per
// minute.
type WANReader func(ctx context.Context, from, to time.Time) (*WANLoad, error)

// wanChunk is the longest range read at once, so points stay one per minute.
const wanChunk = 12 * time.Hour

// Reasons a WAN Rule can't measure anything, shown on its card.
const (
	problemNoWAN  = "No WAN Interface is set on an SNMP Data Source, so there is nothing to measure. The Rule records nothing."
	problemNoLine = "No line speed is set, and the WAN Interface doesn't report one. Set it in Settings. The Rule records nothing."
)

// wanValues returns n per-minute values from from for a Rule read from the WAN counters:
// the load in percent of line speed for Line busy, else bytes in the minute in the Rule's
// direction. problem says why there is nothing to measure.
func wanValues(ctx context.Context, read WANReader, s thresholdSpec, from time.Time, n int) (vals []float64, problem string, err error) {
	if read == nil {
		return nil, problemNoWAN, nil
	}
	vals = make([]float64, n)
	to := from.Add(time.Duration(n) * time.Minute)
	for lo := from; lo.Before(to); lo = lo.Add(wanChunk) {
		hi := lo.Add(wanChunk)
		if hi.After(to) {
			hi = to
		}
		w, err := read(ctx, lo, hi)
		if err != nil {
			return nil, "", err
		}
		if w == nil {
			return nil, problemNoWAN, nil
		}
		if s.wanPercent && w.DownBps == 0 && w.UpBps == 0 {
			return nil, problemNoLine, nil
		}
		for _, p := range w.Points {
			i := int(p.T.Sub(from) / time.Minute)
			if p.T.Before(from) || i >= n {
				continue
			}
			switch {
			case s.wanPercent:
				var load float64
				if w.DownBps > 0 {
					load = p.InBps / float64(w.DownBps)
				}
				if w.UpBps > 0 {
					load = max(load, p.OutBps/float64(w.UpBps))
				}
				vals[i] = load * 100
			case s.direction == "download":
				vals[i] = p.InBps * 60 / 8
			case s.direction == "upload":
				vals[i] = p.OutBps * 60 / 8
			default:
				vals[i] = (p.InBps + p.OutBps) * 60 / 8
			}
		}
	}
	return vals, "", nil
}
