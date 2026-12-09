package notify

import (
	"context"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// maxPreviewSubjects bounds how many values a log Preview follows. The Log Store picks the
// busiest ones, so a field with a different value on every line can't use all memory.
const maxPreviewSubjects = 1000

// previewLogs runs a log Rule over the last PreviewRange of Log Lines, as the detector
// would have: the Log Store picks the values that were ever over the limit, one grouped
// count per minute follows only those, and the same steps run on them.
func (e *Engine) previewLogs(ctx context.Context, in PreviewInput) (Preview, error) {
	spec, _, err := parseLog(in.Template, in.Params)
	if err != nil {
		return Preview{}, err
	}
	if e.logs == nil {
		return Preview{}, ErrNoPreview
	}
	cooldown := DefaultCooldown
	if in.CooldownSeconds != nil {
		if cooldown, err = cooldownOf(*in.CooldownSeconds); err != nil {
			return Preview{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, logPreviewTimeout)
	defer cancel()
	to := e.now().Add(-LogLag).UTC().Truncate(time.Minute)
	from := to.Add(-PreviewRange)
	begin := from.Add(-spec.window())
	n := int(to.Sub(begin) / time.Minute)
	out := Preview{Sentence: spec.sentence(e.sourceName), From: from, To: to, Fires: []PreviewFire{}}

	f := spec.filter
	f.From, f.To = begin, to
	// A value can only be over the limit in a window if it is over it in the whole range.
	top, err := e.logs.TopBy(ctx, f, spec.by, int64(spec.limit), maxPreviewSubjects)
	if err != nil {
		return Preview{}, err
	}
	series := make(map[string][]float64, len(top.Values))
	if len(top.Values) > 0 {
		by := spec.by
		for _, v := range top.Values {
			series[v.Value] = make([]float64, n)
			by.Only = append(by.Only, v.Value)
		}
		if spec.per == "none" {
			by.Only = nil
		}
		counts, err := e.logs.CountBy(ctx, f, by, time.Minute)
		if err != nil {
			return Preview{}, err
		}
		for _, c := range counts {
			if vals, ok := series[c.Value]; ok {
				if i := int(c.Start.Sub(begin) / time.Minute); i >= 0 && i < n {
					vals[i] += float64(c.Count)
				}
			}
		}
	}

	// Data since: when any line of the Log Store, whatever it matches, starts in the range.
	present, err := e.logs.CountBy(ctx, logstore.Filter{From: from, To: to, ExcludeSources: spec.filter.ExcludeSources}, logstore.Group{}, time.Hour)
	if err != nil {
		return Preview{}, err
	}
	if len(present) > 0 {
		t := present[0].Start
		if t.Before(from) {
			t = from
		}
		out.DataSince = &t
	}

	thr := thresholdSpec{minutes: spec.minutes, limit: float64(spec.limit)}
	fires := previewFires(thr, series, begin, n, cooldown, func(v float64) string { return formatLines(int64(v)) })
	out.fill(fires, func(value string) string {
		if spec.per == "none" {
			return "All matching lines"
		}
		return spec.label(value, e.sourceName)
	})
	return out, nil
}

// logPreviewTimeout is how long a log Preview may run, as long as a log search may.
const logPreviewTimeout = 10 * time.Second

func formatLines(n int64) string {
	if n == 1 {
		return "1 line"
	}
	return strconv.FormatInt(n, 10) + " lines"
}
