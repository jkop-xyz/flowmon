package httpserver

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

func (s *logServer) histogram(c *client, q url.Values) (int, logHistogramJSON) {
	s.t.Helper()
	w := c.do("GET", "/api/logs/histogram?"+q.Encode(), "")
	var out logHistogramJSON
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			s.t.Fatalf("%s: %v", w.Body.String(), err)
		}
	}
	return w.Code, out
}

func TestHistogramStepGivesAboutAHundredBars(t *testing.T) {
	for window, want := range map[time.Duration]time.Duration{
		5 * time.Minute:     5 * time.Second,
		15 * time.Minute:    10 * time.Second,
		time.Hour:           time.Minute,
		2 * time.Hour:       2 * time.Minute,
		6 * time.Hour:       5 * time.Minute,
		24 * time.Hour:      15 * time.Minute,
		7 * 24 * time.Hour:  2 * time.Hour,
		30 * 24 * time.Hour: 12 * time.Hour,
		90 * 24 * time.Hour: 24 * time.Hour,
	} {
		if got := histogramStep(window); got != want {
			t.Errorf("%v: step %v, want %v", window, got, want)
		}
	}
}

func TestLogHistogramCountsPerStepBySeverity(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	to := s.now.Truncate(time.Minute)
	from := to.Add(-time.Hour)
	line := func(at time.Time, host string, sev logstore.Severity) logstore.LogLine {
		return logstore.LogLine{Time: at, Source: "ds-otlp", Host: host, App: "app", Severity: sev, Message: "m"}
	}
	s.append(
		line(from, "mail", logstore.Error), // the window's first moment is in it
		line(from.Add(30*time.Second), "mail", logstore.Info),
		line(from.Add(5*time.Minute), "pod1", logstore.Info),
		line(from.Add(5*time.Minute+time.Second), "mail", logstore.Warning),
		line(to.Add(-time.Second), "mail", logstore.Info),
		line(to, "mail", logstore.Critical),                  // the window's end is not
		line(from.Add(-time.Second), "mail", logstore.Error), // nor is just before it
		logstore.LogLine{Time: from.Add(time.Minute), Source: logstore.FlowmonSource, Host: "flowmon", Severity: logstore.Error, Message: "own"},
	)
	q := url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}

	code, h := s.histogram(s.operator, q)
	if code != http.StatusOK {
		t.Fatalf("operator: %d", code)
	}
	if h.Step != 60 || !h.From.Equal(from) || len(h.CutShort) != 0 {
		t.Fatalf("step %d from %v cut %v, want a minute from %v", h.Step, h.From, h.CutShort, from)
	}
	want := map[string]map[int]int64{"error": {0: 1}, "warning": {5: 1}, "info": {0: 1, 5: 1, 59: 1}}
	assertHistogram(t, "operator", h, []string{"error", "warning", "info"}, 60, want)

	// The filters apply, Flowmon's own lines are for system:logs, and the severity filter keeps the more severe.
	q.Set("host", "mail")
	_, h = s.histogram(s.operator, q)
	assertHistogram(t, "host", h, []string{"error", "warning", "info"}, 60, map[string]map[int]int64{"error": {0: 1}, "warning": {5: 1}, "info": {0: 1, 59: 1}})
	q.Del("host")
	q.Set("severity", "warning")
	_, h = s.histogram(s.operator, q)
	assertHistogram(t, "warning", h, []string{"error", "warning"}, 60, map[string]map[int]int64{"error": {0: 1}, "warning": {5: 1}})
	_, h = s.histogram(s.admin, q)
	assertHistogram(t, "admin", h, []string{"error", "warning"}, 60, map[string]map[int]int64{"error": {0: 1, 1: 1}, "warning": {5: 1}})

	if code, _ := s.histogram(s.viewer, q); code != http.StatusForbidden {
		t.Errorf("viewer: %d, want 403", code)
	}
	if code, _ := s.histogram(s.operator, url.Values{"severity": {"loud"}}); code != http.StatusBadRequest {
		t.Errorf("bad severity: %d, want 400", code)
	}
}

// A window longer than 90 days is cut to its newest 90; with no window it is the last hour.
func TestLogHistogramWindowIsCapped(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{})
	s.append(logstore.LogLine{Time: s.now.Add(-100 * 24 * time.Hour), Source: "ds", Severity: logstore.Info, Message: "old"},
		logstore.LogLine{Time: s.now.Add(-10 * time.Minute), Source: "ds", Severity: logstore.Info, Message: "new"})
	_, h := s.histogram(s.operator, url.Values{"from": {s.now.Add(-200 * 24 * time.Hour).Format(time.RFC3339)}, "to": {s.now.Format(time.RFC3339)}})
	if h.Step != 24*3600 || h.From.Before(s.now.Add(-91*24*time.Hour)) || len(h.Series) != 1 || sum(h.Series[0].Counts) != 1 || len(h.Series[0].Counts) > maxHistogramBars {
		t.Errorf("200 days: step %d from %v series %+v", h.Step, h.From, h.Series)
	}
	_, h = s.histogram(s.operator, url.Values{})
	if h.Step != 60 || !h.To.Equal(s.now) || len(h.Series) != 1 || sum(h.Series[0].Counts) != 1 {
		t.Errorf("no window: step %d to %v series %+v", h.Step, h.To, h.Series)
	}
}

// A regex searches only the newest RegexMaxRange, so the chart spans only that: no false zeros before it.
func TestLogHistogramSpansOnlyARegexSearchedRange(t *testing.T) {
	s := newLogServer(t, LogSearchLimits{RegexMaxRange: 24 * time.Hour})
	for d := range 7 {
		s.append(logstore.LogLine{Time: s.now.Add(-time.Duration(d)*24*time.Hour - time.Hour), Source: "ds", Severity: logstore.Info, Message: "boom"})
	}
	q := url.Values{"from": {s.now.Add(-7 * 24 * time.Hour).Format(time.RFC3339)}, "to": {s.now.Format(time.RFC3339)}, "regex": {"bo+m"}}
	_, h := s.histogram(s.operator, q)
	if !slices.Contains(h.CutShort, cutShortRegexRange) || h.From.Before(s.now.Add(-25*time.Hour)) || h.Step != 15*60 {
		t.Errorf("regex: cut %v from %v step %d, want regexRange from the last day at 15 min", h.CutShort, h.From, h.Step)
	}
}

// However the window's start falls, the chart never has more than maxHistogramBars steps.
func TestLogHistogramStepsStayWithinTheCap(t *testing.T) {
	for _, window := range []time.Duration{time.Hour, 2*time.Hour - time.Second, 6*time.Hour + 7*time.Second, 90 * 24 * time.Hour} {
		step := histogramStep(window)
		for _, off := range []time.Duration{0, time.Second, step - time.Second} {
			from := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).Add(off)
			first := from.Truncate(step)
			if bars := int((from.Add(window).Sub(first) + step - 1) / step); bars > maxHistogramBars {
				t.Errorf("%v from +%v: %d steps of %v", window, off, bars, step)
			}
		}
	}
}

func sum(xs []int64) (n int64) {
	for _, x := range xs {
		n += x
	}
	return n
}

// assertHistogram checks the order of the series and every count, the zeros included.
func assertHistogram(t *testing.T, name string, h logHistogramJSON, order []string, bars int, want map[string]map[int]int64) {
	t.Helper()
	var got []string
	for _, s := range h.Series {
		got = append(got, s.Severity)
		if len(s.Counts) != bars {
			t.Errorf("%s: %s has %d steps, want %d", name, s.Severity, len(s.Counts), bars)
			continue
		}
		for i, n := range s.Counts {
			if n != want[s.Severity][i] {
				t.Errorf("%s: %s step %d = %d, want %d", name, s.Severity, i, n, want[s.Severity][i])
			}
		}
	}
	if !slices.Equal(got, order) {
		t.Errorf("%s: series %v, want %v", name, got, order)
	}
}
