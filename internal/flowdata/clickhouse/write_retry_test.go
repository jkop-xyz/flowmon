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
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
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
	hours, _, err := s.InterfaceSeries(ctx, "sw1", 1, day, day.Add(24*time.Hour))
	if err != nil || len(hours) != 1 || hours[0].InOctets != 1000 {
		t.Errorf("hours %+v %v, want the 1000 octets once", hours, err)
	}
	mins, _, err := s.InterfaceSeries(ctx, "sw1", 1, t0, t0.Add(time.Hour))
	if err != nil || len(mins) != 1 || mins[0].InOctets != 1000 {
		t.Errorf("minutes %+v %v, want the 1000 octets once", mins, err)
	}
}

func outbound(at time.Time) flow.Flow {
	f := flow.Flow{Exporter: exp, Received: at, ExportTime: at, Start: at, End: at,
		Src: netip.MustParseAddr("192.168.88.2"), Dst: netip.MustParseAddr("198.51.100.2"), Bytes: 100, Packets: 1, Direction: flow.DirectionOutbound}
	f.Local, f.Peer = f.Src, f.Dst
	return f
}

// quickRetries shortens the waits between the tries of a write.
func quickRetries(t *testing.T) {
	t.Helper()
	old, oldInsert := flowdata.RetryWait, retryWait
	flowdata.RetryWait, retryWait = time.Millisecond, time.Millisecond
	t.Cleanup(func() { flowdata.RetryWait, retryWait = old, oldInsert })
}

// Flows wait for a server that answers with an error, whichever it is, and the inserts of
// their batch that did land are not repeated.
func TestFlowsWaitForAServerThatFails(t *testing.T) {
	quickRetries(t)
	for name, code := range map[string]int32{"too many parts": 252, "query was cancelled": 394, "access denied": 497, "quota exceeded": 201, "unknown identifier": 47} {
		t.Run(name, func(t *testing.T) {
			s := open(t, clickhousetest.NewDatabase(t))
			landed := 0
			stop := s.Follow(func(fs []flow.Flow) { landed += len(fs) })
			defer stop()
			left := 3 * insertTries
			s.beforeInsert = func(table string) error {
				if table == string(flowdata.TableRollupMinute) && left > 0 {
					left--
					return &ch.Exception{Code: code, Message: name}
				}
				return nil
			}
			if err := s.Write(ctx, []flow.Flow{outbound(t0)}); err != nil {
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
		})
	}
}

func TestABatchThatCannotBeEncodedIsGivenUpAtOnce(t *testing.T) {
	quickRetries(t)
	s := open(t, clickhousetest.NewDatabase(t))
	tries := 0
	s.beforeInsert = func(string) error { tries++; return errBadRow{errors.New("not a time")} }
	var bad errBadRow
	if err := s.Write(ctx, []flow.Flow{outbound(t0)}); !errors.As(err, &bad) || tries != 1 {
		t.Errorf("%v after %d tries, want the bad row after 1", err, tries)
	}
	// It let go of its days.
	unlock, err := s.lockDays(ctx, dayKey{string(flowdata.TableFlows), partitionID(t0)})
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

// Another Flowmon takes the database over while a batch waits for the server: the batch
// isn't written to it any more.
func TestAWaitingBatchIsNotWrittenAfterATakeover(t *testing.T) {
	quickRetries(t)
	beat, stale := chconn.Beat, chconn.Stale
	chconn.Beat, chconn.Stale = 50*time.Millisecond, 2*time.Second
	t.Cleanup(func() { chconn.Beat, chconn.Stale = beat, stale })
	s := open(t, clickhousetest.NewDatabase(t))
	inserts := 0
	s.beforeInsert = func(string) error {
		if inserts++; inserts > insertTries {
			return nil // the server is back
		}
		if inserts == 1 {
			// An earlier claim owns the database.
			if err := s.write.Exec(ctx, `INSERT INTO `+s.own.Table()+` (instance, claimed, beat, released) SELECT 'other', now64(6, 'UTC') - 3600, now64(6, 'UTC'), 0`); err != nil {
				t.Error(err)
			}
			for deadline := time.Now().Add(10 * time.Second); !s.own.Lost() && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond)
			}
		}
		return errors.New("connection refused")
	}
	if err := s.Write(ctx, []flow.Flow{outbound(t0)}); !errors.Is(err, ErrLostOwnership) {
		t.Errorf("a batch that waited through a takeover: %v, want %v", err, ErrLostOwnership)
	}
	if n := count(t, s, flowdata.TableFlows); n != 0 {
		t.Errorf("%d rows were written to a database another Flowmon owns", n)
	}
}

// A batch is given up after its raw insert, when Reprocess has already rewritten its raw day.
// Reprocess still counts its Flows in the Rollups.
func TestReprocessCountsABatchGivenUpAfterItsRawInsert(t *testing.T) {
	quickRetries(t)
	s := open(t, clickhousetest.NewDatabase(t))
	if err := s.Write(ctx, []flow.Flow{outbound(t0)}); err != nil {
		t.Fatal(err)
	}
	// progress runs after the raw day is swapped in and before its Rollup days are.
	progress := func(time.Time, int) {
		s.beforeInsert = func(table string) error {
			if table == string(flowdata.TableRollupHour) {
				return errBadRow{errors.New("given up")}
			}
			return nil
		}
		defer func() { s.beforeInsert = nil }()
		if err := s.Write(ctx, []flow.Flow{outbound(t0.Add(time.Minute))}); err == nil {
			t.Error("the failing insert went unreported")
		}
	}
	if _, _, err := flowdata.Reprocess(ctx, s, exp, day, func(*flow.Flow) {}, progress, nil); err != nil {
		t.Fatal(err)
	}
	for _, tb := range []flowdata.Table{flowdata.TableRollupMinute, flowdata.TableRollupHour} {
		var bytes uint64
		if err := s.write.QueryRow(ctx, `SELECT toUInt64(sum(bytes_rx + bytes_tx)) FROM `+s.table(specByTable[tb])).Scan(&bytes); err != nil {
			t.Fatal(err)
		}
		if bytes != 200 {
			t.Errorf("%s has %d bytes, want the 200 of both Flows", tb, bytes)
		}
	}
}
