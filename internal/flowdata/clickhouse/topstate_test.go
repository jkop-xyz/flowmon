package clickhouse

import (
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// A Flow written while the Top Remote IPs state of a day is being copied, into a period the
// state says is built and current, leaves that period stale.
func TestAFlowWrittenWhileTheTopStateIsSetStaysStale(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	fl := func(b uint64) flow.Flow { return revFlows(int(b), t0, 1)[0] }
	if err := s.Write(ctx, []flow.Flow{fl(1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildTopRemote(ctx, t0.Add(48*time.Hour), time.Minute); err != nil {
		t.Fatal(err)
	}
	states, err := s.TopRemoteState(ctx, day, day.Add(24*time.Hour))
	if err != nil || len(states) == 0 {
		t.Fatalf("no built period: %v, %v", states, err)
	}
	for _, st := range states {
		if st.Dirty {
			t.Fatalf("%+v is stale before the case begins", st)
		}
	}
	s.beforeStateApply = func() {
		if err := s.Write(ctx, []flow.Flow{fl(2)}); err != nil {
			t.Error(err)
		}
	}
	if err := s.SetTopRemoteState(ctx, day, day.Add(24*time.Hour), states); err != nil {
		t.Fatal(err)
	}
	got, _ := s.TopRemoteState(ctx, day, day.Add(24*time.Hour))
	stale := 0
	for _, st := range got {
		if st.Dirty {
			stale++
		}
	}
	if stale == 0 {
		t.Errorf("no period is stale after a Flow was written during the copy: %+v", got)
	}
}
