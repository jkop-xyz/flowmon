package clickhouse

import (
	"errors"
	"testing"
	"time"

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
