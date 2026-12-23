package clickhouse

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
	"github.com/jkop-xyz/flowmon/internal/snmp"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

type movingTable struct{ n atomic.Uint64 }

// polls is how many polls the source gets: the last write has finished when the next waits.
const polls = 6

func (m *movingTable) Table(ctx context.Context) (snmp.Table, error) {
	n := m.n.Add(1)
	if n > polls {
		<-ctx.Done()
		return snmp.Table{}, ctx.Err()
	}
	return snmp.Table{Uptime: time.Duration(n) * time.Minute, Rows: map[uint32]snmp.IfRow{
		1: {Name: "ether1", Up: true, InOctets: n * 7_500_000},
	}}, nil
}
func (m *movingTable) Close() error { return nil }

type noInterfaces struct{}

func (noInterfaces) SaveInterfaces(context.Context, time.Time, []series.Interface) error { return nil }

// The SNMP source sends a batch again when its write failed, and the hour that landed
// before the minute failed is not counted a second time.
func TestSourceResendsABatchWhoseMinuteFailed(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	old := retryWait
	retryWait = time.Millisecond
	t.Cleanup(func() { retryWait = old })
	var failures atomic.Int32
	s.beforeInsert = func(table string) error {
		// The first batch's minute insert fails all its tries; the hour has landed by then.
		if table == string(flowdata.TableIfaceMinute) && failures.Add(1) <= insertTries {
			return context.DeadlineExceeded
		}
		return nil
	}
	tbl := &movingTable{}
	var mu sync.Mutex
	now := t0
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); now = now.Add(time.Minute); return now }
	k := snmp.NewSourceKind(snmp.SourceOptions{Writer: s, Interfaces: noInterfaces{}, Interval: 5 * time.Millisecond, Now: clock,
		Dial: func(snmp.Config) (snmp.TableReader, error) { return tbl, nil }})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		k.Run(runCtx, datasource.Source{ID: "sw1", Settings: datasource.Settings{"address": "192.0.2.2", "version": "v2c", "community": "public"}}, quiet{})
		close(done)
	}()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && tbl.n.Load() <= polls; time.Sleep(10 * time.Millisecond) {
	}
	cancel()
	<-done
	var minute, hour float64
	mins, _, err := s.InterfaceSeries(ctx, "sw1", 1, day, day.Add(23*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range mins {
		minute += p.InOctets
	}
	hours, _, err := s.InterfaceSeries(ctx, "sw1", 1, day, day.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range hours {
		hour += p.InOctets
	}
	if minute == 0 || minute != hour {
		t.Errorf("minutes count %v octets and hours %v; want the same traffic", minute, hour)
	}
}

type quiet struct{}

func (quiet) Succeeded(string) {}
func (quiet) Failed(error)     {}
func (quiet) Received(int)     {}
func (quiet) Warn([]string)    {}
