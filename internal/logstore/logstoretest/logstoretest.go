// Package logstoretest is the test suite every logstore.Engine must pass. An engine is
// done when its package test calls Run and it passes. The suite checks every operation
// of the interface against a plain Go model of what it should answer.
package logstoretest

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// NewEngine returns an empty engine for one test, and closes it when the test ends.
// Run calls it again when a test needs a second engine.
type NewEngine func(t *testing.T) logstore.Engine

// Run runs the suite.
func Run(t *testing.T, newEngine NewEngine) {
	tests := []struct {
		name string
		fn   func(*testing.T, NewEngine)
	}{
		{"Name", testName},
		{"AppendRoundTrip", testRoundTrip},
		{"AppendRejectsInvalidLines", testInvalid},
		{"AppendStoresEqualBatches", testEqualBatches},
		{"SearchFilters", testSearchFilters},
		{"RegexAndTextOnMultilineMessages", testMultiline},
		{"Anywhere", testAnywhere},
		{"SearchPaging", testSearchPaging},
		{"SearchDefaultLimit", testDefaultLimit},
		{"Tail", testTail},
		{"TailFilter", testTailFilter},
		{"Session", testSession},
		{"Facets", testFacets},
		{"BadFilters", testBadFilters},
		{"SearchDeadline", testSearchDeadline},
		{"SearchScanned", testScanned},
		{"Count", testCount},
		{"CountBy", testCountBy},
		{"TopBy", testTopBy},
		{"Days", testDays},
		{"DropDay", testDropDay},
		{"DeleteLines", testDeleteLines},
		{"Sizes", testSizes},
		{"DiskShrinksWhenDayDropped", testDisk},
		{"ExportImportDay", testExportImport},
		{"ImportDayIsAllOrNothing", testImportAtomic},
		{"ConcurrentUse", testConcurrent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.fn(t, newEngine) })
	}
}

var ctx = context.Background()

// base is noon on the fixture's last day.
var base = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func sev(s logstore.Severity) *logstore.Severity { return &s }

// fixture is a few days of lines from two hosts. Appended in this order, so index is
// arrival order. Lines 3 and 4 share a Time, and line 9 arrives late, with an old Time.
func fixture() []logstore.LogLine {
	at := func(d time.Duration) time.Time { return base.Add(d) }
	return []logstore.LogLine{
		{Time: at(-50 * time.Hour), Source: "ds-journal", Sender: "192.0.2.10", Host: "pod1", App: "systemd", Unit: "podman.service", Severity: logstore.Info, Message: "Started Podman API"},
		{Time: at(-49 * time.Hour), Source: "ds-journal", Sender: "192.0.2.10", Host: "pod1", App: "caddy", Container: "caddy", Unit: "caddy.service", Severity: logstore.Warning, Message: "TLS handshake Timeout from 198.51.100.7", Fields: map[string]string{"remote": "198.51.100.7"}},
		{Time: at(-26 * time.Hour), Source: "ds-otlp", Sender: "192.0.2.20", Host: "mail", App: "stalwart", Severity: logstore.Info, Message: "smtp session start", Fields: map[string]string{"remoteIp": "198.51.100.7", "listener": "smtp"}, TraceID: "t1", SpanID: "s1"},
		{Time: at(-2 * time.Hour), Source: "ds-otlp", Sender: "192.0.2.20", Host: "mail", App: "stalwart", Severity: logstore.Notice, Message: "smtp 100% done_ok", Fields: map[string]string{"remoteIp": "198.51.100.7", "listener": "smtp"}, TraceID: "t1", SpanID: "s1"},
		{Time: at(-2 * time.Hour), Source: "ds-otlp", Sender: "192.0.2.20", Host: "mail", App: "stalwart", Severity: logstore.Error, Message: "smtp session failed", Fields: map[string]string{"remoteIp": "198.51.100.8"}, TraceID: "t2", SpanID: "s2"},
		{Time: at(-time.Hour), Source: "ds-journal", Sender: "192.0.2.10", Host: "pod1", App: "caddy", Container: "caddy", Unit: "caddy.service", Severity: logstore.Critical, Message: "upstream down"},
		{Time: at(-30 * time.Minute), Source: "ds-journal", Sender: "192.0.2.10", Host: "pod1", App: "systemd", Unit: "podman.service", Severity: logstore.Debug, Message: "cgroup cleanup"},
		{Time: at(0), Source: "ds-otlp", Sender: "192.0.2.20", Host: "mail", App: "stalwart", Severity: logstore.Info, Message: "smtp session end", Fields: map[string]string{"remoteIp": "198.51.100.7"}, TraceID: "t1", SpanID: "s1"},
		{Time: at(time.Minute + 123456*time.Nanosecond), Source: "ds-journal", Sender: "192.0.2.10", Host: "pod1", App: "sshd", Unit: "sshd.service", Severity: logstore.Alert, Message: "naïve 日本語 message", Fields: map[string]string{"": "empty key", "k'q\"": "v\n"}},
		{Time: at(-3 * time.Hour), Source: "ds-otlp", Sender: "192.0.2.20", Host: "mail", App: "stalwart", Severity: logstore.Info, Message: "late line", TraceID: "t1", SpanID: "s1"},
	}
}

// stamp gives every line the Received time the engine must hand back.
func stamp(ls []logstore.LogLine) []logstore.LogLine {
	out := slices.Clone(ls)
	for i := range out {
		out[i].Received = out[i].Time.Add(time.Second)
	}
	return out
}

func micro(l logstore.LogLine) logstore.LogLine {
	l.Time, l.Received = l.Time.UTC().Truncate(time.Microsecond), l.Received.UTC().Truncate(time.Microsecond)
	if len(l.Fields) == 0 {
		l.Fields = nil
	}
	return l
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, newEngine NewEngine, ls []logstore.LogLine) logstore.Engine {
	t.Helper()
	e := newEngine(t)
	must(t, e.Append(ctx, ls))
	return e
}

// same compares lines as the contract promises: microsecond times in UTC, and no
// difference between a nil and an empty Fields.
func same(t *testing.T, what string, got, want []logstore.LogLine) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: %d lines, want %d\n got: %s\nwant: %s", what, len(got), len(want), msgs(got), msgs(want))
		return
	}
	for i := range got {
		if g, w := micro(got[i]), micro(want[i]); !reflect.DeepEqual(g, w) {
			t.Errorf("%s: line %d\n got: %+v\nwant: %+v", what, i, g, w)
			return
		}
	}
}

func msgs(ls []logstore.LogLine) string {
	var m []string
	for _, l := range ls {
		m = append(m, fmt.Sprintf("%q", l.Message))
	}
	return strings.Join(m, ", ")
}

// match is the model of a Filter.
func match(f logstore.Filter, l logstore.LogLine) bool {
	in := func(vals []string, v string) bool { return len(vals) == 0 || slices.Contains(vals, v) }
	l = micro(l)
	if (!f.From.IsZero() && l.Time.Before(f.From)) || (!f.To.IsZero() && !l.Time.Before(f.To)) {
		return false
	}
	if !in(f.Sources, l.Source) || !in(f.Hosts, l.Host) || !in(f.Apps, l.App) || !in(f.Units, l.Unit) || !in(f.Containers, l.Container) {
		return false
	}
	if slices.Contains(f.ExcludeSources, l.Source) {
		return false
	}
	if f.AtLeast != nil && l.Severity > *f.AtLeast {
		return false
	}
	if f.AtMost != nil && l.Severity < *f.AtMost {
		return false
	}
	if f.Regex != "" && !regexp.MustCompile(f.Regex).MatchString(l.Message) {
		return false
	}
	if f.Text != "" && !strings.Contains(strings.ToLower(l.Message), strings.ToLower(f.Text)) {
		return false
	}
	if f.Anywhere != "" && !anywhere(strings.ToLower(f.Anywhere), l) {
		return false
	}
	for k, v := range f.Fields {
		if got, ok := l.Fields[k]; !ok || got != v {
			return false
		}
	}
	if o := f.Origin; !o.IsZero() {
		byHost := slices.ContainsFunc(o.Hosts, func(h string) bool { return strings.EqualFold(h, l.Host) }) && !slices.Contains(o.HostsExceptSenders, l.Sender)
		if o.None || (!slices.Contains(o.Senders, l.Sender) && !byHost) {
			return false
		}
	}
	if f.Mention != "" && !mentions(f.Mention, l) {
		return false
	}
	return (f.TraceID == "" || l.TraceID == f.TraceID) && (f.SpanID == "" || l.SpanID == f.SpanID)
}

// anywhere is the model of Filter.Anywhere, for text in lower case.
func anywhere(text string, l logstore.LogLine) bool {
	in := []string{l.Message, l.Host, l.App, l.Unit, l.Container, l.Sender}
	for name, v := range l.Fields {
		if name != "__CURSOR" {
			in = append(in, v)
		}
	}
	return l.TraceID == text || l.SpanID == text ||
		slices.ContainsFunc(in, func(v string) bool { return strings.Contains(strings.ToLower(v), text) })
}

// mentions is the model of Filter.Mention: the address is the sender, a known field's
// value, or a whole word of the message (an IPv4 word may carry a port or a label).
func mentions(ip string, l logstore.LogLine) bool {
	if l.Sender == ip {
		return true
	}
	for _, name := range logstore.IPFields {
		if l.Fields[name] == ip {
			return true
		}
	}
	v4 := !strings.Contains(ip, ":")
	allDigits := func(s string) bool {
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(l.Message), func(r rune) bool { return !(r == '.' || r == ':' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z') }) {
		w = strings.TrimRight(w, ".")
		switch {
		case w == ip:
			return true
		case v4 && strings.HasPrefix(w, ip+":") && allDigits(strings.TrimPrefix(w, ip+":")):
			return true
		case v4 && strings.HasSuffix(w, ":"+ip):
			return true
		}
	}
	return false
}

// newestFirst is what Search must return: by Time, newest first, equal Times with the
// later arrival first. arrival is the index in the slice.
func newestFirst(f logstore.Filter, ls []logstore.LogLine) []logstore.LogLine {
	type item struct {
		l logstore.LogLine
		i int
	}
	var items []item
	for i, l := range ls {
		if match(f, l) {
			items = append(items, item{l, i})
		}
	}
	slices.SortStableFunc(items, func(a, b item) int {
		if c := b.l.Time.Truncate(time.Microsecond).Compare(a.l.Time.Truncate(time.Microsecond)); c != 0 {
			return c
		}
		return b.i - a.i
	})
	out := make([]logstore.LogLine, len(items))
	for i, it := range items {
		out[i] = it.l
	}
	return out
}

func testName(t *testing.T, newEngine NewEngine) {
	if newEngine(t).Name() == "" {
		t.Error("an engine has a name")
	}
}

func testRoundTrip(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	p, err := e.Search(ctx, logstore.Filter{Limit: logstore.MaxLimit}, "")
	must(t, err)
	same(t, "Search", p.Lines, newestFirst(logstore.Filter{}, ls))
	if p.Next != "" {
		t.Errorf("Next = %q on the last page", p.Next)
	}
}

func testInvalid(t *testing.T, newEngine NewEngine) {
	e := newEngine(t)
	good := logstore.LogLine{Time: base, Message: "ok"}
	for name, bad := range map[string]logstore.LogLine{
		"no time":          {Message: "no time"},
		"severity too big": {Time: base, Severity: 8, Message: "bad severity"},
	} {
		if err := e.Append(ctx, []logstore.LogLine{good, bad}); !errors.Is(err, logstore.ErrInvalidLine) {
			t.Errorf("%s: err = %v, want ErrInvalidLine", name, err)
		}
	}
	days, err := e.Days(ctx)
	must(t, err)
	if len(days) != 0 {
		t.Errorf("a refused batch stored %d days", len(days))
	}
	must(t, e.Append(ctx, nil))
}

// Two batches with the same lines are two batches: a sender may say the same thing twice.
func testEqualBatches(t *testing.T, newEngine NewEngine) {
	e := newEngine(t)
	ls := []logstore.LogLine{{Time: base, Message: "same"}, {Time: base.Add(-24 * time.Hour), Message: "same"}}
	must(t, e.Append(ctx, ls))
	must(t, e.Append(ctx, ls))
	must(t, e.Append(logstore.WithBatchID(ctx, "one"), ls))
	must(t, e.Append(logstore.WithBatchID(ctx, "two"), ls))
	for _, l := range ls {
		n, err := e.CountDay(ctx, l.Time)
		must(t, err)
		if n != 4 {
			t.Errorf("%s holds %d lines, want 4", logstore.Day(l.Time).Format("2006-01-02"), n)
		}
	}
}

// someFilters are Filters of every kind, for lines like the fixture's.
func someFilters() map[string]logstore.Filter {
	return map[string]logstore.Filter{
		"none":                     {},
		"source":                   {Sources: []string{"ds-otlp"}},
		"two sources":              {Sources: []string{"ds-otlp", "ds-journal"}},
		"unknown source":           {Sources: []string{"nope"}},
		"host":                     {Hosts: []string{"mail"}},
		"app":                      {Apps: []string{"caddy", "sshd"}},
		"unit":                     {Units: []string{"podman.service"}},
		"container":                {Containers: []string{"caddy"}},
		"severity warning":         {AtLeast: sev(logstore.Warning)},
		"severity emerg":           {AtLeast: sev(logstore.Emergency)},
		"severity debug":           {AtLeast: sev(logstore.Debug)},
		"severity info":            {AtLeast: sev(logstore.Info)},
		"at most warning":          {AtMost: sev(logstore.Warning)},
		"one severity":             {AtLeast: sev(logstore.Info), AtMost: sev(logstore.Info)},
		"text":                     {Text: "timeout"},
		"text mixed case":          {Text: "SMTP SESSION"},
		"text percent":             {Text: "100%"},
		"text underscore":          {Text: "done_ok"},
		"text unicode":             {Text: "日本語"},
		"text none":                {Text: "nothing like this"},
		"exclude source":           {ExcludeSources: []string{"ds-otlp"}},
		"exclude beats include":    {Sources: []string{"ds-otlp", "ds-journal"}, ExcludeSources: []string{"ds-otlp"}},
		"exclude everything":       {ExcludeSources: []string{"ds-otlp", "ds-journal"}},
		"regex":                    {Regex: `smtp (session|\d+%)`},
		"regex is case sensitive":  {Regex: `timeout`},
		"regex case insensitive":   {Regex: `(?i)timeout`},
		"regex anchored":           {Regex: `^smtp session (start|end)$`},
		"regex unicode":            {Regex: `na.ve 日本`},
		"regex none":               {Regex: `^zzz$`},
		"regex and text":           {Regex: `session`, Text: "FAILED"},
		"regex special in text":    {Text: "(", Regex: `.`},
		"anywhere, message":        {Anywhere: "SESSION"},
		"anywhere, field":          {Anywhere: "100.8"},
		"anywhere, message, field": {Anywhere: "198.51.100.7"},
		"anywhere, host":           {Anywhere: "Pod"},
		"anywhere, app":            {Anywhere: "sshd"},
		"anywhere, unit":           {Anywhere: "podman.serv"},
		"anywhere, sender":         {Anywhere: "192.0.2.2"},
		"anywhere, trace":          {Anywhere: "T1"},
		"anywhere, part of trace":  {Anywhere: "t"},
		"anywhere, percent":        {Anywhere: "%"},
		"anywhere, underscore":     {Anywhere: "_"},
		"anywhere, odd field":      {Anywhere: "V\n"},
		"anywhere, unicode":        {Anywhere: "日本語"},
		"anywhere, a field's name": {Anywhere: "listener"},
		"anywhere, not Sources":    {Anywhere: "ds-otlp"},
		"anywhere, none":           {Anywhere: "nothing like this"},
		"anywhere and field":       {Anywhere: "smtp", Fields: map[string]string{"remoteIp": "198.51.100.8"}},
		"field":                    {Fields: map[string]string{"remoteIp": "198.51.100.7"}},
		"two fields":               {Fields: map[string]string{"remoteIp": "198.51.100.7", "listener": "smtp"}},
		"missing field":            {Fields: map[string]string{"nope": "x"}},
		"odd field":                {Fields: map[string]string{"k'q\"": "v\n"}},
		"origin sender":            {Origin: logstore.Origin{Senders: []string{"192.0.2.10"}}},
		"origin host any case":     {Origin: logstore.Origin{Hosts: []string{"MAIL"}}},
		"origin sender or host":    {Origin: logstore.Origin{Senders: []string{"192.0.2.10"}, Hosts: []string{"mail"}}},
		"origin none match":        {Origin: logstore.Origin{Senders: []string{"192.0.2.99"}}},
		"origin none":              {Origin: logstore.Origin{None: true}},
		"origin host except":       {Origin: logstore.Origin{Hosts: []string{"mail"}, HostsExceptSenders: []string{"192.0.2.20"}}},
		"origin host except other": {Origin: logstore.Origin{Hosts: []string{"mail"}, HostsExceptSenders: []string{"192.0.2.10"}}},
		"mention in message":       {Mention: "198.51.100.7"},
		"mention in field":         {Mention: "198.51.100.8"},
		"mention a prefix":         {Mention: "198.51.100.70"},
		"mention the sender":       {Mention: "192.0.2.20"},
		"mention and host":         {Mention: "198.51.100.7", Hosts: []string{"mail"}},
		"trace":                    {TraceID: "t1"},
		"span":                     {SpanID: "s2"},
		"from":                     {From: base.Add(-2 * time.Hour)},
		"to":                       {To: base.Add(-2 * time.Hour)},
		"from is inclusive":        {From: base, To: base.Add(time.Hour)},
		"to is exclusive":          {From: base.Add(-2 * time.Hour), To: base},
		"empty range":              {From: base, To: base},
		"across midnight":          {From: base.Add(-13 * time.Hour), To: base.Add(-11 * time.Hour)},
		"combined":                 {Hosts: []string{"mail"}, AtLeast: sev(logstore.Notice), Fields: map[string]string{"listener": "smtp"}, From: base.Add(-30 * time.Hour)},
	}
}

func testSearchFilters(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	filters := someFilters()
	for name, f := range filters {
		f.Limit = logstore.MaxLimit
		p, err := e.Search(ctx, f, "")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		same(t, name, p.Lines, newestFirst(f, ls))
	}
	// The model is not trivially empty or full for the cases above.
	if n := len(newestFirst(filters["severity warning"], ls)); n == 0 || n == len(ls) {
		t.Fatalf("fixture can't tell severity filters apart: %d of %d", n, len(ls))
	}
}

// Anywhere finds the value of any field but the journal's cursor, and an ID only whole.
func testAnywhere(t *testing.T, newEngine NewEngine) {
	ls := stamp([]logstore.LogLine{
		{Time: base, Message: "Authentication successful", Fields: map[string]string{"accountName": "Åsa", "localPort": "993"}},
		{Time: base.Add(time.Second), Message: "cursor", Fields: map[string]string{"__CURSOR": "s=99344ab;i=1"}},
		{Time: base.Add(2 * time.Second), Message: "id", TraceID: "993f00", SpanID: "ab993"},
		{Time: base.Add(3 * time.Second), Message: "no fields"},
	})
	e := load(t, newEngine, ls)
	for text, want := range map[string][]logstore.LogLine{
		"993": {ls[0]}, "åSA": {ls[0]}, "authentication": {ls[0]}, "993F00": {ls[2]}, "ab993": {ls[2]},
		"accountname": nil, "44ab": nil, "successful\n993": nil,
	} {
		p, err := e.Search(ctx, logstore.Filter{Anywhere: text}, "")
		must(t, err)
		same(t, fmt.Sprintf("anywhere %q", text), p.Lines, want)
	}
}

// A message of several lines: . doesn't match the newline and ^ and $ mean the whole
// message, unless the pattern says (?s) or (?m), as in Go's regexp.
func testMultiline(t *testing.T, newEngine NewEngine) {
	ls := stamp([]logstore.LogLine{
		{Time: base, Message: "first\nsecond"},
		{Time: base.Add(time.Second), Message: "first second"},
		{Time: base.Add(2 * time.Second), Message: "line one\r\nline two\n"},
	})
	e := load(t, newEngine, ls)
	for _, f := range []logstore.Filter{
		{Regex: `first.second`}, {Regex: `(?s)first.second`}, {Regex: `^second`}, {Regex: `(?m)^second`},
		{Regex: `first$`}, {Regex: `(?m)first$`}, {Regex: `two$`}, {Regex: `(?m)one.$`}, {Regex: `one\s+line`},
		{Text: "first\nsec"}, {Text: "FIRST\nSECOND"},
	} {
		f.Limit = logstore.MaxLimit
		p, err := e.Search(ctx, f, "")
		must(t, err)
		same(t, fmt.Sprintf("regex %q text %q", f.Regex, f.Text), p.Lines, newestFirst(f, ls))
		bs, err := e.Count(ctx, f, 0)
		must(t, err)
		if want := int64(len(newestFirst(f, ls))); bs[0].Count != want {
			t.Errorf("Count regex %q text %q: %d, want %d", f.Regex, f.Text, bs[0].Count, want)
		}
	}
}

func testSearchPaging(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	for _, f := range []logstore.Filter{{}, {Hosts: []string{"mail"}}, {AtLeast: sev(logstore.Info)}} {
		want := newestFirst(f, ls)
		for _, size := range []int{1, 2, 3, len(want), len(want) + 1} {
			f := f
			f.Limit = size
			var got []logstore.LogLine
			var cur logstore.Cursor
			for pages := 0; ; pages++ {
				if pages > len(want)+2 {
					t.Fatalf("size %d: paging does not end", size)
				}
				p, err := e.Search(ctx, f, cur)
				must(t, err)
				if len(p.Lines) > size {
					t.Fatalf("size %d: page of %d lines", size, len(p.Lines))
				}
				got = append(got, p.Lines...)
				if cur = p.Next; cur == "" {
					break
				}
				if len(p.Lines) == 0 {
					t.Fatalf("size %d: empty page with a Next", size)
				}
			}
			same(t, fmt.Sprintf("size %d, all pages", size), got, want)
		}
	}
	// A page that ends exactly at the last line has no Next.
	p, err := e.Search(ctx, logstore.Filter{Limit: len(ls)}, "")
	must(t, err)
	if p.Next != "" || len(p.Lines) != len(ls) {
		t.Errorf("full page: %d lines, Next %q", len(p.Lines), p.Next)
	}
	if _, err := e.Search(ctx, logstore.Filter{}, "not a cursor"); !errors.Is(err, logstore.ErrBadCursor) {
		t.Errorf("bad cursor: %v", err)
	}
}

func testDefaultLimit(t *testing.T, newEngine NewEngine) {
	e := newEngine(t)
	var ls []logstore.LogLine
	for i := range logstore.DefaultLimit + 20 {
		ls = append(ls, logstore.LogLine{Time: base.Add(time.Duration(i) * time.Second), Message: fmt.Sprint(i)})
	}
	must(t, e.Append(ctx, ls))
	p, err := e.Search(ctx, logstore.Filter{}, "")
	must(t, err)
	if len(p.Lines) != logstore.DefaultLimit || p.Next == "" {
		t.Errorf("default page: %d lines, Next %q", len(p.Lines), p.Next)
	}
	p, err = e.Search(ctx, logstore.Filter{Limit: 5}, "")
	must(t, err)
	if len(p.Lines) != 5 || p.Lines[0].Message != fmt.Sprint(logstore.DefaultLimit+19) {
		t.Errorf("limit 5: %s", msgs(p.Lines))
	}
}

func testTail(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := newEngine(t)
	// Nothing yet: a cursor to follow from, and no lines.
	tp, err := e.Tail(ctx, logstore.Filter{}, "")
	must(t, err)
	if len(tp.Lines) != 0 || tp.Next == "" {
		t.Fatalf("empty store: %d lines, Next %q", len(tp.Lines), tp.Next)
	}
	cur := tp.Next
	must(t, e.Append(ctx, ls[:6]))
	tp, err = e.Tail(ctx, logstore.Filter{}, cur)
	must(t, err)
	same(t, "first lines", tp.Lines, ls[:6])
	cur = tp.Next
	tp, err = e.Tail(ctx, logstore.Filter{}, cur)
	must(t, err)
	if len(tp.Lines) != 0 || tp.Next == "" {
		t.Errorf("nothing new: %d lines, Next %q", len(tp.Lines), tp.Next)
	}
	cur = tp.Next
	// More lines, the last one late with an old Time: it is still seen.
	must(t, e.Append(ctx, ls[6:9]))
	must(t, e.Append(ctx, ls[9:]))
	tp, err = e.Tail(ctx, logstore.Filter{}, cur)
	must(t, err)
	same(t, "new lines in arrival order", tp.Lines, ls[6:])
	// Starting without a cursor shows the newest lines, oldest first.
	tp, err = e.Tail(ctx, logstore.Filter{Limit: 4}, "")
	must(t, err)
	same(t, "newest four", tp.Lines, ls[6:])
	// Small pages walk the whole log once.
	var got []logstore.LogLine
	cur = "0"
	for range len(ls) + 2 {
		tp, err = e.Tail(ctx, logstore.Filter{Limit: 3}, cur)
		must(t, err)
		got = append(got, tp.Lines...)
		if len(tp.Lines) < 3 {
			break
		}
		cur = tp.Next
	}
	same(t, "walk in pages of 3", got, ls)
	if _, err := e.Tail(ctx, logstore.Filter{}, "x"); !errors.Is(err, logstore.ErrBadCursor) {
		t.Errorf("bad cursor: %v", err)
	}
}

func testTailFilter(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := newEngine(t)
	f := logstore.Filter{Hosts: []string{"mail"}, AtLeast: sev(logstore.Info)}
	tp, err := e.Tail(ctx, f, "")
	must(t, err)
	cur := tp.Next
	must(t, e.Append(ctx, ls))
	tp, err = e.Tail(ctx, f, cur)
	must(t, err)
	var want []logstore.LogLine
	for _, l := range ls {
		if match(f, l) {
			want = append(want, l)
		}
	}
	same(t, "filtered", tp.Lines, want)
	// Lines that don't match still move the cursor on.
	again, err := e.Tail(ctx, f, tp.Next)
	must(t, err)
	if len(again.Lines) != 0 {
		t.Errorf("repeat returned %d lines", len(again.Lines))
	}
	// Without a cursor, Next is after the newest line of all, also when none matches: a
	// stream that starts there gets only what arrives later.
	none := f
	none.From = ls[0].Time.Add(1000 * 24 * time.Hour)
	tp, err = e.Tail(ctx, none, "")
	must(t, err)
	if len(tp.Lines) != 0 {
		t.Errorf("a filter that matches nothing returned %d lines", len(tp.Lines))
	}
	late := stamp(fixture())[:1]
	must(t, e.Append(ctx, late))
	tp, err = e.Tail(ctx, logstore.Filter{}, tp.Next)
	must(t, err)
	same(t, "after the newest line", tp.Lines, late)
}

func testSession(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	got, err := e.Session(ctx, "s1")
	must(t, err)
	var want []logstore.LogLine
	for _, l := range newestFirst(logstore.Filter{SpanID: "s1"}, ls) {
		want = append([]logstore.LogLine{l}, want...)
	}
	if len(want) != 4 {
		t.Fatalf("fixture has %d lines in span s1", len(want))
	}
	same(t, "span s1, oldest first", got, want)
	for _, id := range []string{"", "nope"} {
		got, err = e.Session(ctx, id)
		must(t, err)
		if len(got) != 0 {
			t.Errorf("span %q: %d lines", id, len(got))
		}
	}
}

func testCount(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	total := func(f logstore.Filter) int64 {
		bs, err := e.Count(ctx, f, 0)
		must(t, err)
		if len(bs) != 1 {
			t.Fatalf("bucket 0 returned %d buckets", len(bs))
		}
		return bs[0].Count
	}
	for name, f := range map[string]logstore.Filter{
		"all":              {},
		"host":             {Hosts: []string{"mail"}},
		"severity":         {AtLeast: sev(logstore.Error)},
		"range":            {From: base.Add(-3 * time.Hour), To: base},
		"limit is ignored": {Limit: 1},
		"nothing":          {Text: "nothing like this"},
	} {
		if got, want := total(f), int64(len(newestFirst(f, ls))); got != want {
			t.Errorf("%s: total %d, want %d", name, got, want)
		}
	}
	for _, width := range []time.Duration{time.Hour, 24 * time.Hour, time.Minute} {
		f := logstore.Filter{AtLeast: sev(logstore.Info)}
		want := map[time.Time]int64{}
		for _, l := range ls {
			if match(f, l) {
				want[l.Time.UTC().Truncate(width)]++
			}
		}
		got, err := e.Count(ctx, f, width)
		must(t, err)
		if len(got) != len(want) {
			t.Errorf("width %s: %d buckets, want %d: %v", width, len(got), len(want), got)
		}
		for i, b := range got {
			if want[b.Start] != b.Count || b.Count == 0 {
				t.Errorf("width %s: bucket %s has %d, want %d", width, b.Start, b.Count, want[b.Start])
			}
			if i > 0 && !got[i-1].Start.Before(b.Start) {
				t.Errorf("width %s: buckets are not oldest first", width)
			}
		}
	}
}

func testCountBy(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	// valueOf is what the line has in the group, "" for none.
	valueOf := func(by logstore.Group, l logstore.LogLine) string {
		switch by.Column {
		case "source":
			return l.Source
		case "host":
			return l.Host
		case "app":
			return l.App
		case "unit":
			return l.Unit
		case "container":
			return l.Container
		case "severity":
			return l.Severity.String()
		}
		return l.Fields[by.Field]
	}
	for name, tc := range map[string]struct {
		f      logstore.Filter
		by     logstore.Group
		bucket time.Duration
	}{
		"host":              {logstore.Filter{}, logstore.Group{Column: "host"}, 0},
		"unit skips none":   {logstore.Filter{}, logstore.Group{Column: "unit"}, 0},
		"source filtered":   {logstore.Filter{AtLeast: sev(logstore.Notice)}, logstore.Group{Column: "source"}, 0},
		"field":             {logstore.Filter{}, logstore.Group{Field: "remoteIp"}, 0},
		"field with filter": {logstore.Filter{Fields: map[string]string{"listener": "smtp"}}, logstore.Group{Field: "remoteIp"}, 0},
		"field in buckets":  {logstore.Filter{}, logstore.Group{Field: "remoteIp"}, time.Hour},
		"host in minutes":   {logstore.Filter{From: base.Add(-3 * time.Hour), To: base.Add(time.Hour)}, logstore.Group{Column: "host"}, time.Minute},
		"no field":          {logstore.Filter{}, logstore.Group{Field: "nothing"}, 0},
		"only some hosts":   {logstore.Filter{}, logstore.Group{Column: "host", Only: []string{"mail"}}, time.Hour},
		"only some ips":     {logstore.Filter{}, logstore.Group{Field: "remoteIp", Only: []string{"198.51.100.7", "x"}}, 0},
		"origin":            {logstore.Filter{Origin: logstore.Origin{Senders: []string{"192.0.2.10"}}}, logstore.Group{Column: "host"}, 0},
		"origin by host":    {logstore.Filter{Origin: logstore.Origin{Hosts: []string{"MAIL"}, HostsExceptSenders: []string{"192.0.2.10"}}}, logstore.Group{Column: "app"}, time.Hour},
		"mention":           {logstore.Filter{Mention: "198.51.100.7"}, logstore.Group{Column: "host"}, 0},
		"mention in hours":  {logstore.Filter{Mention: "198.51.100.7"}, logstore.Group{Field: "remoteIp"}, time.Hour},
		"severity":          {logstore.Filter{}, logstore.Group{Column: "severity"}, 0},
		"severity filtered": {logstore.Filter{Hosts: []string{"mail"}, From: base.Add(-3 * time.Hour), To: base}, logstore.Group{Column: "severity"}, 30 * time.Minute},
		"severity at least": {logstore.Filter{AtLeast: sev(logstore.Warning)}, logstore.Group{Column: "severity"}, time.Hour},
		// From is in and To is out: the two lines at -2h count, the one at -1h doesn't.
		"severity at edges":    {logstore.Filter{From: base.Add(-2 * time.Hour), To: base.Add(-time.Hour)}, logstore.Group{Column: "severity"}, 15 * time.Minute},
		"only some severities": {logstore.Filter{}, logstore.Group{Column: "severity", Only: []string{"error", "critical"}}, time.Hour},
	} {
		want := map[string]int64{}
		for _, l := range ls {
			v := valueOf(tc.by, l)
			if !match(tc.f, l) || (!tc.by.IsZero() && v == "") || (len(tc.by.Only) > 0 && !slices.Contains(tc.by.Only, v)) {
				continue
			}
			start := time.Time{}
			if tc.bucket > 0 {
				start = l.Time.UTC().Truncate(tc.bucket)
			}
			want[v+"|"+start.Format(time.RFC3339Nano)]++
		}
		got, err := e.CountBy(ctx, tc.f, tc.by, tc.bucket)
		must(t, err)
		if len(got) != len(want) {
			t.Errorf("%s: %d counts, want %d: %v", name, len(got), len(want), got)
		}
		for i, g := range got {
			if k := g.Value + "|" + g.Start.Format(time.RFC3339Nano); want[k] != g.Count || g.Count == 0 {
				t.Errorf("%s: %q has %d, want %d", name, k, g.Count, want[k])
			}
			if i > 0 && (got[i-1].Value > g.Value || (got[i-1].Value == g.Value && !got[i-1].Start.Before(g.Start))) {
				t.Errorf("%s: counts are not sorted by value, then start", name)
			}
		}
	}
	// The zero Group counts everything together, as Count does.
	all, err := e.CountBy(ctx, logstore.Filter{}, logstore.Group{}, 0)
	must(t, err)
	if len(all) != 1 || all[0].Value != "" || all[0].Count != int64(len(ls)) {
		t.Errorf("zero group: %v", all)
	}
	for name, by := range map[string]logstore.Group{
		"both":           {Column: "host", Field: "x"},
		"unknown column": {Column: "message"},
	} {
		if _, err := e.CountBy(ctx, logstore.Filter{}, by, 0); !errors.Is(err, logstore.ErrBadFilter) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.CountBy(ctx, logstore.Filter{Regex: "("}, logstore.Group{}, 0); !errors.Is(err, logstore.ErrBadFilter) {
		t.Errorf("bad filter: %v", err)
	}
}

// valueOf is what a line has in the group, "" for none.
func testValue(by logstore.Group, l logstore.LogLine) string {
	if by.IsZero() {
		return ""
	}
	switch by.Column {
	case "host":
		return l.Host
	case "unit":
		return l.Unit
	}
	return l.Fields[by.Field]
}

func testTopBy(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	// Lines of one more day, so a value's lines are in several day tables; and many values
	// with one line each.
	for i := range 40 {
		ls = append(ls, logstore.LogLine{Time: base.Add(-time.Duration(i) * 30 * time.Hour), Received: base, Source: "ds-otlp", Host: "mail",
			Message: "x", Fields: map[string]string{"remoteIp": fmt.Sprintf("192.0.2.%d", i), "listener": "smtp"}})
	}
	e := load(t, newEngine, ls)
	for name, tc := range map[string]struct {
		f        logstore.Filter
		by       logstore.Group
		moreThan int64
		limit    int
	}{
		"hosts":            {logstore.Filter{}, logstore.Group{Column: "host"}, 0, 0},
		"more than one":    {logstore.Filter{}, logstore.Group{Column: "host"}, 20, 0},
		"limited":          {logstore.Filter{}, logstore.Group{Field: "remoteIp"}, 0, 5},
		"over the days":    {logstore.Filter{}, logstore.Group{Field: "remoteIp"}, 1, 3},
		"filtered":         {logstore.Filter{Hosts: []string{"mail"}}, logstore.Group{Field: "listener"}, 2, 0},
		"all together":     {logstore.Filter{}, logstore.Group{}, 10, 0},
		"nothing over":     {logstore.Filter{}, logstore.Group{Column: "host"}, 1000, 0},
		"range off table":  {logstore.Filter{From: base.Add(1000 * time.Hour)}, logstore.Group{Column: "host"}, 0, 0},
		"only some values": {logstore.Filter{}, logstore.Group{Column: "host", Only: []string{"pod1"}}, 0, 0},
		"origin":           {logstore.Filter{Origin: logstore.Origin{Senders: []string{"192.0.2.20"}}}, logstore.Group{Field: "remoteIp"}, 0, 0},
		"mention":          {logstore.Filter{Mention: "198.51.100.7"}, logstore.Group{Column: "host"}, 0, 0},
	} {
		counts := map[string]int64{}
		for _, l := range ls {
			v := testValue(tc.by, l)
			if !match(tc.f, l) || (!tc.by.IsZero() && v == "") || (len(tc.by.Only) > 0 && !slices.Contains(tc.by.Only, v)) {
				continue
			}
			counts[v]++
		}
		var want []logstore.Facet
		for v, n := range counts {
			if n > tc.moreThan {
				want = append(want, logstore.Facet{Value: v, Count: n})
			}
		}
		slices.SortFunc(want, func(a, b logstore.Facet) int {
			if a.Count != b.Count {
				return int(b.Count - a.Count)
			}
			return strings.Compare(a.Value, b.Value)
		})
		total := len(want)
		if tc.limit > 0 && len(want) > tc.limit {
			want = want[:tc.limit]
		}
		got, err := e.TopBy(ctx, tc.f, tc.by, tc.moreThan, tc.limit)
		must(t, err)
		if got.Total != total || !slices.Equal(got.Values, want) && !(len(got.Values) == 0 && len(want) == 0) {
			t.Errorf("%s: got %+v, want %+v of %d", name, got, want, total)
		}
	}
	if _, err := e.TopBy(ctx, logstore.Filter{Regex: "("}, logstore.Group{}, 0, 1); !errors.Is(err, logstore.ErrBadFilter) {
		t.Errorf("bad filter: %v", err)
	}
}

func testDays(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := newEngine(t)
	if d, err := e.Days(ctx); err != nil || len(d) != 0 {
		t.Fatalf("empty store: %v, %v", d, err)
	}
	// Arrival order mixes days.
	must(t, e.Append(ctx, ls))
	want := map[time.Time]int64{}
	for _, l := range ls {
		want[logstore.Day(l.Time)]++
	}
	days, err := e.Days(ctx)
	must(t, err)
	if !slices.IsSortedFunc(days, func(a, b time.Time) int { return a.Compare(b) }) || len(days) != len(want) {
		t.Fatalf("days = %v, want %d, oldest first", days, len(want))
	}
	for _, d := range days {
		if !d.Equal(logstore.Day(d)) {
			t.Errorf("day %s is not a UTC midnight", d)
		}
		n, err := e.CountDay(ctx, d)
		must(t, err)
		if n != want[d] {
			t.Errorf("CountDay(%s) = %d, want %d", d.Format("2006-01-02"), n, want[d])
		}
		// Any moment of the day names it.
		if n2, _ := e.CountDay(ctx, d.Add(13*time.Hour)); n2 != n {
			t.Errorf("CountDay at 13:00 = %d, want %d", n2, n)
		}
	}
	if n, err := e.CountDay(ctx, base.AddDate(0, 0, 30)); err != nil || n != 0 {
		t.Errorf("CountDay of an empty day = %d, %v", n, err)
	}
	// More lines for an existing day don't add a day.
	must(t, e.Append(ctx, []logstore.LogLine{{Time: base, Message: "more"}}))
	if d2, _ := e.Days(ctx); len(d2) != len(days) {
		t.Errorf("a line for an existing day added a day: %v", d2)
	}
}

func testDropDay(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	gone := logstore.Day(base.Add(-2 * time.Hour))
	must(t, e.DropDay(ctx, gone.Add(5*time.Hour)))
	must(t, e.DropDay(ctx, gone))
	must(t, e.DropDay(ctx, base.AddDate(1, 0, 0)))
	var rest []logstore.LogLine
	for _, l := range ls {
		if !logstore.Day(l.Time).Equal(gone) {
			rest = append(rest, l)
		}
	}
	p, err := e.Search(ctx, logstore.Filter{Limit: logstore.MaxLimit}, "")
	must(t, err)
	same(t, "after DropDay", p.Lines, newestFirst(logstore.Filter{}, rest))
	if n, _ := e.CountDay(ctx, gone); n != 0 {
		t.Errorf("CountDay of the dropped day = %d", n)
	}
	days, _ := e.Days(ctx)
	if slices.ContainsFunc(days, gone.Equal) {
		t.Error("the dropped day is still listed")
	}
	if got, _ := e.Session(ctx, "s1"); len(got) != 1 {
		t.Errorf("Session after drop: %d lines, want the one from another day", len(got))
	}
	// The day can be written again.
	must(t, e.Append(ctx, []logstore.LogLine{{Time: gone.Add(time.Hour), Message: "again"}}))
	if n, _ := e.CountDay(ctx, gone); n != 1 {
		t.Errorf("CountDay after writing again = %d", n)
	}
}

// A delete takes the lines a search with the same Filter finds, and no others.
// Each Data Source's share of the store follows its lines, also after a delete.
func testSizes(t *testing.T, newEngine NewEngine) {
	line := func(source string, day, length int) logstore.LogLine {
		return logstore.LogLine{Time: base.AddDate(0, 0, day), Source: source, Message: strings.Repeat("m", length/2),
			Fields: map[string]string{"key": strings.Repeat("v", length-length/2-3)}}
	}
	e := load(t, newEngine, stamp([]logstore.LogLine{line("a", 0, 1000), line("a", 1, 500), line("b", 1, 1500), {Time: base, Source: "c"}}))
	day, err := e.DaySources(ctx, base.AddDate(0, 0, 1).Add(5*time.Hour))
	if want := (map[string]logstore.SourceUse{"a": {Lines: 1, Bytes: 500}, "b": {Lines: 1, Bytes: 1500}}); err != nil || !maps.Equal(day, want) {
		t.Errorf("DaySources = %v (%v), want %v", day, err, want)
	}
	if none, err := e.DaySources(ctx, base.AddDate(0, 0, 30)); err != nil || len(none) != 0 {
		t.Errorf("DaySources of an empty day = %v (%v)", none, err)
	}
	sizes := logstore.NewSizes(e)
	all, err := sizes.BySource(ctx)
	must(t, err)
	disk, err := e.Disk(ctx)
	must(t, err)
	if sum := all["a"].Bytes + all["b"].Bytes + all["c"].Bytes; len(all) != 3 || sum < disk.Used-3 || sum > disk.Used+3 {
		t.Errorf("%v don't add up to the %d bytes used", all, disk.Used)
	}
	if a, b := all["a"], all["b"]; a.Lines != 2 || b.Lines != 1 || a.Bytes < b.Bytes || a.Bytes > b.Bytes*11/10 {
		t.Errorf("a has %+v and b %+v, want about the same bytes in 2 lines and 1", a, b)
	}
	d, ok := e.(logstore.LineDeleter)
	if !ok {
		return
	}
	_, err = d.DeleteLines(ctx, logstore.Filter{Sources: []string{"b"}})
	must(t, err)
	left, err := sizes.BySource(ctx)
	must(t, err)
	if _, ok := left["b"]; ok || left["a"].Lines != 2 {
		t.Errorf("after deleting b's lines: %v", left)
	}
}

func testDeleteLines(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	d, ok := e.(logstore.LineDeleter)
	if !ok {
		t.Skip("the engine deletes no lines")
	}
	count := func(f logstore.Filter) (n int64) {
		t.Helper()
		b, err := e.Count(ctx, f, 0)
		must(t, err)
		for _, x := range b {
			n += x.Count
		}
		return n
	}
	if _, err := d.DeleteLines(ctx, logstore.Filter{Hosts: []string{"mail"}}); !errors.Is(err, logstore.ErrBadFilter) || count(logstore.Filter{}) != int64(len(ls)) {
		t.Fatalf("a delete without a Data Source: %v", err)
	}
	some := 0
	for name, f := range someFilters() {
		if f.Sources == nil {
			f.Sources = []string{"ds-otlp"}
		}
		matched := newestFirst(f, ls)
		if len(matched) > 0 {
			some++
		}
		n, err := d.DeleteLines(ctx, f)
		if err != nil || n != int64(len(matched)) {
			t.Fatalf("%s: deleted %d lines (%v), want %d", name, n, err, len(matched))
		}
		if all, left := count(logstore.Filter{}), count(f); left != 0 || all != int64(len(ls)-len(matched)) {
			t.Fatalf("%s: %d lines left, %d of them matching; want %d and 0", name, all, left, len(ls)-len(matched))
		}
		if len(matched) > 0 {
			must(t, e.Append(ctx, matched))
		}
	}
	if some < 20 {
		t.Errorf("only %d filters matched any line", some)
	}
}

func testDisk(t *testing.T, newEngine NewEngine) {
	e := newEngine(t)
	d0, err := e.Disk(ctx)
	must(t, err)
	var ls []logstore.LogLine
	msg := strings.Repeat("a log line that takes space ", 8)
	for i := range 20000 {
		ls = append(ls, logstore.LogLine{Time: base.Add(-48 * time.Hour).Add(time.Duration(i) * time.Millisecond), Message: fmt.Sprint(i, msg)})
	}
	ls = append(ls, logstore.LogLine{Time: base, Message: "keep"})
	must(t, e.Append(ctx, ls))
	d1, err := e.Disk(ctx)
	must(t, err)
	if d1.Used <= d0.Used {
		t.Fatalf("20000 lines took no space: %d then %d", d0.Used, d1.Used)
	}
	must(t, e.DropDay(ctx, base.Add(-48*time.Hour)))
	d2, err := e.Disk(ctx)
	must(t, err)
	if d2.Used >= d1.Used {
		t.Errorf("dropping the big day freed nothing: %d then %d", d1.Used, d2.Used)
	}
}

// exportAll copies a day out with ExportDay.
func exportAll(t *testing.T, e logstore.Engine, day time.Time) []logstore.LogLine {
	t.Helper()
	var out []logstore.LogLine
	for l, err := range e.ExportDay(ctx, day) {
		must(t, err)
		out = append(out, l)
	}
	return out
}

func seq(ls []logstore.LogLine, failWith error) iter.Seq2[logstore.LogLine, error] {
	return func(yield func(logstore.LogLine, error) bool) {
		for _, l := range ls {
			if !yield(l, nil) {
				return
			}
		}
		if failWith != nil {
			yield(logstore.LogLine{}, failWith)
		}
	}
}

func testExportImport(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	a := load(t, newEngine, ls)
	b := newEngine(t)
	day := logstore.Day(base.Add(-2 * time.Hour))
	var want []logstore.LogLine
	for _, l := range newestFirst(logstore.Filter{}, ls) {
		if logstore.Day(l.Time).Equal(day) {
			want = append([]logstore.LogLine{l}, want...)
		}
	}
	got := exportAll(t, a, day)
	same(t, "ExportDay, oldest first", got, want)
	if len(exportAll(t, a, base.AddDate(1, 0, 0))) != 0 {
		t.Error("exporting a day that isn't there gave lines")
	}

	// Moving a day to another engine leaves it equal there, and moving it again changes nothing.
	for range 2 {
		n, err := b.ImportDay(ctx, day, a.ExportDay(ctx, day))
		must(t, err)
		if n != int64(len(want)) {
			t.Errorf("ImportDay stored %d, want %d", n, len(want))
		}
		na, _ := a.CountDay(ctx, day)
		nb, _ := b.CountDay(ctx, day)
		if na != nb || nb != int64(len(want)) {
			t.Errorf("CountDay: source %d, copy %d", na, nb)
		}
		same(t, "copy", exportAll(t, b, day), want)
	}
	days, _ := b.Days(ctx)
	if len(days) != 1 || !days[0].Equal(day) {
		t.Errorf("the copy has days %v", days)
	}
	p, err := b.Search(ctx, logstore.Filter{Limit: logstore.MaxLimit}, "")
	must(t, err)
	if len(p.Lines) != len(want) {
		t.Errorf("Search sees %d imported lines, want %d", len(p.Lines), len(want))
	}
	// Imported lines show up for Tail like any other arrival.
	tp, err := b.Tail(ctx, logstore.Filter{Limit: 100}, "0")
	must(t, err)
	if len(tp.Lines) != len(want) {
		t.Errorf("Tail sees %d imported lines, want %d", len(tp.Lines), len(want))
	}

	// Importing replaces what the day held.
	repl := []logstore.LogLine{{Time: day.Add(time.Hour), Received: day.Add(time.Hour), Message: "only line"}}
	_, err = b.ImportDay(ctx, day, seq(repl, nil))
	must(t, err)
	same(t, "replaced", exportAll(t, b, day), repl)
	// An empty import empties the day.
	n, err := b.ImportDay(ctx, day, seq(nil, nil))
	must(t, err)
	if days, _ := b.Days(ctx); n != 0 || len(days) != 0 {
		t.Errorf("empty import: %d lines, days %v", n, days)
	}
}

func testImportAtomic(t *testing.T, newEngine NewEngine) {
	e := newEngine(t)
	day := logstore.Day(base)
	old := []logstore.LogLine{{Time: day.Add(time.Hour), Received: day.Add(time.Hour), Message: "old"}}
	must(t, e.Append(ctx, old))
	good := []logstore.LogLine{{Time: day.Add(2 * time.Hour), Message: "new 1"}, {Time: day.Add(3 * time.Hour), Message: "new 2"}}
	boom := errors.New("source failed")

	if _, err := e.ImportDay(ctx, day, seq(append(slices.Clone(good), logstore.LogLine{Time: day.Add(-time.Hour), Message: "yesterday"}), nil)); !errors.Is(err, logstore.ErrWrongDay) {
		t.Errorf("a line from another day: %v", err)
	}
	if _, err := e.ImportDay(ctx, day, seq(good, boom)); !errors.Is(err, boom) {
		t.Errorf("a failing source: %v", err)
	}
	if _, err := e.ImportDay(ctx, day, seq([]logstore.LogLine{{Message: "no time"}}, nil)); !errors.Is(err, logstore.ErrInvalidLine) {
		t.Errorf("an invalid line: %v", err)
	}
	same(t, "the day after three failures", exportAll(t, e, day), old)
	// A failed import into an empty day leaves no day behind.
	other := day.AddDate(0, 0, -5)
	if _, err := e.ImportDay(ctx, other, seq([]logstore.LogLine{{Time: other.Add(time.Hour), Message: "x"}}, boom)); !errors.Is(err, boom) {
		t.Errorf("a failing source: %v", err)
	}
	if days, _ := e.Days(ctx); len(days) != 1 {
		t.Errorf("days after a failed import: %v", days)
	}
}

func testConcurrent(t *testing.T, newEngine NewEngine) {
	e := newEngine(t)
	var wg sync.WaitGroup
	const writers, per = 4, 50
	for w := range writers {
		wg.Go(func() {
			for i := range per {
				if err := e.Append(ctx, []logstore.LogLine{{Time: base.Add(time.Duration(w*per+i) * time.Second), Host: fmt.Sprint("h", w), Message: "x"}}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	for range 2 {
		wg.Go(func() {
			for range 20 {
				if _, err := e.Search(ctx, logstore.Filter{Limit: 10}, ""); err != nil {
					t.Error(err)
				}
				if _, err := e.Tail(ctx, logstore.Filter{}, ""); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	bs, err := e.Count(ctx, logstore.Filter{}, 0)
	must(t, err)
	if bs[0].Count != writers*per {
		t.Errorf("%d lines stored, want %d", bs[0].Count, writers*per)
	}
}

func testFacets(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	// model counts the non-empty values of one field among the lines matching f.
	model := func(f logstore.Filter, of func(logstore.LogLine) string) []logstore.Facet {
		counts := map[string]int64{}
		for _, l := range ls {
			if v := of(l); v != "" && match(f, l) {
				counts[v]++
			}
		}
		var out []logstore.Facet
		for v, n := range counts {
			out = append(out, logstore.Facet{Value: v, Count: n})
		}
		slices.SortFunc(out, func(a, b logstore.Facet) int {
			if a.Count != b.Count {
				return int(b.Count - a.Count)
			}
			return strings.Compare(a.Value, b.Value)
		})
		return out
	}
	check := func(name string, f logstore.Filter, per int) {
		got, err := e.Facets(ctx, f, per)
		must(t, err)
		if got.Incomplete {
			t.Errorf("%s: incomplete", name)
		}
		// Each list ignores the filter's own condition on its field.
		own := func(drop func(*logstore.Filter)) logstore.Filter { g := f; drop(&g); return g }
		for field, c := range map[string]struct {
			got []logstore.Facet
			f   logstore.Filter
			of  func(logstore.LogLine) string
		}{
			"sources":    {got.Sources, own(func(g *logstore.Filter) { g.Sources = nil }), func(l logstore.LogLine) string { return l.Source }},
			"hosts":      {got.Hosts, own(func(g *logstore.Filter) { g.Hosts = nil }), func(l logstore.LogLine) string { return l.Host }},
			"apps":       {got.Apps, own(func(g *logstore.Filter) { g.Apps = nil }), func(l logstore.LogLine) string { return l.App }},
			"units":      {got.Units, own(func(g *logstore.Filter) { g.Units = nil }), func(l logstore.LogLine) string { return l.Unit }},
			"containers": {got.Containers, own(func(g *logstore.Filter) { g.Containers = nil }), func(l logstore.LogLine) string { return l.Container }},
		} {
			want := model(c.f, c.of)
			if per > 0 && len(want) > per {
				want = want[:per]
			}
			if !slices.Equal(c.got, want) {
				t.Errorf("%s %s: got %v, want %v", name, field, c.got, want)
			}
		}
	}
	check("none", logstore.Filter{}, 100)
	check("limit per list", logstore.Filter{}, 1)
	check("host selected", logstore.Filter{Hosts: []string{"mail"}}, 100)
	check("severity", logstore.Filter{AtLeast: sev(logstore.Warning)}, 100)
	check("time", logstore.Filter{From: base.Add(-3 * time.Hour), To: base.Add(time.Hour)}, 100)
	check("text", logstore.Filter{Text: "smtp"}, 100)
	check("anywhere", logstore.Filter{Anywhere: "198.51.100.7"}, 100)
	check("excluded source", logstore.Filter{ExcludeSources: []string{"ds-otlp"}}, 100)
	check("nothing", logstore.Filter{Text: "nothing like this"}, 100)
	if got, _ := e.Facets(ctx, logstore.Filter{Limit: 1}, 100); len(got.Hosts) != 2 {
		t.Errorf("limit must be ignored: %v", got.Hosts)
	}
}

func testBadFilters(t *testing.T, newEngine NewEngine) {
	e := load(t, newEngine, stamp(fixture()))
	for name, f := range map[string]logstore.Filter{
		"bad regex":         {Regex: "("},
		"regex too long":    {Regex: strings.Repeat("a", logstore.MaxRegexLen+1)},
		"text too long":     {Text: strings.Repeat("a", logstore.MaxTextLen+1)},
		"anywhere too long": {Anywhere: strings.Repeat("a", logstore.MaxTextLen+1)},
		"severity":          {AtLeast: sev(logstore.Severity(9))},
		"empty field key":   {Fields: map[string]string{"": "x"}},
	} {
		_, err1 := e.Search(ctx, f, "")
		_, err2 := e.Tail(ctx, f, "")
		_, err3 := e.Count(ctx, f, 0)
		_, err4 := e.Facets(ctx, f, 10)
		for op, err := range map[string]error{"Search": err1, "Tail": err2, "Count": err3, "Facets": err4} {
			if !errors.Is(err, logstore.ErrBadFilter) {
				t.Errorf("%s %s: %v", name, op, err)
			}
		}
	}
}

// A search whose deadline has passed returns Incomplete with a Next that continues it,
// and following Next with time to spare finds every line, once.
func testSearchDeadline(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	f := logstore.Filter{Limit: 3}
	late, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	p, err := e.Search(late, f, "")
	must(t, err)
	if !p.Incomplete || p.Next == "" {
		t.Fatalf("expired deadline: Incomplete=%v Next=%q", p.Incomplete, p.Next)
	}
	var got []logstore.LogLine
	got = append(got, p.Lines...)
	for cur := p.Next; cur != ""; {
		p, err = e.Search(ctx, logstore.Filter{Limit: logstore.MaxLimit}, cur)
		must(t, err)
		if p.Incomplete {
			t.Fatal("incomplete with time to spare")
		}
		got = append(got, p.Lines...)
		cur = p.Next
	}
	same(t, "after resuming", got, newestFirst(logstore.Filter{}, ls))
	// Resuming from a cursor in the middle must not go back before it.
	mid, err := e.Search(ctx, logstore.Filter{Limit: 4}, "")
	must(t, err)
	p, err = e.Search(late, logstore.Filter{Limit: 4}, mid.Next)
	must(t, err)
	if !p.Incomplete || len(p.Lines) != 0 {
		t.Fatalf("expired deadline: %d lines, Incomplete=%v", len(p.Lines), p.Incomplete)
	}
	rest, err := e.Search(ctx, logstore.Filter{Limit: logstore.MaxLimit}, p.Next)
	must(t, err)
	same(t, "after resuming mid-way", append(mid.Lines, rest.Lines...), newestFirst(logstore.Filter{}, ls))
	// An expired deadline on Facets says so rather than failing.
	fc, err := e.Facets(late, logstore.Filter{}, 10)
	must(t, err)
	if !fc.Incomplete {
		t.Error("Facets: expired deadline not reported")
	}
}

func testScanned(t *testing.T, newEngine NewEngine) {
	ls := stamp(fixture())
	e := load(t, newEngine, ls)
	f := logstore.Filter{From: base.Add(-3 * time.Hour), To: base.Add(time.Hour), Text: "smtp", Limit: logstore.MaxLimit}
	p, err := e.Search(ctx, f, "")
	must(t, err)
	inRange := logstore.Filter{From: f.From, To: f.To}
	if want := int64(len(newestFirst(inRange, ls))); p.Scanned != want || want <= int64(len(p.Lines)) {
		t.Errorf("scanned %d lines (%d returned), want %d", p.Scanned, len(p.Lines), want)
	}
}
