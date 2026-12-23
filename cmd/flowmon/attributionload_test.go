package main

import (
	"context"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/rollup"
)

// queryStore is Flow Data that holds DNS Queries.
type queryStore struct {
	flowdata.Store
	queries []flowdata.DNSQuery
}

func (s queryStore) DNSQueries(_ context.Context, from, to time.Time, _ int) ([]flowdata.DNSQuery, error) {
	var out []flowdata.DNSQuery
	for _, q := range s.queries {
		if !q.Time.Before(from) && q.Time.Before(to) {
			out = append(out, q)
		}
	}
	return out, nil
}

// The longest Flow, which followed a lookup a day before it started, ends right after
// Flowmon was started again.
func TestAFlowUnderWayAcrossARestartKeepsItsDomain(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	client, server := netip.MustParseAddr("192.168.88.44"), netip.MustParseAddr("198.51.100.7")
	start := now.Add(-rollup.MaxSpread)
	st := queryStore{queries: []flowdata.DNSQuery{{Time: start.Add(-domains.Window), Client: client, Name: "video.example", Answers: []netip.Addr{server}}}}
	a := domains.NewAttributor()
	loadLookups(t.Context(), slog.New(slog.DiscardHandler), st, a, now)
	if got := a.Name(client, server, start); got != "video.example" {
		t.Errorf("the Flow is named %q", got)
	}
}
