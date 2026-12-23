package logstore

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"time"
)

// ErrUnavailable means the Log Store couldn't be opened, so every operation fails with it.
var ErrUnavailable = errors.New("logstore: the Log Store is unavailable")

// Unavailable is the Engine Flowmon runs with when the Log Store file can't be opened,
// such as when it isn't writable. Flowmon keeps collecting and System logs keeps showing
// its own records from memory, so the reason can be read in the UI. Every operation
// returns an error that wraps ErrUnavailable and the reason.
func Unavailable(reason error) Engine {
	return unavailable{fmt.Errorf("%w: %v", ErrUnavailable, reason)}
}

type unavailable struct{ err error }

func (unavailable) Name() string { return "unavailable" }

// Unavailable is why the Log Store cannot be used; a Queue on it refuses every batch.
func (u unavailable) Unavailable() error                      { return u.err }
func (u unavailable) Append(context.Context, []LogLine) error { return u.err }
func (u unavailable) Search(context.Context, Filter, Cursor) (Page, error) {
	return Page{}, u.err
}
func (u unavailable) Tail(context.Context, Filter, Cursor) (TailPage, error) {
	return TailPage{}, u.err
}
func (u unavailable) Session(context.Context, string) ([]LogLine, error) { return nil, u.err }
func (u unavailable) Count(context.Context, Filter, time.Duration) ([]Bucket, error) {
	return nil, u.err
}
func (u unavailable) CountBy(context.Context, Filter, Group, time.Duration) ([]GroupCount, error) {
	return nil, u.err
}
func (u unavailable) TopBy(context.Context, Filter, Group, int64, int) (Top, error) {
	return Top{}, u.err
}
func (u unavailable) Facets(context.Context, Filter, int) (Facets, error) { return Facets{}, u.err }
func (u unavailable) Days(context.Context) ([]time.Time, error)           { return nil, u.err }
func (u unavailable) CountDay(context.Context, time.Time) (int64, error)  { return 0, u.err }
func (u unavailable) DaySources(context.Context, time.Time) (map[string]SourceUse, error) {
	return nil, u.err
}
func (u unavailable) ExportDay(context.Context, time.Time) iter.Seq2[LogLine, error] {
	return func(yield func(LogLine, error) bool) { yield(LogLine{}, u.err) }
}
func (u unavailable) ImportDay(context.Context, time.Time, iter.Seq2[LogLine, error]) (int64, error) {
	return 0, u.err
}
func (u unavailable) DropDay(context.Context, time.Time) error { return u.err }
func (u unavailable) Disk(context.Context) (Disk, error)       { return Disk{}, u.err }
func (u unavailable) DeleteLines(context.Context, Filter) (int64, error) {
	return 0, u.err
}
func (unavailable) Close() error { return nil }
