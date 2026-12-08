package duckdb

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// TestSearchSpeedOn5MLines is the acceptance measurement of #217: a text search over 24
// hours of a 7-day, 5-million-line Log Store. It is slow to set up, so it runs only with
// FLOWMON_LOG_BENCH=1:
//
// FLOWMON_LOG_BENCH_THREADS limits DuckDB's threads.
//
//	FLOWMON_LOG_BENCH=1 TMPDIR=/some/scratch go test ./internal/logstore/duckdb -run SearchSpeed -v -timeout 30m
func TestSearchSpeedOn5MLines(t *testing.T) {
	if os.Getenv("FLOWMON_LOG_BENCH") == "" {
		t.Skip("set FLOWMON_LOG_BENCH=1 to run")
	}
	const total = 5_000_000
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "logs.duckdb")
	threads, _ := strconv.Atoi(os.Getenv("FLOWMON_LOG_BENCH_THREADS"))
	e, err := Open(ctx, path, Options{Threads: threads})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()

	end := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	start := end.Add(-7 * 24 * time.Hour)
	step := end.Sub(start) / total
	rng := rand.New(rand.NewPCG(1, 2))
	hosts := []string{"pod1", "pod2", "mail", "router", "nas", "web1", "web2", "db1"}
	apps := []string{"caddy", "stalwart", "systemd", "sshd", "podman", "postgres"}
	verbs := []string{"accepted connection from", "closed session for", "request served to", "timeout talking to", "retrying upstream", "cache miss for"}
	loadStart := time.Now()
	batch := make([]logstore.LogLine, 0, 10_000)
	for i := range total {
		ip := fmt.Sprintf("192.0.2.%d", rng.IntN(250)+1)
		msg := fmt.Sprintf("%s %s port %d user%d bytes=%d id=%08x", verbs[rng.IntN(len(verbs))], ip, rng.IntN(65535), rng.IntN(500), rng.IntN(1<<20), rng.Uint32())
		if i%250_000 == 7 {
			msg += " needle-" + fmt.Sprint(i) // rare, so a text search returns a handful of lines
		}
		batch = append(batch, logstore.LogLine{Time: start.Add(time.Duration(i) * step), Received: start.Add(time.Duration(i) * step),
			Source: "ds-journal", Host: hosts[rng.IntN(len(hosts))], App: apps[rng.IntN(len(apps))],
			Severity: logstore.Severity(rng.IntN(8)), Message: msg, Fields: map[string]string{"remoteIp": ip}})
		if len(batch) == cap(batch) {
			if err := e.Append(ctx, batch); err != nil {
				t.Fatal(err)
			}
			batch = batch[:0]
		}
	}
	t.Logf("loaded %d lines in %s", total, time.Since(loadStart).Round(time.Second))
	d, _ := e.Disk(ctx)
	days, _ := e.Days(ctx)
	t.Logf("%d day tables, %d MB used", len(days), d.Used>>20)

	// Reopen, so no query benefits from what loading left in DuckDB's caches.
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if e, err = Open(ctx, path, Options{Threads: threads}); err != nil {
		t.Fatal(err)
	}
	day := logstore.Filter{From: end.Add(-24 * time.Hour), To: end}
	run := func(name string, f logstore.Filter) {
		var times []time.Duration
		var n int
		var scanned int64
		for range 7 {
			t0 := time.Now()
			p, err := e.Search(ctx, f, "")
			if err != nil {
				t.Fatal(err)
			}
			times = append(times, time.Since(t0))
			n, scanned = len(p.Lines), p.Scanned
		}
		cold := times[0]
		slices.Sort(times)
		t.Logf("%-34s first %-8s median %-8s max %-8s (%d lines returned, %d scanned)", name, cold.Round(time.Millisecond), times[len(times)/2].Round(time.Millisecond), times[len(times)-1].Round(time.Millisecond), n, scanned)
	}
	with := func(mod func(*logstore.Filter)) logstore.Filter { f := day; mod(&f); return f }
	run("text, rare word (few hits)", with(func(f *logstore.Filter) { f.Text = "NEEDLE-" }))
	run("text, common word (page fills)", with(func(f *logstore.Filter) { f.Text = "timeout talking" }))
	run("text, no hit (full scan)", with(func(f *logstore.Filter) { f.Text = "no such text" }))
	run("regex, 24h", with(func(f *logstore.Filter) { f.Regex = `needle-\d+7$` }))
	run("text + host + severity", with(func(f *logstore.Filter) {
		f.Text, f.Hosts = "retrying", []string{"mail"}
		s := logstore.Warning
		f.AtLeast = &s
	}))
	run("field remoteIp, 24h", with(func(f *logstore.Filter) { f.Fields = map[string]string{"remoteIp": "192.0.2.7"} }))
	t0 := time.Now()
	if _, err := e.Facets(ctx, day, 50); err != nil {
		t.Fatal(err)
	}
	t.Logf("%-34s %s", "facets, 24h", time.Since(t0).Round(time.Millisecond))
}
