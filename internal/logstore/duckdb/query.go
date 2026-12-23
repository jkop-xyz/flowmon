package duckdb

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	duck "github.com/duckdb/duckdb-go/v2"

	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

const columns = `id, time, received, source, sender, host, app, unit, container, severity, message, fields, trace_id, span_id`

// row is a stored line with its id.
type row struct {
	id   uint64
	line logstore.LogLine
}

func scanRow(rows *sql.Rows) (row, error) {
	var r row
	var sev uint8
	var fields any
	l := &r.line
	if err := rows.Scan(&r.id, &l.Time, &l.Received, &l.Source, &l.Sender, &l.Host, &l.App, &l.Unit, &l.Container,
		&sev, &l.Message, &fields, &l.TraceID, &l.SpanID); err != nil {
		return row{}, err
	}
	l.Time, l.Received, l.Severity = l.Time.UTC(), l.Received.UTC(), logstore.Severity(sev)
	if m, ok := fields.(duck.OrderedMap); ok && m.Len() > 0 {
		keys, vals := m.Keys(), m.Values()
		l.Fields = make(map[string]string, len(keys))
		for i, k := range keys {
			l.Fields[fmt.Sprint(k)] = fmt.Sprint(vals[i])
		}
	}
	return r, nil
}

func (e *Engine) query(ctx context.Context, q string, args ...any) ([]row, error) {
	rows, err := e.db.QueryContext(ctx, q, args...)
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

// where builds the conditions a Filter makes, and their arguments.
func where(f logstore.Filter) (string, []any) {
	var conds []string
	var args []any
	add := func(cond string, a ...any) {
		conds = append(conds, cond)
		args = append(args, a...)
	}
	if !f.From.IsZero() {
		add(`time >= ?`, f.From.UTC())
	}
	if !f.To.IsZero() {
		add(`time < ?`, f.To.UTC())
	}
	for col, vals := range map[string][]string{"source": f.Sources, "host": f.Hosts, "app": f.Apps, "unit": f.Units, "container": f.Containers} {
		if len(vals) == 0 {
			continue
		}
		add(col+` IN (`+strings.TrimSuffix(strings.Repeat("?,", len(vals)), ",")+`)`, anySlice(vals)...)
	}
	if len(f.ExcludeSources) > 0 {
		add(`source NOT IN (`+strings.TrimSuffix(strings.Repeat("?,", len(f.ExcludeSources)), ",")+`)`, anySlice(f.ExcludeSources)...)
	}
	if f.AtLeast != nil {
		add(`severity <= ?`, uint8(*f.AtLeast))
	}
	if f.AtMost != nil {
		add(`severity >= ?`, uint8(*f.AtMost))
	}
	if f.Text != "" {
		add(`contains(lower(message), lower(?))`, f.Text)
	}
	if f.Anywhere != "" {
		var ors []string
		var oargs []any
		for _, col := range []string{"message", "host", "app", "unit", "container", "sender"} {
			ors = append(ors, `contains(lower(`+col+`), lower(?))`)
			oargs = append(oargs, f.Anywhere)
		}
		ors = append(ors, `trace_id = lower(?)`, `span_id = lower(?)`,
			`len(list_filter(map_entries(fields), lambda e: e.key <> '`+logstore.CursorField+`' AND contains(lower(e.value), lower(?)))) > 0`)
		add(`(`+strings.Join(ors, ` OR `)+`)`, append(oargs, f.Anywhere, f.Anywhere, f.Anywhere)...)
	}
	if f.Regex != "" {
		add(`regexp_matches(message, ?)`, f.Regex)
	}
	for k, v := range f.Fields {
		add(`element_at(fields, ?)[1] = ?`, k, v)
	}
	if f.Origin.None {
		add(`false`)
	} else if !f.Origin.IsZero() {
		var ors []string
		var oargs []any
		marks := func(n int, each string) string { return strings.TrimSuffix(strings.Repeat(each+",", n), ",") }
		if n := len(f.Origin.Senders); n > 0 {
			ors = append(ors, `sender IN (`+marks(n, "?")+`)`)
			oargs = append(oargs, anySlice(f.Origin.Senders)...)
		}
		if n := len(f.Origin.Hosts); n > 0 {
			host := `lower(host) IN (` + marks(n, "lower(?)") + `)`
			oargs2 := anySlice(f.Origin.Hosts)
			if m := len(f.Origin.HostsExceptSenders); m > 0 {
				host += ` AND sender NOT IN (` + marks(m, "?") + `)`
				oargs2 = append(oargs2, anySlice(f.Origin.HostsExceptSenders)...)
			}
			ors = append(ors, `(`+host+`)`)
			oargs = append(oargs, oargs2...)
		}
		add(`(`+strings.Join(ors, ` OR `)+`)`, oargs...)
	}
	if f.Mention != "" {
		// The substring test is far cheaper than the regex, so it runs first.
		ors := []string{`sender = ?`, `(contains(lower(message), ?) AND regexp_matches(message, ?))`}
		oargs := []any{f.Mention, strings.ToLower(f.Mention), logstore.MentionRegex(f.Mention)}
		for _, name := range logstore.IPFields {
			ors = append(ors, `element_at(fields, ?)[1] = ?`)
			oargs = append(oargs, name, f.Mention)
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

func anySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// tables lists the day tables that can hold lines in [from, to), newest day first.
func (e *Engine) tables(f logstore.Filter) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	days := make([]time.Time, 0, len(e.days))
	for d := range e.days {
		if (!f.From.IsZero() && d.Add(24*time.Hour).Compare(f.From) <= 0) || (!f.To.IsZero() && d.Compare(f.To) >= 0) {
			continue
		}
		days = append(days, d)
	}
	slices.SortFunc(days, func(a, b time.Time) int { return b.Compare(a) })
	out := make([]string, len(days))
	for i, d := range days {
		out[i] = e.days[d]
	}
	return out
}

func searchCursor(r row) logstore.Cursor {
	return logstore.Cursor(strconv.FormatInt(r.line.Time.UnixMicro(), 10) + "." + strconv.FormatUint(r.id, 10))
}

func parseSearchCursor(c logstore.Cursor) (time.Time, uint64, error) {
	us, id, ok := strings.Cut(string(c), ".")
	t, err1 := strconv.ParseInt(us, 10, 64)
	n, err2 := strconv.ParseUint(id, 10, 64)
	if !ok || err1 != nil || err2 != nil {
		return time.Time{}, 0, logstore.ErrBadCursor
	}
	return time.UnixMicro(t).UTC(), n, nil
}

// Search returns matching lines newest first.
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
	var got []row
	out := logstore.Page{}
	for _, t := range e.tables(f) {
		if page != "" && logstore.Day(after).Before(dayOf(t)) {
			continue
		}
		q := `SELECT ` + columns + ` FROM ` + t + ` WHERE ` + cond
		a := slices.Clone(args)
		if page != "" {
			q += ` AND (time < ? OR (time = ? AND id < ?))`
			a = append(a, after, after, afterID)
		}
		q += ` ORDER BY time DESC, id DESC LIMIT ` + strconv.Itoa(limit+1-len(got))
		rs, err := e.query(ctx, q, a...)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// Resume in this day: its lines all sort before the end of the day.
			out.Incomplete = true
			if len(got) == 0 {
				top := dayOf(t).Add(24*time.Hour - time.Microsecond)
				if page != "" && after.Before(top) {
					out.Next = page
				} else {
					out.Next = searchCursor(row{id: math.MaxInt64, line: logstore.LogLine{Time: top}})
				}
			}
			break
		}
		if err != nil {
			return logstore.Page{}, err
		}
		n, err := e.scanned(ctx, t, f)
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
		out.Next = searchCursor(got[limit-1])
	} else if out.Incomplete && len(got) > 0 {
		out.Next = searchCursor(got[len(got)-1])
	}
	out.Lines = lines(got)
	return out, nil
}

// scanned counts the lines of a day table inside f's time range.
func (e *Engine) scanned(ctx context.Context, table string, f logstore.Filter) (int64, error) {
	cond, args := where(logstore.Filter{From: f.From, To: f.To})
	var n int64
	err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE `+cond, args...).Scan(&n)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 0, nil
	}
	return n, err
}

// dayOf is the day a table name holds.
func dayOf(table string) time.Time {
	t, _ := time.Parse("20060102", strings.TrimPrefix(table, "logs_"))
	return t.UTC()
}

func lines(rs []row) []logstore.LogLine {
	out := make([]logstore.LogLine, len(rs))
	for i, r := range rs {
		out[i] = r.line
	}
	return out
}

// Tail follows the log in arrival order.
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
	// Every table that may hold lines newer than from: the id order isn't the day order,
	// because a late line goes to its own old day.
	e.mu.Lock()
	var tables []string
	for _, name := range e.days {
		if e.maxID[name] > from {
			tables = append(tables, name)
		}
	}
	e.mu.Unlock()
	var got []row
	for _, t := range tables {
		q := `SELECT ` + columns + ` FROM ` + t + ` WHERE ` + cond + ` AND id > ? AND id <= ?`
		a := append(slices.Clone(args), from, head)
		if after == "" {
			q += ` ORDER BY id DESC LIMIT ` + strconv.Itoa(limit)
		} else {
			q += ` ORDER BY id LIMIT ` + strconv.Itoa(limit)
		}
		rs, err := e.query(ctx, q, a...)
		if err != nil {
			return logstore.TailPage{}, err
		}
		got = append(got, rs...)
	}
	slices.SortFunc(got, func(a, b row) int { return cmpID(a.id, b.id) })
	next := head
	if after == "" {
		if len(got) > limit {
			got = got[len(got)-limit:]
		}
	} else if len(got) >= limit {
		got = got[:limit]
		next = got[limit-1].id
	}
	return logstore.TailPage{Lines: lines(got), Next: logstore.Cursor(strconv.FormatUint(next, 10))}, nil
}

func cmpID(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Session returns the lines of one span, oldest first.
func (e *Engine) Session(ctx context.Context, spanID string) ([]logstore.LogLine, error) {
	if spanID == "" {
		return nil, nil
	}
	var got []row
	for _, t := range e.tables(logstore.Filter{}) {
		rs, err := e.query(ctx, `SELECT `+columns+` FROM `+t+` WHERE span_id = ? ORDER BY time, id LIMIT `+strconv.Itoa(logstore.SessionLimit), spanID)
		if err != nil {
			return nil, err
		}
		got = append(got, rs...)
	}
	slices.SortFunc(got, func(a, b row) int {
		if c := a.line.Time.Compare(b.line.Time); c != 0 {
			return c
		}
		return cmpID(a.id, b.id)
	})
	if len(got) > logstore.SessionLimit {
		got = got[:logstore.SessionLimit]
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
	totals := map[int64]int64{}
	for _, t := range e.tables(f) {
		var q string
		a := slices.Clone(args)
		if width <= 0 {
			q = `SELECT 0, count(*) FROM ` + t + ` WHERE ` + cond
		} else {
			q = `SELECT (epoch_us(time) // ?) * ? AS b, count(*) FROM ` + t + ` WHERE ` + cond + ` GROUP BY b`
			a = append([]any{width, width}, a...)
		}
		rows, err := e.db.QueryContext(ctx, q, a...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var start, n int64
			if err := rows.Scan(&start, &n); err != nil {
				rows.Close()
				return nil, err
			}
			totals[start] += n
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	if width <= 0 {
		return []logstore.Bucket{{Start: f.From.UTC(), Count: totals[0]}}, nil
	}
	out := make([]logstore.Bucket, 0, len(totals))
	for start, n := range totals {
		if n > 0 {
			out = append(out, logstore.Bucket{Start: time.UnixMicro(start).UTC(), Count: n})
		}
	}
	slices.SortFunc(out, func(a, b logstore.Bucket) int { return a.Start.Compare(b.Start) })
	return out, nil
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
// each with its arguments. Lines with no value are left out of a real group.
func groupSQL(by logstore.Group) (value string, valueArgs []any, cond string, condArgs []any) {
	value = `''`
	switch {
	case by.Field != "":
		value, valueArgs = `coalesce(element_at(fields, ?)[1], '')`, []any{by.Field}
	case by.Column == "severity":
		value = severityName
	case by.Column != "":
		value = by.Column
	default:
		return value, nil, "", nil
	}
	cond, condArgs = ` AND `+value+` <> ''`, slices.Clone(valueArgs)
	if len(by.Only) > 0 {
		cond += ` AND ` + value + ` IN (` + strings.TrimSuffix(strings.Repeat("?,", len(by.Only)), ",") + `)`
		condArgs = slices.Concat(condArgs, valueArgs, anySlice(by.Only))
	}
	return value, valueArgs, cond, condArgs
}

// CountBy counts matching lines per value of a column or field.
func (e *Engine) CountBy(ctx context.Context, f logstore.Filter, by logstore.Group, bucket time.Duration) ([]logstore.GroupCount, error) {
	if err := errors.Join(f.Validate(), by.Validate()); err != nil {
		return nil, err
	}
	cond, condArgs := where(f)
	value, valueArgs, extra, extraArgs := groupSQL(by)
	cond, condArgs = cond+extra, append(condArgs, extraArgs...)
	width := bucket.Microseconds()
	span, spanArgs := `0`, []any(nil)
	if width > 0 {
		span, spanArgs = `(epoch_us(time) // ?) * ?`, []any{width, width}
	}
	args := slices.Concat(valueArgs, spanArgs, condArgs)
	type key struct {
		value string
		start int64
	}
	totals := map[key]int64{}
	for _, t := range e.tables(f) {
		rows, err := e.db.QueryContext(ctx, `SELECT `+value+` AS v, `+span+` AS b, count(*) FROM `+t+` WHERE `+cond+` GROUP BY v, b`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k key
			var n int64
			if err := rows.Scan(&k.value, &k.start, &n); err != nil {
				rows.Close()
				return nil, err
			}
			totals[k] += n
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	out := make([]logstore.GroupCount, 0, len(totals))
	for k, n := range totals {
		if n > 0 {
			gc := logstore.GroupCount{Value: k.value, Count: n}
			if width > 0 {
				gc.Start = time.UnixMicro(k.start).UTC()
			}
			out = append(out, gc)
		}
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
// moreThan lines. A value's lines may be in several day tables, so the tables are counted
// together, not one by one.
func (e *Engine) TopBy(ctx context.Context, f logstore.Filter, by logstore.Group, moreThan int64, limit int) (logstore.Top, error) {
	if err := errors.Join(f.Validate(), by.Validate()); err != nil {
		return logstore.Top{}, err
	}
	cond, condArgs := where(f)
	value, valueArgs, extra, extraArgs := groupSQL(by)
	cond, condArgs = cond+extra, append(condArgs, extraArgs...)
	var parts []string
	var args []any
	for _, t := range e.tables(f) {
		parts = append(parts, `SELECT `+value+` AS v FROM `+t+` WHERE `+cond)
		args = slices.Concat(args, valueArgs, condArgs)
	}
	if len(parts) == 0 {
		return logstore.Top{}, nil
	}
	if limit <= 0 {
		limit = math.MaxInt32
	}
	rows, err := e.db.QueryContext(ctx, `SELECT v, c, count(*) OVER () FROM (SELECT v, count(*) AS c FROM (`+strings.Join(parts, ` UNION ALL `)+
		`) GROUP BY v HAVING count(*) > ?) ORDER BY c DESC, v LIMIT ?`, append(args, moreThan, limit)...)
	if err != nil {
		return logstore.Top{}, err
	}
	defer rows.Close()
	var out logstore.Top
	for rows.Next() {
		var fc logstore.Facet
		if err := rows.Scan(&fc.Value, &fc.Count, &out.Total); err != nil {
			return logstore.Top{}, err
		}
		out.Values = append(out.Values, fc)
	}
	return out, rows.Err()
}

// ExportDay streams the day's lines, oldest first.
func (e *Engine) ExportDay(ctx context.Context, day time.Time) iter.Seq2[logstore.LogLine, error] {
	return func(yield func(logstore.LogLine, error) bool) {
		name, ok := e.table(day)
		if !ok {
			return
		}
		rows, err := e.db.QueryContext(ctx, `SELECT `+columns+` FROM `+name+` ORDER BY time, id`)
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

// ImportDay replaces the day with lines. It fills a new table and swaps it in, so a
// failure leaves the old day untouched.
func (e *Engine) ImportDay(ctx context.Context, day time.Time, lines iter.Seq2[logstore.LogLine, error]) (int64, error) {
	day = logstore.Day(day)
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	name := tableName(day)
	tmp := name + "_import"
	if _, err := e.db.ExecContext(ctx, `DROP TABLE IF EXISTS `+tmp); err != nil {
		return 0, err
	}
	if _, err := e.db.ExecContext(ctx, `CREATE TABLE `+tmp+` `+dayColumns); err != nil {
		return 0, err
	}
	n, top, err := e.fill(ctx, tmp, day, lines)
	if err == nil && n == 0 {
		// An empty day is no table.
		_, _ = e.db.ExecContext(ctx, `DROP TABLE `+tmp)
		return 0, e.dropDay(ctx, day)
	}
	if err != nil {
		_, _ = e.db.ExecContext(context.WithoutCancel(ctx), `DROP TABLE IF EXISTS `+tmp)
		return 0, err
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{`DROP TABLE IF EXISTS ` + name, `ALTER TABLE ` + tmp + ` RENAME TO ` + name} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO log_days VALUES (?, ?) ON CONFLICT DO NOTHING`, day, name); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	e.mu.Lock()
	e.days[day], e.maxID[name] = name, top
	e.mu.Unlock()
	if top > e.committed.Load() {
		e.committed.Store(top)
	}
	return n, nil
}

// fill appends the lines to table, returning how many and the newest id.
func (e *Engine) fill(ctx context.Context, table string, day time.Time, lines iter.Seq2[logstore.LogLine, error]) (n int64, top uint64, err error) {
	conn, err := e.db.Conn(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close()
	err = conn.Raw(func(dc any) error {
		app, err := duck.NewAppenderFromConn(duckfile.Native(dc), "", table)
		if err != nil {
			return err
		}
		for l, lerr := range lines {
			if lerr == nil {
				if lerr = validate(l); lerr == nil && !logstore.Day(l.Time).Equal(day) {
					lerr = fmt.Errorf("%w: %s on %s", logstore.ErrWrongDay, l.Time.UTC().Format(time.RFC3339), day.Format("2006-01-02"))
				}
			}
			if lerr != nil {
				_ = app.Close()
				return lerr
			}
			top = e.nextID.Add(1)
			if err = appendRow(app, top, l); err != nil {
				_ = app.Close()
				return err
			}
			n++
		}
		return app.Close()
	})
	return n, top, err
}

// Facets counts the values of the filterable columns among the lines matching f.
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
	for _, d := range dims {
		own := f
		d.drop(&own)
		cond, args := where(own)
		counts := map[string]int64{}
		for _, t := range e.tables(own) {
			rows, err := e.db.QueryContext(ctx, `SELECT `+d.col+`, count(*) FROM `+t+` WHERE `+cond+` AND `+d.col+` <> '' GROUP BY `+d.col, args...)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				out.Incomplete = true
				break
			}
			if err != nil {
				return logstore.Facets{}, err
			}
			for rows.Next() {
				var v string
				var n int64
				if err := rows.Scan(&v, &n); err != nil {
					rows.Close()
					return logstore.Facets{}, err
				}
				counts[v] += n
			}
			err = rows.Err()
			rows.Close()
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
