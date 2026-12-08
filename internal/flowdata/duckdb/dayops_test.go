package duckdb

import (
	"reflect"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
)

// fill gives every Table some data on t0's day.
func fill(t *testing.T, s *stores) {
	t.Helper()
	f := remoteFlow("8.8.8.8", t0.Add(-30*time.Minute), t0.Add(-20*time.Minute), 1000)
	f.LocalMAC = phoneMAC
	if err := s.Write(ctx, []flow.Flow{f, mkFlow(flow.DirectionOutbound, t0, t0, 500)}); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteDNS(ctx, []flowdata.DNSQuery{dnsQuery(t0, "192.168.10.44", "example.com", "1.2.3.4")}); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteInterfaces(ctx, t0, []series.Interface{{Source: "sw1", IfIndex: 1, Name: "ether1", Up: true}},
		[]series.InterfaceSample{{Source: "sw1", IfIndex: 1, At: t0, Seconds: 60, InOctets: 100, OutOctets: 10}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteHealth(ctx, series.Health{Source: "ap", At: t0, Boot: t0.Add(-time.Hour), Metrics: map[string]float64{"cpu": 10}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	// Domain Rollups and Top Remote IPs are built after their delay.
	if _, err := s.BuildDomainRollups(ctx, t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildDomainRollups(ctx, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildTopRemote(ctx, t0.Add(36*time.Hour), time.Minute); err != nil {
		t.Fatal(err)
	}
}

func export(t *testing.T, s *stores, tb flowdata.Table, day time.Time) []flowdata.Row {
	t.Helper()
	var rows []flowdata.Row
	if err := s.ExportDay(ctx, tb, day, func(b []flowdata.Row) error { rows = append(rows, b...); return nil }); err != nil {
		t.Fatal(err)
	}
	return rows
}

func stream(rows []flowdata.Row) flowdata.Rows {
	return func(yield func([]flowdata.Row) error) error { return yield(rows) }
}

func TestDaysMoveBetweenStores(t *testing.T) {
	from, to := open(t), open(t)
	fill(t, from)
	day := t0.Truncate(24 * time.Hour)
	for _, tb := range flowdata.Tables {
		days, err := from.Days(ctx, tb)
		if err != nil {
			t.Fatal(tb, err)
		}
		if len(days) == 0 {
			t.Errorf("%s: no days", tb)
			continue
		}
		for _, d := range days {
			rows := export(t, from, tb, d)
			if n, _ := from.CountDay(ctx, tb, d); int(n) != len(rows) {
				t.Errorf("%s %v: count %d, exported %d", tb, d, n, len(rows))
			}
			for _, r := range rows {
				if len(r) != len(flowdata.Columns(tb)) {
					t.Fatalf("%s: %d values, %d columns", tb, len(r), len(flowdata.Columns(tb)))
				}
			}
			if len(rows) == 0 {
				continue
			}
			if err := to.ImportDay(ctx, tb, d, stream(rows)); err != nil {
				t.Fatal(tb, err)
			}
			if n, _ := to.CountDay(ctx, tb, d); int(n) != len(rows) {
				t.Errorf("%s %v: copied %d of %d", tb, d, n, len(rows))
			}
		}
	}
	if err := to.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	// What the screens answer is the same.
	q := flowdata.TopQuery{Dimension: flowdata.TopLocalHosts, From: day, To: day.Add(24 * time.Hour)}
	a, _ := from.Top(ctx, q)
	b, _ := to.Top(ctx, q)
	if !reflect.DeepEqual(a, b) || len(a.Items) == 0 {
		t.Errorf("Top differs after the copy:\n%+v\n%+v", a, b)
	}
	fq := flowdata.FlowQuery{From: day, To: day.Add(24 * time.Hour), Limit: 10}
	fa, _ := from.Flows(ctx, fq)
	fb, _ := to.Flows(ctx, fq)
	if fa.Total != fb.Total || fa.Total != 2 {
		t.Errorf("Flows %d and %d, want 2", fa.Total, fb.Total)
	}
}

func TestReplaceAndDropDay(t *testing.T) {
	s := open(t)
	fill(t, s)
	day := t0.Truncate(24 * time.Hour)
	for _, tb := range flowdata.Tables {
		before := export(t, s, tb, day)
		if len(before) == 0 {
			continue
		}
		// Replacing with the same rows changes nothing; with none, empties the day.
		if err := s.ReplaceDay(ctx, tb, day, stream(before)); err != nil {
			t.Fatal(tb, err)
		}
		if n, _ := s.CountDay(ctx, tb, day); int(n) != len(before) {
			t.Errorf("%s: replaced with itself: %d rows, was %d", tb, n, len(before))
		}
		if err := s.ReplaceDay(ctx, tb, day, stream(nil)); err != nil {
			t.Fatal(tb, err)
		}
		if n, _ := s.CountDay(ctx, tb, day); n != 0 {
			t.Errorf("%s: replaced with nothing: %d rows", tb, n)
		}
	}
	// Dropping a day of raw Flows builds its Top Remote IPs list first.
	fill2 := remoteFlow("1.1.1.1", t0.Add(-5*time.Minute), t0.Add(-4*time.Minute), 700)
	if err := s.Write(ctx, []flow.Flow{fill2}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.DropDay(ctx, flowdata.TableFlows, day); err != nil || !ok {
		t.Fatalf("drop: %v %v", ok, err)
	}
	if n, _ := s.CountDay(ctx, flowdata.TableFlows, day); n != 0 {
		t.Errorf("%d raw Flows left", n)
	}
	if n, _ := s.CountDay(ctx, flowdata.TableTopRemoteDay, day); n == 0 {
		t.Error("the day's Top Remote IPs weren't built before its Flows went")
	}
	if ok, _ := s.DropDay(ctx, flowdata.TableFlows, day); ok {
		t.Error("dropping a day twice says it dropped something")
	}
}
