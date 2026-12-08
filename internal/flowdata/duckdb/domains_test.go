package duckdb

import (
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
)

func domainsByPeer(t *testing.T, s *stores) map[string]string {
	t.Helper()
	rows, err := s.db.QueryContext(ctx, `SELECT peer || '@' || strftime(end_ts, '%H:%M'), domain FROM flows_20261118`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, d string
		if err := rows.Scan(&k, &d); err != nil {
			t.Fatal(err)
		}
		out[k] = d
	}
	return out
}

// Domains are kept through reprocessing.
func TestReprocessKeepsFilledDomains(t *testing.T) {
	s := open(t)
	if err := s.Write(ctx, []flow.Flow{mkFlow(flow.DirectionOutbound, t0, t0, 10)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FillDomains(ctx, t0.Add(-10*time.Minute), func(netip.Addr, netip.Addr, time.Time) string { return "dns.example" }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Reprocess(ctx, exporter, t0, func(*flow.Flow) {}, nil); err != nil {
		t.Fatal(err)
	}
	if d := domainsByPeer(t, s)["1.1.1.1@12:00"]; d != "dns.example" {
		t.Errorf("after reprocessing: %q", d)
	}
}
