package reprocess

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

// fakeStore has one raw day holding one Flow.
type fakeStore struct{ release chan struct{} }

func (fakeStore) CountDay(context.Context, flowdata.Table, time.Time) (int64, error) { return 0, nil }
func (fakeStore) ImportDay(context.Context, flowdata.Table, time.Time, flowdata.Rows) error {
	return nil
}
func (fakeStore) DropDay(context.Context, flowdata.Table, time.Time) (bool, error) { return false, nil }
func (fakeStore) SumDay(context.Context, flowdata.Table, time.Time) ([]float64, error) {
	return nil, nil
}
func (fakeStore) Size(context.Context) (int64, error) { return 0, nil }
func (fakeStore) NewestReceived(context.Context) (time.Time, error) {
	return time.Time{}, nil
}

func (f fakeStore) Days(_ context.Context, tb flowdata.Table) ([]time.Time, error) {
	if tb != flowdata.TableFlows {
		return nil, nil
	}
	return []time.Time{time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)}, nil
}

func (f fakeStore) ExportDay(_ context.Context, _ flowdata.Table, _ time.Time, yield func([]flowdata.Row) error) error {
	<-f.release
	fl := flow.Flow{Exporter: netip.MustParseAddr("192.168.88.1")}
	return yield([]flowdata.Row{flowdata.FlowRow(&fl)})
}

func (f fakeStore) RewriteDay(ctx context.Context, tb flowdata.Table, day time.Time, rw flowdata.Rewrite) error {
	return f.ExportDay(ctx, tb, day, func(batch []flowdata.Row) error {
		_, err := rw.Rows(batch)
		return err
	})
}

func (fakeStore) ReplaceDay(context.Context, flowdata.Table, time.Time, flowdata.Rows) error {
	return nil
}

func (fakeStore) Follow(func([]flow.Flow)) func() { return func() {} }

func (fakeStore) RebuildDomainRollups(context.Context, netip.Addr, time.Time) error { return nil }
func (fakeStore) Compact(context.Context) error                                     { return nil }

func TestRunner(t *testing.T) {
	release := make(chan struct{})
	classified := 0
	r := New(fakeStore{release: release}, nil, func(*flow.Flow) { classified++ }, nil)
	exp := netip.MustParseAddr("192.168.88.1")
	from := time.Date(2026, 11, 11, 15, 0, 0, 0, time.UTC)
	if err := r.Start(exp, from); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(exp, from); err != ErrBusy {
		t.Errorf("second job: %v", err)
	}
	if !r.Status().Running {
		t.Error("should be running")
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for r.Status().Running && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	st := r.Status()
	if st.Running || st.Flows != 1 || st.DaysDone != 1 || !st.From.Equal(from.Truncate(24*time.Hour)) || classified != 1 || st.Error != "" {
		t.Errorf("status %+v, classified %d", st, classified)
	}
}

// While old Flow Data is deleted no job starts, and the last one's status stays.
func TestNoJobWhileFlowDataIsDeleted(t *testing.T) {
	r := New(fakeStore{}, nil, func(*flow.Flow) {}, nil)
	r.Hold = func() bool {
		if !r.Status().Running {
			t.Error("a prune that starts now wouldn't see the job")
		}
		return true
	}
	if err := r.Start(netip.MustParseAddr("192.168.88.1"), time.Now()); err != ErrPruning {
		t.Errorf("err = %v, want ErrPruning", err)
	}
	if st := r.Status(); st != (Status{}) {
		t.Errorf("status %+v", st)
	}
}
