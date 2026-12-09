package notify

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
)

// TestLogRulesPerMinuteCost measures what 20 log Rules add each minute on a large Log Store.
// It is off unless FLOWMON_LOGRULE_PERF_LINES is set, to the number of lines to generate:
//
//	FLOWMON_LOGRULE_PERF_LINES=5000000 FLOWMON_LOGRULE_PERF_DAYS=1 go test ./internal/notify -run LogRulesPerMinuteCost -v -timeout 30m
//
// The lines are Stalwart-like and spread over the days ending 30 minutes after the first evaluation. The target is under 200 ms.
func TestLogRulesPerMinuteCost(t *testing.T) {
	total, _ := strconv.Atoi(os.Getenv("FLOWMON_LOGRULE_PERF_LINES"))
	if total == 0 {
		t.Skip("set FLOWMON_LOGRULE_PERF_LINES to run")
	}
	days, _ := strconv.Atoi(os.Getenv("FLOWMON_LOGRULE_PERF_DAYS"))
	days = max(days, 1)
	ctx := context.Background()
	r := newRig(t, "", newSink(t, 200))
	eng, err := logduckdb.Open(ctx, filepath.Join(t.TempDir(), "logs.duckdb"), logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	r.eng.logs = eng

	now := time.Date(2026, 12, 7, 12, 0, 30, 0, time.UTC)
	r.clock.Advance(now.Sub(r.clock.Now()))
	span := time.Duration(days) * 24 * time.Hour
	start := now.Add(30*time.Minute - span) // the lines run past the 30 minutes measured
	step := span / time.Duration(total)
	apps := []struct{ host, app, unit string }{{"mail", "stalwart", ""}, {"pod1", "caddy", "caddy.service"}, {"pod1", "sshd", "sshd.service"}, {"pod2", "systemd", "podman.service"}}
	events := []string{"auth.failed", "delivery.delivered", "smtp.session", "http.request", "dns.query"}
	began := time.Now()
	batch := make([]logstore.LogLine, 0, 100_000)
	flush := func() {
		if err := eng.Append(ctx, batch); err != nil {
			t.Fatal(err)
		}
		batch = batch[:0]
	}
	for i := range total {
		a := apps[i%len(apps)]
		sev := logstore.Info
		if i%50 == 0 {
			sev = logstore.Error
		}
		ip := fmt.Sprintf("198.51.100.%d", i%200)
		if i%3 == 0 {
			ip = fmt.Sprintf("192.0.2.%d", i%250)
		}
		batch = append(batch, logstore.LogLine{Time: start.Add(time.Duration(i) * step), Source: "otlp", Host: a.host, App: a.app, Unit: a.unit, Severity: sev,
			Message: "session " + strconv.Itoa(i) + " from " + ip, Fields: map[string]string{"event": events[i%len(events)], "remoteIp": ip, "listenerId": "smtp"}})
		if len(batch) == cap(batch) {
			flush()
		}
	}
	flush()
	t.Logf("generated %d lines over %d day(s) in %s", total, days, time.Since(began).Round(time.Second))

	filters := []map[string]string{
		{"filter": "field=event%3Dauth.failed", "per": "field", "per_field": "remoteIp", "count": "10"},
		{"filter": "severity=error", "per": "source", "count": "5"},
		{"filter": "severity=error", "per": "host", "count": "5"},
		{"filter": "severity=error&unit=caddy.service", "per": "unit", "count": "5"},
		{"filter": "q=failed", "per": "none", "count": "100"},
		{"filter": "field=event%3Ddns.query&host=pod2", "per": "none", "count": "100"},
		{"filter": "regex=session+1[0-9]%2B+from", "per": "host", "count": "1000"},
	}
	for i := range 20 {
		p := cloneParams(filters[i%len(filters)])
		p["window"], p["window_unit"] = "5", "minutes"
		if _, err := r.eng.CreateRule(ctx, RuleCreate{Template: TemplateLogMatch, Params: p, Recipients: r.channelIDs()}); err != nil {
			t.Fatal(err)
		}
	}
	det := &LogsDetector{State: r.store, Emit: r.eng, Rules: r.store, Logs: eng}
	var cost []time.Duration
	for m := range 30 {
		at := now.Add(time.Duration(m) * time.Minute)
		r.clock.Advance(at.Sub(r.clock.Now()))
		began := time.Now()
		if err := det.Check(ctx, at); err != nil {
			t.Fatal(err)
		}
		cost = append(cost, time.Since(began))
		if m == 0 {
			page, _ := r.eng.Events(ctx, EventQuery{Limit: 1}, LinkAccess{})
			t.Logf("the first minute recorded %d Events", page.Total)
		}
	}
	t.Logf("in order: %v", cost[:6])
	slices.Sort(cost)
	t.Logf("20 rules, %d lines, %d day(s): evaluation minutes sorted: min %s median %s p90 %s max %s", total, days,
		cost[0], cost[len(cost)/2], cost[len(cost)*9/10], cost[len(cost)-1])
}

func cloneParams(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}
