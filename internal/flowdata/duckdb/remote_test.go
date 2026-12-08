package duckdb

import (
	"math"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

func remoteFlow(peer string, start, end time.Time, bytes uint64) flow.Flow {
	f := mkFlow(flow.DirectionOutbound, start, end, bytes)
	f.Peer, f.Dst = netip.MustParseAddr(peer), netip.MustParseAddr(peer)
	return f
}

func (s *Store) topRemoteRows(t *testing.T, gran string, p time.Time) (kept int, other, total float64) {
	t.Helper()
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE remote_ip <> ''), coalesce(sum(bytes_tx) FILTER (WHERE remote_ip = ''), 0), coalesce(sum(bytes_tx), 0)
		FROM top_remote WHERE granularity = ? AND period = ?`, gran, p).Scan(&kept, &other, &total)
	if err != nil {
		t.Fatal(err)
	}
	return
}

// Reprocessing marks every hour of its window to have its Top Remote IPs built again.
func TestReprocessMarksTopRemoteToBeBuiltAgain(t *testing.T) {
	s := open(t)
	if err := s.Write(ctx, []flow.Flow{remoteFlow("8.8.8.8", t0.Add(-30*time.Minute), t0.Add(30*time.Minute), 1000)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildTopRemote(ctx, t0.Add(3*time.Hour), 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Reprocess(ctx, exporter, t0, func(*flow.Flow) {}, nil); err != nil {
		t.Fatal(err)
	}
	// The window starts at the start of t0's UTC day: 00:00 to 13:00 are built again.
	if n, _ := s.BuildTopRemote(ctx, t0.Add(3*time.Hour), 5*time.Minute); n != 14 {
		t.Errorf("after reprocessing, rebuilt %d periods; want 14", n)
	}
}

func TestTopRemoteRetention(t *testing.T) {
	s := open(t)
	old := t0.Add(-10 * 24 * time.Hour)
	if err := s.Write(ctx, []flow.Flow{remoteFlow("8.8.8.8", old, old, 100)}); err != nil {
		t.Fatal(err)
	}
	// Nothing was built yet: retention builds the day before dropping its raw Flows.
	if _, err := s.ApplyRetention(ctx, flowdata.DefaultRetention(), t0, time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := s.sortedPeriods("day"); len(got) != 1 || !got[0].Equal(old.Truncate(24*time.Hour)) {
		t.Errorf("daily lists %v", got)
	}
	if _, _, total := s.topRemoteRows(t, "day", old.Truncate(24*time.Hour)); total != 100 {
		t.Errorf("daily total %v", total)
	}
	// Long ago, only daily lists answer.
	res, err := s.TopRemoteIPs(ctx, flowdata.RemoteQuery{From: old.Add(-24 * time.Hour), To: old.Add(24 * time.Hour), Now: t0.Add(100 * 24 * time.Hour)})
	if err != nil || res.Source != flowdata.SourceDay || len(res.Items) != 1 || res.RawFrom != nil {
		t.Errorf("long ago: %+v %v", res, err)
	}
	// Hourly lists go after 90 days.
	if err := s.Write(ctx, []flow.Flow{remoteFlow("8.8.8.8", t0, t0, 100)}); err != nil {
		t.Fatal(err)
	}
	s.BuildTopRemote(ctx, t0.Add(2*time.Hour), time.Minute)
	if len(s.sortedPeriods("hour")) == 0 {
		t.Fatal("no hourly lists")
	}
	if _, err := s.ApplyRetention(ctx, flowdata.DefaultRetention(), t0.Add(91*24*time.Hour), time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := s.sortedPeriods("hour"); len(got) != 0 {
		t.Errorf("hourly lists left: %v", got)
	}
}

func TestLateFlowsAreRebuiltAfterARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flows.duckdb")
	s, err := openAt2(t, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, []flow.Flow{remoteFlow("8.8.8.8", t0.Add(-30*time.Minute), t0.Add(-20*time.Minute), 1000)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildTopRemote(ctx, t0.Add(3*time.Hour), 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	// A late Flow for the built 11:00 hour arrives, and Flowmon restarts before the
	// next build: the in-memory mark is gone.
	late := remoteFlow("8.8.8.8", t0.Add(-40*time.Minute), t0.Add(-10*time.Minute), 500)
	late.Received = time.Now() // after the build; Flows carry when they arrived
	if err := s.Write(ctx, []flow.Flow{late}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = openAt2(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n, err := s.BuildTopRemote(ctx, t0.Add(3*time.Hour), 5*time.Minute)
	if err != nil || n != 1 {
		t.Fatalf("rebuilt %d periods, %v; want the hour (its day isn't over yet)", n, err)
	}
	if _, _, got := s.topRemoteRows(t, "hour", t0.Add(-time.Hour)); math.Abs(got-1500) > 1e-6 {
		t.Errorf("11:00 after the restart: %v, want 1500", got)
	}
	// Nothing new arrived since: a further restart builds nothing.
	s.Close()
	s, _ = openAt2(t, path)
	if n, _ := s.BuildTopRemote(ctx, t0.Add(3*time.Hour), 5*time.Minute); n != 0 {
		t.Errorf("rebuilt %d periods again", n)
	}
}
