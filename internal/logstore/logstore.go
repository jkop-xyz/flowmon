// Package logstore is the Log Store (ADR 0008): Log Lines kept apart from the Flow
// Store, so a burst of logs can never hold up flow ingest.
//
// Engine is the whole interface a store engine implements. Its operations take and
// return Flowmon's own types, never SQL, so another engine (ClickHouse, #213) is a new
// package that passes logstoretest.Run, with nothing in Flowmon's callers changing.
// Receivers don't call an Engine; they hand batches to a Queue, which has one writer.
package logstore

import (
	"context"
	"errors"
	"iter"
	"time"
)

// Severity is the one scale Log Lines use: the syslog levels, 0 (emergency) to 7
// (debug). A smaller number is more severe.
type Severity uint8

// Syslog severities.
const (
	Emergency Severity = iota
	Alert
	Critical
	Error
	Warning
	Notice
	Info
	Debug
)

var severityNames = [...]string{"emergency", "alert", "critical", "error", "warning", "notice", "info", "debug"}

func (s Severity) String() string {
	if int(s) < len(severityNames) {
		return severityNames[s]
	}
	return "unknown"
}

// Valid reports whether s is one of the eight levels.
func (s Severity) Valid() bool { return s <= Debug }

// SeverityFromOTel maps an OpenTelemetry severity number (1-24) to a Severity. TRACE and
// DEBUG are debug; INFO is info, or notice for INFO3 and INFO4; WARN is warning; ERROR is
// error; FATAL is critical. 0 (unspecified) and anything out of range is info.
func SeverityFromOTel(n int32) Severity {
	switch {
	case n >= 1 && n <= 8:
		return Debug
	case n >= 9 && n <= 10:
		return Info
	case n >= 11 && n <= 12:
		return Notice
	case n >= 13 && n <= 16:
		return Warning
	case n >= 17 && n <= 20:
		return Error
	case n >= 21 && n <= 24:
		return Critical
	}
	return Info
}

// SeverityFromJournalPriority maps a journal PRIORITY field, which already is the syslog
// scale. A value out of range is info.
func SeverityFromJournalPriority(p int) Severity {
	if p < int(Emergency) || p > int(Debug) {
		return Info
	}
	return Severity(p)
}

// LogLine is one line of a log.
type LogLine struct {
	// Time is when the line happened, by the sender's clock. The store keeps microseconds,
	// in UTC, and files the line under the UTC day of Time.
	Time time.Time
	// Received is when Flowmon got it.
	Received time.Time
	// Source is the ID of the Data Source it arrived through.
	Source string
	// Sender is the address it came from.
	Sender string
	// Host is the machine that wrote it.
	Host string
	// App is OTLP service.name, journal SYSLOG_IDENTIFIER or syslog app-name.
	App string
	// Unit is the systemd unit, when there is one.
	Unit string
	// Container is the container name, when there is one.
	Container string
	Severity  Severity
	Message   string
	// Fields are the line's other key/value pairs.
	Fields  map[string]string
	TraceID string
	SpanID  string
}

// Filter says which Log Lines an operation looks at. Every set field must match; the
// zero Filter matches everything.
type Filter struct {
	// From and To bound Time: From is included, To is not. Zero means unbounded.
	From, To time.Time
	// Sources, Hosts, Apps, Units and Containers each match any of their values.
	Sources, Hosts, Apps, Units, Containers []string
	// AtLeast, when set, keeps lines of this severity or more severe.
	AtLeast *Severity
	// Text keeps lines whose message contains it, ignoring case.
	Text string
	// Fields keeps lines that have every one of these key/value pairs.
	Fields  map[string]string
	TraceID string
	SpanID  string
	// Limit is how many lines one Search or Tail returns: DefaultLimit when 0, at most MaxLimit.
	Limit int
}

// Limits for Filter.Limit and Session.
const (
	DefaultLimit = 100
	MaxLimit     = 5000
	// SessionLimit is the most lines Session returns.
	SessionLimit = 10000
)

// PageSize is the number of lines the filter asks for.
func (f Filter) PageSize() int {
	switch {
	case f.Limit <= 0:
		return DefaultLimit
	case f.Limit > MaxLimit:
		return MaxLimit
	}
	return f.Limit
}

// Cursor marks a place in the results. Callers keep it as given and hand it back; only
// the engine that made it can read it. The empty Cursor means the start.
type Cursor string

// Page is one page of Search results, newest first.
type Page struct {
	Lines []LogLine
	// Next continues after the last line; empty when there are no more.
	Next Cursor
}

// TailPage is what Tail returns, oldest first.
type TailPage struct {
	Lines []LogLine
	// Next is what to pass as after next time. It is never empty.
	Next Cursor
}

// Bucket is how many lines fell in the span starting at Start.
type Bucket struct {
	Start time.Time
	Count int64
}

// Disk is the space a store takes.
type Disk struct {
	// Used is what the data takes. Dropped days free their space for reuse, but a file
	// doesn't shrink, so File can be larger.
	Used int64
	// File is the size of the engine's files; 0 when it has none.
	File int64
}

// Errors engines and the Queue return.
var (
	// ErrInvalidLine means a Log Line can't be stored: no Time, or a Severity out of range.
	ErrInvalidLine = errors.New("logstore: invalid log line")
	// ErrWrongDay means ImportDay was given a line from another UTC day.
	ErrWrongDay = errors.New("logstore: line is not from the imported day")
	// ErrBadCursor means a Cursor isn't one this engine made.
	ErrBadCursor = errors.New("logstore: bad cursor")
)

// Engine stores Log Lines. Its days are UTC calendar days, which is what makes retention
// and moving between engines work on whole days.
//
// Implementations must be safe for concurrent use and pass logstoretest.Run.
type Engine interface {
	// Name is the engine's short name, such as "duckdb". The footer shows it.
	Name() string
	// Append stores a batch. Lines with no Time or a Severity out of range fail the
	// whole batch with ErrInvalidLine and nothing is stored.
	Append(ctx context.Context, batch []LogLine) error
	// Search returns the lines matching f, newest first (by Time, ties by arrival),
	// starting after page.
	Search(ctx context.Context, f Filter, page Cursor) (Page, error)
	// Tail follows the log in arrival order. With an empty after it returns the newest
	// f.PageSize() matching lines; otherwise the matching lines that arrived after
	// that Cursor, oldest first, up to the page size. Feed Next back in to follow on.
	// A line is never skipped, including a late one with an old Time.
	Tail(ctx context.Context, f Filter, after Cursor) (TailPage, error)
	// Session returns every line with the span ID, oldest first, up to SessionLimit.
	Session(ctx context.Context, spanID string) ([]LogLine, error)
	// Count counts the lines matching f (its Limit is ignored). With bucket 0 it returns
	// one Bucket with the total. Otherwise it returns one Bucket per non-empty span of
	// that width, aligned to the Unix epoch, oldest first.
	Count(ctx context.Context, f Filter, bucket time.Duration) ([]Bucket, error)
	// Days lists the UTC days that hold lines, oldest first, as midnights.
	Days(ctx context.Context) ([]time.Time, error)
	// CountDay is how many lines the day holds; 0 if none.
	CountDay(ctx context.Context, day time.Time) (int64, error)
	// ExportDay streams the day's lines, oldest first.
	ExportDay(ctx context.Context, day time.Time) iter.Seq2[LogLine, error]
	// ImportDay replaces the day with lines, all at once or not at all, and returns how
	// many it stored. A line from another day fails with ErrWrongDay. Importing what
	// another engine exported makes the day equal there, and doing it again changes nothing.
	ImportDay(ctx context.Context, day time.Time, lines iter.Seq2[LogLine, error]) (int64, error)
	// DropDay removes the day and frees its space for reuse. A day that isn't there is not an error.
	DropDay(ctx context.Context, day time.Time) error
	// Disk reports the space taken.
	Disk(ctx context.Context) (Disk, error)
	Close() error
}

// Day is the UTC midnight that starts t's day.
func Day(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
