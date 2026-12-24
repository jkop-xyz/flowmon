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
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strings"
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
	// AtMost, when set, keeps lines of this severity or less severe.
	AtMost *Severity
	// ExcludeSources drops lines of these Data Sources, whatever Sources says.
	ExcludeSources []string
	// Text keeps lines whose message contains it, ignoring case.
	Text string
	// Anywhere keeps lines that contain it, ignoring case, in the message, the host, app,
	// unit, container or sender, or the value of a field (see Contains).
	Anywhere string
	// Regex keeps lines whose message matches it anywhere (RE2 syntax, case sensitive
	// unless it starts with (?i)). Scanning with it costs far more than Text.
	Regex string
	// Fields keeps lines that have every one of these key/value pairs.
	Fields map[string]string
	// Origin keeps lines from these senders or hosts (see Origin).
	Origin Origin
	// Mention, an IP address, keeps lines whose sender, an IPFields field or message names it.
	Mention string
	TraceID string
	SpanID  string
	// Limit is how many lines one Search or Tail returns: DefaultLimit when 0, at most MaxLimit.
	Limit int
}

// FlowmonSource is the ID of the built-in Data Source that carries Flowmon's own logs
// (#219). Log search leaves its lines out unless the caller holds auth.SystemLogs.
const FlowmonSource = "flowmon"

// Limits for Filter.Limit and Session.
const (
	DefaultLimit = 100
	MaxLimit     = 5000
	// SessionLimit is the most lines Session returns.
	SessionLimit = 10000
)

// Limits on what a Filter may hold, checked by Validate.
const (
	MaxRegexLen = 1000
	MaxTextLen  = 1000
	MaxFields   = 20
)

// Validate reports why f can't be run: a bad regex, a severity out of range, a field
// with no key, or a value over its size limit. Every Engine operation that takes a
// Filter returns this error before it does anything else.
func (f Filter) Validate() error {
	if f.AtLeast != nil && !f.AtLeast.Valid() {
		return fmt.Errorf("%w: severity %d", ErrBadFilter, *f.AtLeast)
	}
	if f.AtMost != nil && !f.AtMost.Valid() {
		return fmt.Errorf("%w: severity %d", ErrBadFilter, *f.AtMost)
	}
	if len(f.Text) > MaxTextLen || len(f.Anywhere) > MaxTextLen {
		return fmt.Errorf("%w: text over %d bytes", ErrBadFilter, MaxTextLen)
	}
	if len(f.Regex) > MaxRegexLen {
		return fmt.Errorf("%w: regex over %d bytes", ErrBadFilter, MaxRegexLen)
	}
	if f.Regex != "" {
		if _, err := regexp.Compile(f.Regex); err != nil {
			return fmt.Errorf("%w: regex: %s", ErrBadFilter, strings.TrimPrefix(err.Error(), "error parsing regexp: "))
		}
	}
	if len(f.Fields) > MaxFields {
		return fmt.Errorf("%w: more than %d fields", ErrBadFilter, MaxFields)
	}
	for k := range f.Fields {
		if k == "" {
			return fmt.Errorf("%w: field with no name", ErrBadFilter)
		}
	}
	return f.validateWho()
}

// CursorField is a journal entry's place in its journal. Filter.Anywhere skips it: it is a
// long run of hex digits, which nobody searches for and any short number is in.
const CursorField = "__CURSOR"

// Contains reports whether l has text, which must be lower case, where Filter.Anywhere
// looks. A trace or span ID counts only as a whole, or a short number would be in many.
func (l LogLine) Contains(text string) bool {
	for _, v := range []string{l.Message, l.Host, l.App, l.Unit, l.Container, l.Sender} {
		if strings.Contains(strings.ToLower(v), text) {
			return true
		}
	}
	for k, v := range l.Fields {
		if k != CursorField && strings.Contains(strings.ToLower(v), text) {
			return true
		}
	}
	return l.TraceID == text || l.SpanID == text
}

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
	// Scanned is how many lines in the time range the engine searched through, which is
	// all of them for a day it read and none for a day it never got to.
	Scanned int64
	// Incomplete means ctx's deadline passed before the search was done. Lines holds what
	// was found and Next continues from there, so nothing is skipped by following it.
	Incomplete bool
}

// Facet is one value and how many lines have it.
type Facet struct {
	Value string
	Count int64
}

// Facets are the values seen in a set of lines, each list most frequent first.
type Facets struct {
	Sources, Hosts, Apps, Units, Containers []Facet
	// Incomplete means ctx's deadline passed first; the counts cover the newest days only.
	Incomplete bool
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

// Group says what CountBy counts lines per: the value of one column, or of one field.
// The zero Group counts every line together.
type Group struct {
	// Column is one of GroupColumns.
	Column string
	// Field is the key of a field. Set at most one of Column and Field.
	Field string
	// Only, when set, counts just the lines whose value is one of these.
	Only []string
}

// IsZero says g counts every line together.
func (g Group) IsZero() bool { return g.Column == "" && g.Field == "" }

// GroupColumns are the columns a Group can name. A severity's value is its name, as
// Severity.String has it, so Only names levels the same way.
var GroupColumns = []string{"source", "host", "app", "unit", "container", "severity"}

// Validate reports why g can't be counted by.
func (g Group) Validate() error {
	switch {
	case g.Column != "" && g.Field != "":
		return fmt.Errorf("%w: group by a column or a field, not both", ErrBadFilter)
	case g.Column != "" && !slices.Contains(GroupColumns, g.Column):
		return fmt.Errorf("%w: cannot group by %q", ErrBadFilter, g.Column)
	}
	return nil
}

// GroupCount is how many lines one value of a Group had in the span starting at Start.
type GroupCount struct {
	// Value is what the lines have in the Group; "" for the zero Group.
	Value string
	// Start is the start of the span; zero when CountBy was asked for no buckets.
	Start time.Time
	Count int64
}

// Top is the values TopBy found: the busiest ones, and how many there were in all.
type Top struct {
	// Values are the values with more lines than asked for, most lines first, then by value.
	Values []Facet
	// Total is how many values had more than that, which can be more than len(Values).
	Total int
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
	// ErrBadFilter means a Filter can't be run; Validate says why.
	ErrBadFilter = errors.New("logstore: bad filter")
	// ErrBadCursor means a Cursor isn't one this engine made.
	ErrBadCursor = errors.New("logstore: bad cursor")
	// ErrNoAnswer means an Append failed without an answer of the engine's server, which is
	// unreachable or restarting, so the failure says nothing about the lines.
	ErrNoAnswer = errors.New("the Log Store has not answered")
	// ErrMaybeStored means that an Append failed but may have stored the batch, or some of
	// its days, all the same.
	ErrMaybeStored = errors.New("the lines may have been stored")
)

type batchIDKey struct{}

// WithBatchID names the batch of an Append. An engine that fails an Append with
// ErrMaybeStored stores a batch once however often it is appended with the same ID. A
// different batch must have a different ID.
func WithBatchID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, batchIDKey{}, id)
}

// BatchID is the ID from WithBatchID, or "".
func BatchID(ctx context.Context) string {
	id, _ := ctx.Value(batchIDKey{}).(string)
	return id
}

// Engine stores Log Lines. Its days are UTC calendar days, which is what makes retention
// and moving between engines work on whole days.
//
// Implementations must be safe for concurrent use and pass logstoretest.Run.
type Engine interface {
	// Name is the engine's short name, such as "duckdb". The footer shows it.
	Name() string
	// Append stores a batch. A line that can't be stored, such as one with no Time or a
	// Severity out of range, fails the whole batch with ErrInvalidLine and nothing is
	// stored. After any other failure the same batch can be appended again, with the same
	// WithBatchID. Unless the error is an ErrMaybeStored, nothing was stored. A day of the
	// batch is always stored whole or not at all.
	Append(ctx context.Context, batch []LogLine) error
	// Search returns the lines matching f, newest first (by Time, ties by arrival),
	// starting after page. When ctx's deadline passes it returns what it has with
	// Incomplete set, not an error.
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
	// CountBy counts the lines matching f (its Limit is ignored) per value of by. Lines
	// with no value for by are not counted, unless by is the zero Group. With bucket 0 each
	// value has one GroupCount with a zero Start; otherwise one per non-empty span of that
	// width, aligned to the Unix epoch. The result is sorted by Value, then Start.
	CountBy(ctx context.Context, f Filter, by Group, bucket time.Duration) ([]GroupCount, error)
	// TopBy counts the lines matching f (its Limit is ignored) per value of by, keeps the
	// values with more than moreThan lines, and returns the limit busiest of them (all of
	// them when limit is 0). The work is done in the store, so a field with a different value
	// on every line costs memory for limit values, not for every line.
	TopBy(ctx context.Context, f Filter, by Group, moreThan int64, limit int) (Top, error)
	// Facets lists the values of Sources, Hosts, Apps, Units and Containers among the
	// lines matching f, with counts, most frequent first, at most perFacet of each (f's
	// Limit is ignored). Each list is counted without f's own condition on that field,
	// so a filter menu still offers the other values. Lines with no value are not listed.
	Facets(ctx context.Context, f Filter, perFacet int) (Facets, error)
	// Days lists the UTC days that hold lines, oldest first, as midnights.
	Days(ctx context.Context) ([]time.Time, error)
	// CountDay is how many lines the day holds; 0 if none.
	CountDay(ctx context.Context, day time.Time) (int64, error)
	// DaySources is what the day holds of each Data Source.
	DaySources(ctx context.Context, day time.Time) (map[string]SourceUse, error)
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

// LineDeleter is an optional Engine ability: deleting lines without dropping their day. The
// Keeper uses it for a Data Source that is kept for less time than the day tables hold, such
// as the Flowmon source (#219), and for the lines that a user wants gone.
type LineDeleter interface {
	// DeleteLines deletes the lines f matches and returns how many it deleted. f has to name
	// the Data Sources (see ValidateDelete).
	// It must not take long to give up on an engine that doesn't get on with a delete: the
	// disk budget waits for it.
	DeleteLines(ctx context.Context, f Filter) (int64, error)
}

// ValidateDelete is Validate for a Filter whose lines are to be deleted. It also refuses one
// that names no Data Source, so that a Filter left empty by mistake deletes nothing.
func (f Filter) ValidateDelete() error {
	if len(f.Sources) == 0 {
		return fmt.Errorf("%w: a delete has to name a Data Source", ErrBadFilter)
	}
	return f.Validate()
}

// ErrDeleteQueued is returned by DeleteLines when the engine is still busy with an earlier
// delete of some days, which is left to end first. The other days are done.
var ErrDeleteQueued = errors.New("logstore: an earlier delete is still waiting on the server")

// Day is the UTC midnight that starts t's day.
func Day(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
