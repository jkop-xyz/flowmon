package clickhouse_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhousetest"
)

func set(t *testing.T, v *time.Duration, d time.Duration) {
	old := *v
	*v = d
	t.Cleanup(func() { *v = old })
}

// patient is a Patient on a database it has claimed, with a plain connection to it.
func patient(t *testing.T, v storeengine.Values) *clickhouse.Patient {
	t.Helper()
	conn, err := clickhouse.OpenLong(v, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	owner := clickhouse.NewOwner(clickhousetest.Open(t, v), v[clickhouse.Database], "owner", "test", errors.New("in use"), errors.New("lost"))
	if err := owner.Claim(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Release)
	return clickhouse.NewPatient(conn, owner)
}

// A statement that says nothing for longer than ReadTimeout is waited for by a Patient, as
// long as the server answers others, and by nobody else.
func TestAPatientWaitsForASilentStatement(t *testing.T) {
	set(t, &clickhouse.ReadTimeout, time.Second)
	set(t, &clickhouse.Beat, 100*time.Millisecond)
	set(t, &clickhouse.Gone, time.Second)
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	p, plain := patient(t, v), clickhousetest.Open(t, v)
	ctx := context.Background()
	proxy.Slow("slow statement", 2500*time.Millisecond)
	if err := plain.Exec(ctx, `SELECT 1 /* slow statement */`); err == nil {
		t.Error("a plain connection waited past ReadTimeout")
	}
	if err := p.Exec(ctx, clickhouse.Build, `SELECT 1 /* slow statement */`); err != nil {
		t.Errorf("Exec: %v", err)
	}
	var n uint8
	if err := p.QueryRow(ctx, clickhouse.Build, `SELECT 7 /* slow statement */`).Scan(&n); err != nil || n != 7 {
		t.Errorf("QueryRow: %d, %v", n, err)
	}
	rows, err := p.Query(ctx, clickhouse.Build, `SELECT toUInt8(number) FROM numbers(3) /* slow statement */`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := 0
	for rows.Next() {
		got++
	}
	if err := rows.Err(); err != nil || got != 3 {
		t.Errorf("Query: %d rows, %v", got, err)
	}
}

// A server that is gone without a word ends a Patient's statement after Gone, whether it
// waits for the first answer or is in the middle of the rows. The error isn't that of a
// caller who gave up.
func TestAPatientNoticesAServerThatIsGone(t *testing.T) {
	set(t, &clickhouse.Beat, 100*time.Millisecond)
	set(t, &clickhouse.Stale, 500*time.Millisecond)
	set(t, &clickhouse.Gone, 1500*time.Millisecond)
	for name, run := range map[string]func(*clickhouse.Patient, func()) error{
		"no answer yet": func(p *clickhouse.Patient, silence func()) error {
			time.AfterFunc(200*time.Millisecond, silence)
			return p.Exec(context.Background(), clickhouse.Build, `SELECT sleepEachRow(1) FROM numbers(30) SETTINGS max_block_size = 1`)
		},
		"between rows": func(p *clickhouse.Patient, silence func()) error {
			rows, err := p.Query(context.Background(), clickhouse.Build, `SELECT sleepEachRow(0.1) FROM numbers(300) SETTINGS max_block_size = 1`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for n := 0; rows.Next(); n++ {
				if n == 3 {
					silence()
				}
			}
			return rows.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
			p := patient(t, v)
			began := time.Now()
			err := run(p, proxy.Silence)
			took := time.Since(began)
			proxy.Down()
			if !errors.Is(err, clickhouse.ErrGone) || errors.Is(err, context.Canceled) {
				t.Errorf("%v, want %v", err, clickhouse.ErrGone)
			}
			if d := diagnosis.Of(err); d == nil || d.Code != diagnosis.Timeout {
				t.Errorf("diagnosis %+v", d)
			}
			if took > 6*time.Second {
				t.Errorf("noticed after %s", took)
			}
		})
	}
}

// The caller's own end of a statement is still the caller's.
func TestAPatientStopsWhenTheCallerDoes(t *testing.T) {
	p := patient(t, clickhousetest.NewDatabase(t))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := p.Exec(ctx, clickhouse.Build, `SELECT sleep(3)`); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v, want the caller's deadline", err)
	}
}

// A statement a living server doesn't get done is given up on after the limit of its kind,
// and says so in place of "context canceled", which would pass for the caller's doing.
func TestAPatientGivesUpAfterTheLimitOfTheKind(t *testing.T) {
	old := clickhouse.Limits[clickhouse.Cleanup]
	clickhouse.Limits[clickhouse.Cleanup] = 300 * time.Millisecond
	t.Cleanup(func() { clickhouse.Limits[clickhouse.Cleanup] = old })
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	p := patient(t, v)
	proxy.Slow("slow statement", 3*time.Second)
	began := time.Now()
	err := p.Exec(context.Background(), clickhouse.Cleanup, `SELECT 1 /* slow statement */`)
	if !errors.Is(err, clickhouse.ErrTooLong) || errors.Is(err, context.Canceled) || time.Since(began) > 2*time.Second {
		t.Errorf("ended after %s: %v", time.Since(began), err)
	}
}

// The server isn't told how long a statement may take, the caller's deadline included: it
// refuses a statement that asks for more than the user's profile allows.
func TestAPatientDoesNotTellTheServerItsLimit(t *testing.T) {
	p := patient(t, clickhousetest.NewDatabase(t))
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	var told string
	if err := p.QueryRow(ctx, clickhouse.Export, `SELECT toString(getSetting('max_execution_time'))`).Scan(&told); err != nil || told != "0" {
		t.Errorf("max_execution_time is %s: %v", told, err)
	}
}

// A server that takes too long to store the heartbeat's row, but answers, isn't gone.
func TestASlowHeartbeatIsNotAGoneServer(t *testing.T) {
	set(t, &clickhouse.Beat, 100*time.Millisecond)
	set(t, &clickhouse.Stale, 500*time.Millisecond)
	set(t, &clickhouse.Gone, 1500*time.Millisecond)
	proxy, v := clickhousetest.NewProxy(t, clickhousetest.NewDatabase(t))
	p := patient(t, v)
	proxy.Slow("fromUnixTimestamp64Micro(", 3*time.Second)
	if err := p.Exec(context.Background(), clickhouse.Build, `SELECT sleepEachRow(1) FROM numbers(5) SETTINGS max_block_size = 1`); err != nil {
		t.Error(err)
	}
}
