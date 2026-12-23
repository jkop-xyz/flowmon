package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// Gone is how long the server may leave the Owner's heartbeat without an answer before the
// statements of a Patient give up on it. A variable so tests can shorten it.
var Gone = time.Minute

// ErrGone means the server stopped answering while a statement ran.
var ErrGone = diagnosis.Mark(diagnosis.Timeout, errors.New("the ClickHouse server stopped answering"))

// ErrTooLong means a statement was given up on after the limit of its Kind. The server
// answered others meanwhile, and may still carry this one out.
var ErrTooLong = diagnosis.Mark(diagnosis.Timeout, errors.New("the ClickHouse server took too long over a statement"))

// Patient runs the statements that take as long as their data does: exports, builds,
// merges, deletes and migrations. The connections of Open give every statement ReadTimeout,
// which is right for a page's read or the write of a batch.
//
// Silence on the statement's own connection says nothing: a merge sends no word until it
// ends, and an export stands still while what it feeds is busy. What tells a slow statement
// from a server that is gone is the Owner's heartbeat, a small insert on a connection of its
// own: the statement goes on while the server answers that, and ends with ErrGone when it
// hasn't for Gone. A server that answers and still doesn't get the statement done has until
// the limit of its Kind.
type Patient struct {
	conn  driver.Conn
	owner *Owner
}

// NewPatient runs statements on conn, which OpenLong made, watching the server with owner's heartbeat, so it can
// be used once owner has claimed the database.
func NewPatient(conn driver.Conn, owner *Owner) *Patient { return &Patient{conn: conn, owner: owner} }

// undated is a context that doesn't tell its deadline. The driver sends a deadline to the
// server as max_execution_time, which a server refuses, with the whole statement, when the
// user's profile caps that setting lower.
type undated struct{ context.Context }

func (undated) Deadline() (time.Time, bool) { return time.Time{}, false }

// start gives a statement its context. end releases it, and turns the statement's error into
// ErrGone or ErrTooLong if that is why it ended.
func (p *Patient) start(ctx context.Context, kind Kind) (_ context.Context, end func(error) error) {
	limit, ok := Limits[kind]
	if !ok {
		panic(fmt.Sprintf("clickhouse: no limit for statements of kind %d", kind))
	}
	ctx, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(limit, func() { cancel(ErrTooLong) })
	began, beat, gone := time.Now(), Beat, Gone
	go func() {
		t := time.NewTicker(beat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if p.owner.silentSince(began) > gone {
					cancel(ErrGone)
					return
				}
			}
		}
	}()
	return undated{ctx}, func(err error) error {
		if err != nil {
			// Without the driver's own "context canceled", which would pass for the caller's.
			switch cause := context.Cause(ctx); {
			case errors.Is(cause, ErrGone):
				err = fmt.Errorf("%w (no answer for %s)", ErrGone, gone)
			case errors.Is(cause, ErrTooLong):
				err = fmt.Errorf("%w (given up after %s)", ErrTooLong, limit)
			}
		}
		timer.Stop()
		cancel(nil)
		return err
	}
}

// Exec runs a statement that returns no rows.
func (p *Patient) Exec(ctx context.Context, kind Kind, query string, args ...any) error {
	ctx, end := p.start(ctx, kind)
	return end(p.conn.Exec(ctx, query, args...))
}

// DropStaging drops a staging table, however large it is: by default a server refuses one of
// over 50 GB. sync frees its space before the answer.
func (p *Patient) DropStaging(ctx context.Context, table string, sync bool) error {
	q := `DROP TABLE IF EXISTS ` + table
	if sync {
		q += ` SYNC`
	}
	return p.Exec(ctx, Cleanup, q+` SETTINGS max_table_size_to_drop = 0`)
}

// AnySize lets an ALTER replace or drop a partition however large it is: by default a server
// refuses one of over 50 GB.
const AnySize = ` SETTINGS max_partition_size_to_drop = 0`

// Query runs a statement that returns rows, which must be closed. How long they take to be
// read counts towards the limit of kind.
func (p *Patient) Query(ctx context.Context, kind Kind, query string, args ...any) (driver.Rows, error) {
	ctx, end := p.start(ctx, kind)
	rows, err := p.conn.Query(ctx, query, args...)
	if err != nil {
		return nil, end(err)
	}
	return &patientRows{Rows: rows, end: end}, nil
}

// QueryRow runs a statement that returns one row, which must be scanned.
func (p *Patient) QueryRow(ctx context.Context, kind Kind, query string, args ...any) driver.Row {
	ctx, end := p.start(ctx, kind)
	return &patientRow{Row: p.conn.QueryRow(ctx, query, args...), end: end}
}

type patientRows struct {
	driver.Rows
	end func(error) error
	err error
}

// Next reports false at the last row, and when the statement failed (Err).
func (r *patientRows) Next() bool {
	if r.Rows.Next() {
		return true
	}
	if r.err == nil {
		r.err = r.end(r.Rows.Err())
	}
	return false
}

func (r *patientRows) Err() error { return r.err }

func (r *patientRows) Close() error {
	// Rows that were not read to the end are not waited for: ending the context stops the
	// statement on the server.
	_ = r.end(nil)
	return r.Rows.Close()
}

type patientRow struct {
	driver.Row
	end func(error) error
}

func (r *patientRow) Scan(dest ...any) error { return r.end(r.Row.Scan(dest...)) }
