package notify

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// maxPreviewSubjects bounds how many counted values a log Preview follows, the ones with
// the most lines first, so a field with a different value on every line can't use all memory.
const maxPreviewSubjects = 1000

// previewLogs runs a log Rule over the last PreviewRange of Log Lines, as the detector
// would have: one grouped count per minute, then the same steps.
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
	to := e.now().Add(-LogLag).UTC().Truncate(time.Minute)
	from := to.Add(-PreviewRange)
	begin := from.Add(-spec.window())
	n := int(to.Sub(begin) / time.Minute)
	out := Preview{Sentence: spec.sentence(), From: from, To: to, Fires: []PreviewFire{}}

	f := spec.filter
	f.From, f.To = begin, to
	counts, err := e.logs.CountBy(ctx, f, spec.by, time.Minute)
	if err != nil {
		return Preview{}, err
	}
	totals := map[string]int64{}
	for _, c := range counts {
		totals[spec.subjectOf(c.Value)] += c.Count
	}
	keep := make([]string, 0, len(totals))
	for subject, total := range totals {
		if total > int64(spec.limit) {
			keep = append(keep, subject)
		}
	}
	slices.SortFunc(keep, func(a, b string) int { return int(totals[b] - totals[a]) })
	keep = keep[:min(len(keep), maxPreviewSubjects)]
	series := make(map[string][]float64, len(keep))
	for _, subject := range keep {
		series[subject] = make([]float64, n)
	}
	for _, c := range counts {
		if vals, ok := series[spec.subjectOf(c.Value)]; ok {
			if i := int(c.Start.Sub(begin) / time.Minute); i >= 0 && i < n {
				vals[i] += float64(c.Count)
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
	out.fill(fires, func(subject string) string {
		if subject == LogSubject && spec.per == "none" {
			return "All matching lines"
		}
		return subject
	})
	return out, nil
}

func formatLines(n int64) string {
	if n == 1 {
		return "1 line"
	}
	return strconv.FormatInt(n, 10) + " lines"
}
