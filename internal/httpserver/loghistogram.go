package httpserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

const (
	// maxHistogramRange is the longest window the histogram counts, the time picker's longest.
	maxHistogramRange = 90 * 24 * time.Hour
	// defaultHistogramRange is the window when the query names no from.
	defaultHistogramRange = time.Hour
	// maxHistogramBars is the most steps the histogram has.
	maxHistogramBars = 120
)

// histogramSteps are the steps the histogram picks from. Each divides a day, so a step
// never straddles two of the Log Store's days.
var histogramSteps = []time.Duration{
	5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute,
	time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour,
}

// histogramStep is the shortest step that cuts the window into at most maxHistogramBars, counting
// the extra step an unaligned start adds: a minute for an hour, five for six hours, a day for 90 days.
func histogramStep(window time.Duration) time.Duration {
	for _, s := range histogramSteps {
		if window <= s*(maxHistogramBars-1) {
			return s
		}
	}
	return histogramSteps[len(histogramSteps)-1]
}

// logHistogramJSON is how many lines match per step, by severity. Step i starts at
// From + i×Step; a step with no lines counts 0.
type logHistogramJSON struct {
	// From is the start of the first step, the window's start rounded down to a step.
	From time.Time `json:"from"`
	// To is the end of the window.
	To time.Time `json:"to"`
	// Step is the length of a step, in seconds.
	Step int64 `json:"step"`
	// Series are the severities that have lines, most severe first.
	Series   []logSeverityCountsJSON `json:"series"`
	CutShort []string                `json:"cutShort"`
}

type logSeverityCountsJSON struct {
	Severity string  `json:"severity"`
	Counts   []int64 `json:"counts"`
}

// registerLogHistogram serves GET {prefix}/histogram: the lines matching the search's
// filters per step, by severity, for the chart above the Logs page's list. The step is
// picked from the window, which is at most 90 days. Like the count it reads day by day,
// newest first, and when the time limit hits it answers what it has with cutShort
// "timeout", so the newest steps are always counted.
func registerLogHistogram(rt *router, lr logRoutes, lim LogSearchLimits, opts Options) {
	rt.handle(lr.perm, "GET "+lr.prefix+"/histogram", func(w http.ResponseWriter, r *http.Request) {
		q, ok := logQueryOf(w, r, lr.links)
		if !ok {
			return
		}
		to := q.f.To
		if to.IsZero() {
			to = opts.Now()
		}
		from := q.f.From
		if from.IsZero() {
			from = to.Add(-defaultHistogramRange)
		}
		if to.Sub(from) > maxHistogramRange {
			from = to.Add(-maxHistogramRange)
		}
		q.f.From, q.f.To = from, to
		// A regex searches a shorter range; the chart spans only what was searched, so it shows no false zeros.
		searched := capRegexRange(&q.f, opts.Now(), lim.RegexMaxRange)
		from = q.f.From
		step := histogramStep(to.Sub(from))
		first := from.UTC().Truncate(step)
		bars := int((to.Sub(first) + step - 1) / step)

		ctx, cancel := context.WithTimeout(r.Context(), lim.Timeout)
		defer cancel()
		var counts [logstore.Debug + 1][]int64
		cut, err := eachDay(ctx, opts.LogStore.Engine, q.f, func(f logstore.Filter) error {
			got, err := opts.LogStore.Engine.CountBy(ctx, f, logstore.Group{Column: "severity"}, step)
			for _, g := range got {
				sev, bad := parseSeverity(g.Value)
				i := int(g.Start.Sub(first) / step)
				if bad != nil || i < 0 || i >= bars {
					continue
				}
				if counts[sev] == nil {
					counts[sev] = make([]int64, bars)
				}
				counts[sev][i] += g.Count
			}
			return err
		})
		if logEngineError(w, r, opts, "log histogram", err) {
			return
		}
		out := logHistogramJSON{From: first, To: to, Step: int64(step / time.Second), Series: []logSeverityCountsJSON{},
			CutShort: append(cutShortList(cut, searched), q.cut...)}
		for sev, c := range counts {
			if c != nil {
				out.Series = append(out.Series, logSeverityCountsJSON{logstore.Severity(sev).String(), c})
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
}

// eachDay calls fn with f cut to each of the Log Store's days it covers, newest first, and
// stops when ctx's deadline passes, which it reports as cut, not as an error.
func eachDay(ctx context.Context, eng logstore.Engine, f logstore.Filter, fn func(logstore.Filter) error) (cut bool, err error) {
	days, err := eng.Days(ctx)
	if err != nil {
		return false, err
	}
	for i := len(days) - 1; i >= 0; i-- {
		start, end := days[i], days[i].Add(24*time.Hour)
		if (!f.To.IsZero() && !start.Before(f.To)) || !end.After(f.From) {
			continue
		}
		day := f
		day.From, day.To = start, end
		if !f.From.IsZero() && f.From.After(start) {
			day.From = f.From
		}
		if !f.To.IsZero() && f.To.Before(end) {
			day.To = f.To
		}
		err := fn(day)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
	}
	return false, nil
}
