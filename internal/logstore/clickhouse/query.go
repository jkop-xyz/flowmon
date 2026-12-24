package clickhouse

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/jkop-xyz/flowmon/internal/logstore"
	chconn "github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
)

const columns = `id, time, received, source, sender, host, app, unit, container, severity, message, fields, trace_id, span_id`

// row is a stored line with its arrival id.
type row struct {
	id   uint64
	line logstore.LogLine
}

func scanRow(rows driver.Rows) (row, error) {
	var r row
	var sev uint8
	var fields map[string]string
	l := &r.line
	if err := rows.Scan(&r.id, &l.Time, &l.Received, &l.Source, &l.Sender, &l.Host, &l.App, &l.Unit, &l.Container,
		&sev, &l.Message, &fields, &l.TraceID, &l.SpanID); err != nil {
		return row{}, err
	}
	l.Time, l.Received, l.Severity = l.Time.UTC(), l.Received.UTC(), logstore.Severity(sev)
	if l.Received.Equal(noReceived) {
		l.Received = time.Time{}
	}
	if len(fields) > 0 {
		l.Fields = fields
	}
	return r, nil
}

func (e *Engine) query(ctx context.Context, q string, args ...any) ([]row, error) {
	rows, err := e.read.Query(e.rctx(ctx), q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func anySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// likeEscaper escapes what LIKE reads as a pattern.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// goRegex goes in front of a pattern so that match reads it as Go and DuckDB do: . doesn't
// match a newline, and case counts, unless the pattern itself says otherwise. (?-s) alone
// would do, but ClickHouse 24.8 takes a pattern that starts with it for plain text.
const goRegex = "(?i)(?-is)"

// where builds the conditions a Filter makes, and their arguments. Every query that
// takes a Filter builds its condition here.
func where(f logstore.Filter) (string, []any) {
	var conds []string
	var args []any
	add := func(cond string, a ...any) {
		conds = append(conds, cond)
		args = append(args, a...)
	}
	if !f.From.IsZero() {
		add(`time >= `+micros, f.From.UTC().UnixMicro())
	}
	if !f.To.IsZero() {
		add(`time < `+micros, f.To.UTC().UnixMicro())
	}
	for _, c := range []struct {
		col  string
		vals []string
	}{{"source", f.Sources}, {"host", f.Hosts}, {"app", f.Apps}, {"unit", f.Units}, {"container", f.Containers}} {
		if len(c.vals) > 0 {
			add(c.col+` IN (`+placeholders(len(c.vals))+`)`, anySlice(c.vals)...)
		}
	}
	if len(f.ExcludeSources) > 0 {
		add(`source NOT IN (`+placeholders(len(f.ExcludeSources))+`)`, anySlice(f.ExcludeSources)...)
	}
	if f.AtLeast != nil {
		add(`severity <= ?`, uint8(*f.AtLeast))
	}
	if f.AtMost != nil {
		add(`severity >= ?`, uint8(*f.AtMost))
	}
	if f.Text != "" {
		// The trigram index on lowerUTF8(message) serves this form.
		add(`lowerUTF8(message) LIKE lowerUTF8(?)`, "%"+likeEscaper.Replace(f.Text)+"%")
	}
	if f.Anywhere != "" {
		pattern := "%" + likeEscaper.Replace(f.Anywhere) + "%"
		var ors []string
		var oargs []any
		for _, col := range []string{"message", "host", "app", "unit", "container", "sender"} {
			ors = append(ors, `lowerUTF8(`+col+`) LIKE lowerUTF8(?)`)
			oargs = append(oargs, pattern)
		}
		ors = append(ors, `trace_id = lowerUTF8(?)`, `span_id = lowerUTF8(?)`,
			`arrayExists((k, v) -> k != '`+logstore.CursorField+`' AND lowerUTF8(v) LIKE lowerUTF8(?), mapKeys(fields), mapValues(fields))`)
		add(`(`+strings.Join(ors, ` OR `)+`)`, append(oargs, f.Anywhere, f.Anywhere, pattern)...)
	}
	if f.Regex != "" {
		add(`match(message, ?)`, goRegex+f.Regex)
	}
	// A map answers a missing key with "", so ask that the key is there too.
	for k, v := range f.Fields {
		add(`mapContains(fields, ?) AND fields[?] = ?`, k, k, v)
	}
	if f.Origin.None {
		add(`false`)
	} else if !f.Origin.IsZero() {
		var ors []string
		var oargs []any
		if n := len(f.Origin.Senders); n > 0 {
			ors = append(ors, `sender IN (`+placeholders(n)+`)`)
			oargs = append(oargs, anySlice(f.Origin.Senders)...)
		}
		if n := len(f.Origin.Hosts); n > 0 {
			host := `lowerUTF8(host) IN (` + strings.TrimSuffix(strings.Repeat("lowerUTF8(?),", n), ",") + `)`
			oargs = append(oargs, anySlice(f.Origin.Hosts)...)
			if m := len(f.Origin.HostsExceptSenders); m > 0 {
				host += ` AND sender NOT IN (` + placeholders(m) + `)`
				oargs = append(oargs, anySlice(f.Origin.HostsExceptSenders)...)
			}
			ors = append(ors, `(`+host+`)`)
		}
		add(`(`+strings.Join(ors, ` OR `)+`)`, oargs...)
	}
	if f.Mention != "" {
		// The substring test is far cheaper than the regex, so it runs first.
		ors := []string{`sender = ?`, `(positionCaseInsensitive(message, ?) > 0 AND match(message, ?))`}
		oargs := []any{f.Mention, f.Mention, goRegex + logstore.MentionRegex(f.Mention)}
		for _, name := range logstore.IPFields {
			ors = append(ors, `(mapContains(fields, ?) AND fields[?] = ?)`)
			oargs = append(oargs, name, name, f.Mention)
		}
		add(`(`+strings.Join(ors, ` OR `)+`)`, oargs...)
	}
	if f.TraceID != "" {
		add(`trace_id = ?`, f.TraceID)
	}
	if f.SpanID != "" {
		add(`span_id = ?`, f.SpanID)
	}
	if len(conds) == 0 {
		return "true", nil
	}
	return strings.Join(conds, " AND "), args
}

// daysIn lists the days that can hold lines in [f.From, f.To), newest first.
func (e *Engine) daysIn(ctx context.Context, f logstore.Filter) ([]time.Time, error) {
	days, err := e.Days(ctx)
	if err != nil {
		return nil, err
	}
	days = slices.DeleteFunc(days, func(d time.Time) bool {
		return (!f.From.IsZero() && d.Add(24*time.Hour).Compare(f.From) <= 0) || (!f.To.IsZero() && d.Compare(f.To) >= 0)
	})
	slices.Reverse(days)
	return days, nil
}

// inDay narrows f's time range to day.
func inDay(f logstore.Filter, day time.Time) logstore.Filter {
	if end := day.Add(24 * time.Hour); f.To.IsZero() || f.To.After(end) {
		f.To = end
	}
	if f.From.Before(day) {
		f.From = day
	}
	return f
}

func searchCursor(t time.Time, id uint64) logstore.Cursor {
	return logstore.Cursor(strconv.FormatInt(t.UnixMicro(), 10) + "." + strconv.FormatUint(id, 10))
}

func parseSearchCursor(c logstore.Cursor) (time.Time, uint64, error) {
	us, id, ok := strings.Cut(string(c), ".")
	t, err1 := strconv.ParseInt(us, 10, 64)
	n, err2 := strconv.ParseUint(id, 10, 64)
	if !ok || err1 != nil || err2 != nil || time.UnixMicro(t).UTC().After(maxTime) || time.UnixMicro(t).UTC().Before(minTime) {
		return time.Time{}, 0, logstore.ErrBadCursor
	}
	return time.UnixMicro(t).UTC(), n, nil
}

func lines(rs []row) []logstore.LogLine {
	out := make([]logstore.LogLine, len(rs))
	for i, r := range rs {
		out[i] = r.line
	}
	return out
}

// Search returns matching lines newest first, one day at a time, so a search cut short
// by its deadline still has the newest days and a Next that goes on.
func (e *Engine) Search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (logstore.Page, error) {
	if err := f.Validate(); err != nil {
		return logstore.Page{}, err
	}
	limit := f.PageSize()
	cond, args := where(f)
	var after time.Time
	var afterID uint64
	if page != "" {
		var err error
		if after, afterID, err = parseSearchCursor(page); err != nil {
			return logstore.Page{}, err
		}
	}
	out := logstore.Page{}
	// resume is where a search cut short at the top of day continues: the cursor the caller
	// gave if it is inside the day, otherwise the day's last moment.
	resume := func(top time.Time) logstore.Cursor {
		if page != "" && after.Before(top) {
			return page
		}
		return searchCursor(top, math.MaxInt64)
	}
	days, err := e.daysIn(ctx, f)
	if isDeadline(ctx, err) {
		out.Incomplete, out.Next = true, resume(maxTime)
		return out, nil
	}
	if err != nil {
		return logstore.Page{}, err
	}
	var got []row
	for _, d := range days {
		if page != "" && logstore.Day(after).Before(d) {
			continue
		}
		q := `SELECT ` + columns + ` FROM ` + e.table() + ` WHERE ` + cond
		a := slices.Clone(args)
		if page != "" {
			q += ` AND (time < ` + micros + ` OR (time = ` + micros + ` AND id < ?))`
			a = append(a, after.UnixMicro(), after.UnixMicro(), afterID)
		}
		q += ` ORDER BY time DESC, id DESC LIMIT ` + strconv.Itoa(limit+1-len(got))
		rs, err := e.queryDay(ctx, q, a, d)
		if isDeadline(ctx, err) {
			out.Incomplete = true
			if len(got) == 0 {
				out.Next = resume(d.Add(24*time.Hour - time.Microsecond))
			}
			break
		}
		if err != nil {
			return logstore.Page{}, err
		}
		n, err := e.scanned(ctx, d, f)
		if isDeadline(ctx, err) {
			out.Incomplete = true
			got = append(got, rs...)
			break
		}
		if err != nil {
			return logstore.Page{}, err
		}
		out.Scanned += n
		got = append(got, rs...)
		if len(got) > limit {
			break
		}
	}
	if len(got) > limit {
		got = got[:limit]
		out.Next = searchCursor(got[limit-1].line.Time, got[limit-1].id)
	} else if out.Incomplete && len(got) > 0 {
		out.Next = searchCursor(got[len(got)-1].line.Time, got[len(got)-1].id)
	}
	out.Lines = lines(got)
	return out, nil
}

// queryDay runs q, whose condition is limited to day by a time range added here.
func (e *Engine) queryDay(ctx context.Context, q string, args []any, day time.Time) ([]row, error) {
	// The day's range goes in front so the primary key narrows the read to the day.
	q = strings.Replace(q, ` WHERE `, ` WHERE `+dayCond+` AND `, 1)
	return e.query(ctx, q, append(dayArgs(day), args...)...)
}

// scanned counts the lines of a day inside f's time range.
func (e *Engine) scanned(ctx context.Context, day time.Time, f logstore.Filter) (int64, error) {
	cond, args := where(inDay(logstore.Filter{From: f.From, To: f.To}, day))
	var n uint64
	err := e.read.QueryRow(e.rctx(ctx), `SELECT count() FROM `+e.table()+` WHERE `+cond, args...).Scan(&n)
	return int64(n), err
}

// Tail follows the log in arrival order, by id. Each poll is one short query; none stays
// open.
func (e *Engine) Tail(ctx context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error) {
	if err := f.Validate(); err != nil {
		return logstore.TailPage{}, err
	}
	limit := f.PageSize()
	head := e.committed.Load()
	var from uint64
	if after != "" {
		n, err := strconv.ParseUint(string(after), 10, 64)
		if err != nil {
			return logstore.TailPage{}, logstore.ErrBadCursor
		}
		if n > head {
			// Ids go on from the highest stored one after a restart, which a delete may have
			// lowered: lines the cursor hasn't seen would seem seen.
			return logstore.TailPage{}, logstore.ErrStaleCursor
		}
		from = n
	}
	cond, args := where(f)
	q := `SELECT ` + columns + ` FROM ` + e.table() + ` WHERE ` + cond + ` AND id > ? AND id <= ?`
	args = append(args, from, head)
	if after == "" {
		q += ` ORDER BY id DESC LIMIT ` + strconv.Itoa(limit)
	} else {
		q += ` ORDER BY id LIMIT ` + strconv.Itoa(limit)
	}
	got, err := e.query(ctx, q, args...)
	if err != nil {
		return logstore.TailPage{}, err
	}
	next := head
	if after == "" {
		slices.Reverse(got)
	} else if len(got) >= limit {
		next = got[limit-1].id
	}
	return logstore.TailPage{Lines: lines(got), Next: logstore.Cursor(strconv.FormatUint(next, 10))}, nil
}

// Session returns the lines of one span, oldest first.
func (e *Engine) Session(ctx context.Context, spanID string) ([]logstore.LogLine, error) {
	if spanID == "" {
		return nil, nil
	}
	got, err := e.query(ctx, `SELECT `+columns+` FROM `+e.table()+` WHERE span_id = ? ORDER BY time, id LIMIT `+strconv.Itoa(logstore.SessionLimit), spanID)
	if err != nil {
		return nil, err
	}
	return lines(got), nil
}

// Count counts matching lines, in buckets of the given width or in total.
func (e *Engine) Count(ctx context.Context, f logstore.Filter, bucket time.Duration) ([]logstore.Bucket, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	cond, args := where(f)
	width := bucket.Microseconds()
	if width <= 0 {
		var n uint64
		if err := e.read.QueryRow(e.rctx(ctx), `SELECT count() FROM `+e.table()+` WHERE `+cond, args...).Scan(&n); err != nil {
			return nil, err
		}
		return []logstore.Bucket{{Start: f.From.UTC(), Count: int64(n)}}, nil
	}
	rows, err := e.read.Query(e.rctx(ctx), `SELECT intDiv(toUnixTimestamp64Micro(time), toInt64(?)) * toInt64(?) AS b, count() FROM `+
		e.table()+` WHERE `+cond+` GROUP BY b ORDER BY b`, append([]any{width, width}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []logstore.Bucket
	for rows.Next() {
		var start int64
		var n uint64
		if err := rows.Scan(&start, &n); err != nil {
			return nil, err
		}
		out = append(out, logstore.Bucket{Start: time.UnixMicro(start).UTC(), Count: int64(n)})
	}
	return out, rows.Err()
}

// Facets counts the values of the filterable columns among the lines matching f, a day
// at a time, newest first.
func (e *Engine) Facets(ctx context.Context, f logstore.Filter, perFacet int) (logstore.Facets, error) {
	if err := f.Validate(); err != nil {
		return logstore.Facets{}, err
	}
	var out logstore.Facets
	dims := []struct {
		col  string
		drop func(*logstore.Filter)
		into *[]logstore.Facet
	}{
		{"source", func(f *logstore.Filter) { f.Sources = nil }, &out.Sources},
		{"host", func(f *logstore.Filter) { f.Hosts = nil }, &out.Hosts},
		{"app", func(f *logstore.Filter) { f.Apps = nil }, &out.Apps},
		{"unit", func(f *logstore.Filter) { f.Units = nil }, &out.Units},
		{"container", func(f *logstore.Filter) { f.Containers = nil }, &out.Containers},
	}
	days, err := e.daysIn(ctx, f)
	if isDeadline(ctx, err) {
		out.Incomplete = true
		return out, nil
	}
	if err != nil {
		return logstore.Facets{}, err
	}
	for _, d := range dims {
		own := f
		d.drop(&own)
		counts := map[string]int64{}
		for _, day := range days {
			cond, args := where(inDay(own, day))
			rows, err := e.read.Query(e.rctx(ctx), `SELECT `+d.col+`, count() FROM `+e.table()+` WHERE `+cond+` AND `+d.col+` != '' GROUP BY `+d.col, args...)
			if isDeadline(ctx, err) {
				out.Incomplete = true
				break
			}
			if err != nil {
				return logstore.Facets{}, err
			}
			for rows.Next() {
				var v string
				var n uint64
				if err := rows.Scan(&v, &n); err != nil {
					rows.Close()
					return logstore.Facets{}, err
				}
				counts[v] += int64(n)
			}
			err = rows.Err()
			rows.Close()
			if isDeadline(ctx, err) {
				out.Incomplete = true
				break
			}
			if err != nil {
				return logstore.Facets{}, err
			}
		}
		list := make([]logstore.Facet, 0, len(counts))
		for v, n := range counts {
			list = append(list, logstore.Facet{Value: v, Count: n})
		}
		slices.SortFunc(list, func(a, b logstore.Facet) int {
			if c := cmp.Compare(b.Count, a.Count); c != 0 {
				return c
			}
			return strings.Compare(a.Value, b.Value)
		})
		if perFacet > 0 && len(list) > perFacet {
			list = list[:perFacet]
		}
		*d.into = list
	}
	return out, nil
}

// ExportDay streams the day's lines, oldest first. The table is ordered by time and id,
// so the server reads the day in order and sends rows as it goes.
func (e *Engine) ExportDay(ctx context.Context, day time.Time) iter.Seq2[logstore.LogLine, error] {
	return func(yield func(logstore.LogLine, error) bool) {
		rows, err := e.long.Query(exportCtx(ctx), chconn.Export, `SELECT `+columns+` FROM `+e.table()+` WHERE `+dayCond+` ORDER BY time, id`, dayArgs(day)...)
		if err != nil {
			yield(logstore.LogLine{}, err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRow(rows)
			if !yield(r.line, err) || err != nil {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(logstore.LogLine{}, err)
		}
	}
}

// importBatch is how many lines one insert into the staging table carries.
const importBatch = 20_000

// ImportDay replaces the day with lines. It fills a staging table with the same shape,
// then swaps its partition in with REPLACE PARTITION, which is atomic, so a failure
// leaves the old day untouched.
func (e *Engine) ImportDay(ctx context.Context, day time.Time, lines iter.Seq2[logstore.LogLine, error]) (int64, error) {
	day = logstore.Day(day)
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if err := e.owned(); err != nil {
		return 0, err
	}
	if err := e.settle(ctx); err != nil {
		return 0, err
	}
	// Every import has a staging table of its own: a statement that was given up on can still
	// run on the server later.
	e.imports++
	staging := fmt.Sprintf("`%s`.log_lines_import_%s_%d", e.db, e.own.Instance(), e.imports)
	defer func() {
		if e.unsettled != nil {
			return // settle drops it
		}
		_ = e.long.DropStaging(context.WithoutCancel(ctx), staging, true)
	}()
	if err := e.long.Exec(ctx, chconn.Build, `CREATE TABLE `+staging+` AS `+e.table()); err != nil {
		return 0, err
	}
	e.last.mixed = true
	n, top, err := e.fill(ctx, staging, day, lines)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		// An empty day has no partition.
		return 0, e.dropPartition(ctx, day)
	}
	if err := e.swap(ctx, `REPLACE PARTITION ID '`+partitionID(day)+`' FROM `+staging, staging); err != nil {
		return 0, fmt.Errorf("replacing %s: %w", partitionID(day), err)
	}
	if top > e.committed.Load() {
		e.committed.Store(top)
	}
	return n, nil
}

// fill inserts the lines into table in batches, returning how many and the newest id.
func (e *Engine) fill(ctx context.Context, table string, day time.Time, lines iter.Seq2[logstore.LogLine, error]) (n int64, top uint64, err error) {
	var b driver.Batch
	flush := func() error {
		if b == nil {
			return nil
		}
		err := b.Send()
		b = nil
		return err
	}
	for l, lerr := range lines {
		if lerr == nil {
			l = norm(l)
			if lerr = validate(l); lerr == nil && !logstore.Day(l.Time).Equal(day) {
				lerr = fmt.Errorf("%w: %s on %s", logstore.ErrWrongDay, l.Time.UTC().Format(time.RFC3339), day.Format("2006-01-02"))
			}
		}
		if lerr != nil {
			if b != nil {
				_ = b.Abort()
			}
			return 0, 0, lerr
		}
		if b == nil {
			if b, err = e.write.PrepareBatch(insertCtx(ctx, ""), `INSERT INTO `+table+` (`+insertColumns+`)`); err != nil {
				return 0, 0, err
			}
		}
		top = e.nextID.Add(1)
		if err := appendRow(b, top, l); err != nil {
			_ = b.Abort()
			return 0, 0, err
		}
		n++
		if n%importBatch == 0 {
			if err := flush(); err != nil {
				return 0, 0, err
			}
		}
	}
	return n, top, flush()
}

// severityName is the SQL of a line's severity by name, as Severity.String has it.
var severityName = func() string {
	var names []string
	for s := logstore.Emergency; s <= logstore.Debug; s++ {
		names = append(names, "'"+s.String()+"'")
	}
	return "[" + strings.Join(names, ", ") + "][severity + 1]"
}()

// groupSQL is the SQL of what lines are grouped by and the conditions that follow from it,
// each with its arguments. Lines with no value are left out of a real group. A map answers
// a missing key with "", which is the same as no value.
func groupSQL(by logstore.Group) (value string, valueArgs []any, cond string, condArgs []any) {
	value = `''`
	switch {
	case by.Field != "":
		value, valueArgs = `fields[?]`, []any{by.Field}
	case by.Column == "severity":
		value = severityName
	case by.Column != "":
		value = by.Column
	default:
		return value, nil, "", nil
	}
	cond, condArgs = ` AND `+value+` != ''`, slices.Clone(valueArgs)
	if len(by.Only) > 0 {
		cond += ` AND ` + value + ` IN (` + placeholders(len(by.Only)) + `)`
		condArgs = slices.Concat(condArgs, valueArgs, anySlice(by.Only))
	}
	return value, valueArgs, cond, condArgs
}

// CountBy counts matching lines per value of a column or field, in one query.
func (e *Engine) CountBy(ctx context.Context, f logstore.Filter, by logstore.Group, bucket time.Duration) ([]logstore.GroupCount, error) {
	if err := errors.Join(f.Validate(), by.Validate()); err != nil {
		return nil, err
	}
	cond, condArgs := where(f)
	value, valueArgs, extra, extraArgs := groupSQL(by)
	cond, condArgs = cond+extra, append(condArgs, extraArgs...)
	width := bucket.Microseconds()
	span, spanArgs := `toInt64(0)`, []any(nil)
	if width > 0 {
		span, spanArgs = `intDiv(toUnixTimestamp64Micro(time), toInt64(?)) * toInt64(?)`, []any{width, width}
	}
	rows, err := e.read.Query(e.rctx(ctx), `SELECT `+value+` AS v, `+span+` AS b, count() FROM `+e.table()+` WHERE `+cond+` GROUP BY v, b`,
		slices.Concat(valueArgs, spanArgs, condArgs)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []logstore.GroupCount
	for rows.Next() {
		var gc logstore.GroupCount
		var start int64
		var n uint64
		if err := rows.Scan(&gc.Value, &start, &n); err != nil {
			return nil, err
		}
		gc.Count = int64(n)
		if width > 0 {
			gc.Start = time.UnixMicro(start).UTC()
		}
		out = append(out, gc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b logstore.GroupCount) int {
		if c := strings.Compare(a.Value, b.Value); c != 0 {
			return c
		}
		return a.Start.Compare(b.Start)
	})
	return out, nil
}

// TopBy counts matching lines per value and returns the busiest values with more than
// moreThan lines. The server groups and keeps the top, so a field with a value on every
// line sends back limit values, not every line's.
func (e *Engine) TopBy(ctx context.Context, f logstore.Filter, by logstore.Group, moreThan int64, limit int) (logstore.Top, error) {
	if err := errors.Join(f.Validate(), by.Validate()); err != nil {
		return logstore.Top{}, err
	}
	cond, condArgs := where(f)
	value, valueArgs, extra, extraArgs := groupSQL(by)
	cond, condArgs = cond+extra, append(condArgs, extraArgs...)
	if limit <= 0 {
		limit = math.MaxInt32
	}
	rows, err := e.read.Query(e.rctx(ctx), `SELECT v, c, count() OVER () FROM (SELECT `+value+` AS v, count() AS c FROM `+e.table()+` WHERE `+cond+
		` GROUP BY v HAVING c > toUInt64(?)) ORDER BY c DESC, v LIMIT ?`,
		slices.Concat(valueArgs, condArgs, []any{max(moreThan, 0), int64(limit)})...)
	if err != nil {
		return logstore.Top{}, err
	}
	defer rows.Close()
	var out logstore.Top
	for rows.Next() {
		var fc logstore.Facet
		var n, total uint64
		if err := rows.Scan(&fc.Value, &n, &total); err != nil {
			return logstore.Top{}, err
		}
		fc.Count, out.Total = int64(n), int(total)
		out.Values = append(out.Values, fc)
	}
	return out, rows.Err()
}
