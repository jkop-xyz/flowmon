package clickhouse

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/series"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

// failing makes every insert into table fail until the returned function is called.
func failing(t *testing.T, s *Store, table flowdata.Table) (heal func()) {
	t.Helper()
	old := retryWait
	retryWait = time.Millisecond
	t.Cleanup(func() { retryWait = old })
	fail := true
	s.beforeInsert = func(name string) error {
		if fail && name == string(table) {
			return errors.New("memory limit exceeded")
		}
		return nil
	}
	return func() { fail = false }
}

func count(t *testing.T, s *Store, tb flowdata.Table) int64 {
	t.Helper()
	n, err := s.CountDay(ctx, tb, day)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHealthIsWrittenWhenTheHourInsertFailedOnce(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	heal := failing(t, s, flowdata.TableHealthHour)
	h := series.Health{Source: "ap", At: t0.Add(10 * time.Second), Metrics: map[string]float64{"cpu": 10, "load": 1}}
	if err := s.WriteHealth(ctx, h); err == nil {
		t.Fatal("the failing insert went unreported")
	}
	if n := count(t, s, flowdata.TableHealthMinute); n != 0 {
		t.Fatalf("%d minute rows without their hour", n)
	}
	heal()
	// Another poll of the same minute (polls drift) writes what the first one couldn't.
	h.At = t0.Add(40 * time.Second)
	if err := s.WriteHealth(ctx, h); err != nil {
		t.Fatal(err)
	}
	if hours, mins := count(t, s, flowdata.TableHealthHour), count(t, s, flowdata.TableHealthMinute); hours != 2 || mins != 2 {
		t.Errorf("%d hour and %d minute rows, want 2 and 2", hours, mins)
	}
	// And a poll the hour of which landed but the minute didn't is not counted twice.
	s2 := open(t, clickhousetest.NewDatabase(t))
	heal = failing(t, s2, flowdata.TableHealthMinute)
	if err := s2.WriteHealth(ctx, h); err == nil {
		t.Fatal("the failing insert went unreported")
	}
	heal()
	if err := s2.WriteHealth(ctx, h); err != nil {
		t.Fatal(err)
	}
	if hours, mins := count(t, s2, flowdata.TableHealthHour), count(t, s2, flowdata.TableHealthMinute); hours != 2 || mins != 2 {
		t.Errorf("%d hour and %d minute rows, want 2 and 2", hours, mins)
	}
}

func TestSamplesSentAgainAreNotCountedTwice(t *testing.T) {
	s := open(t, clickhousetest.NewDatabase(t))
	heal := failing(t, s, flowdata.TableIfaceMinute)
	smp := []series.InterfaceSample{{Source: "sw1", IfIndex: 1, At: t0.Add(30 * time.Second), Seconds: 60, InOctets: 1000}}
	if err := s.WriteInterfaceSamples(ctx, smp); err == nil {
		t.Fatal("the failing insert went unreported")
	}
	heal()
	if err := s.WriteInterfaceSamples(ctx, smp); err != nil {
		t.Fatal(err)
	}
	hours, err := s.InterfaceSeries(ctx, "sw1", 1, day, day.Add(24*time.Hour))
	if err != nil || len(hours) != 1 || hours[0].InOctets != 1000 {
		t.Errorf("hours %+v %v, want the 1000 octets once", hours, err)
	}
	mins, err := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour))
	if err != nil || len(mins) != 1 || mins[0].InOctets != 1000 {
		t.Errorf("minutes %+v %v, want the 1000 octets once", mins, err)
	}
}

// Flows wait for a server that is busy or away between the inserts of their batch, and the
// inserts that did land are not repeated.
func TestFlowsWaitForAServerThatIsBusy(t *testing.T) {
	old := flowdata.RetryWait
	flowdata.RetryWait = time.Millisecond
	t.Cleanup(func() { flowdata.RetryWait = old })
	s := open(t, clickhousetest.NewDatabase(t))
	failing(t, s, "")
	f := flow.Flow{Exporter: netip.MustParseAddr("192.0.2.1"), Received: t0, ExportTime: t0, Start: t0, End: t0,
		Src: netip.MustParseAddr("192.168.88.2"), Dst: netip.MustParseAddr("198.51.100.2"), Bytes: 100, Packets: 1, Direction: flow.DirectionOutbound}
	f.Local, f.Peer = f.Src, f.Dst
	landed := 0
	stop := s.Follow(func(fs []flow.Flow) { landed += len(fs) })
	defer stop()

	left := 3 * insertTries
	s.beforeInsert = func(name string) error {
		if name == string(flowdata.TableRollupMinute) && left > 0 {
			left--
			return &ch.Exception{Code: 252, Message: "too many parts"}
		}
		return nil
	}
	if err := s.Write(ctx, []flow.Flow{f}); err != nil {
		t.Fatal(err)
	}
	for _, tb := range []flowdata.Table{flowdata.TableFlows, flowdata.TableRollupMinute, flowdata.TableRollupHour} {
		if n := count(t, s, tb); n != 1 {
			t.Errorf("%d rows in %s, want 1", n, tb)
		}
	}
	if landed != 1 {
		t.Errorf("%d Flows passed to those that follow, want 1", landed)
	}

	s.beforeInsert = func(string) error { return &ch.Exception{Code: 47, Message: "unknown identifier"} }
	var ex *ch.Exception
	if err := s.Write(ctx, []flow.Flow{f}); !errors.As(err, &ex) {
		t.Errorf("a refused write: %v", err)
	}
	// It let go of its days.
	unlock, err := s.lockDays(ctx, dayKey{string(flowdata.TableFlows), partitionID(t0)})
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
