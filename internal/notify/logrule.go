package notify

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// The Rule Templates about Log Lines. A Rule made from "Log lines match" counts the lines a
// filter matches in a window, as the Logs page filters them, and notifies when there are
// more than a number, per host, unit, Data Source or field value.
const (
	TemplateLogMatch = TemplateID("log_match")
	// TemplateLogErrors is built in and off by default: a Data Source's error lines.
	TemplateLogErrors = TemplateID("log_errors")
	// TemplateAuthFailed is built in and off by default: Stalwart's sign-in failures per IP address.
	TemplateAuthFailed = TemplateID("auth_failed")
)

// KindLogMatch is the one kind of Event the log templates report.
const KindLogMatch = "log_match"

// SubjectPrefix starts the subject of every Event of a log Rule, so a mute of one is a
// mute of log Events and is hidden from users who can't read logs. The subject of a Rule
// that counts per value is "logs:<value>", so muting a value mutes it for every log Rule;
// one that counts all lines together has "logs:<rule id>", so muting it mutes that Rule only.
const SubjectPrefix = "logs:"

// IsLogSubject says a mute's subject is one of a log Rule's.
func IsLogSubject(subject string) bool { return strings.HasPrefix(subject, SubjectPrefix) }

// isLogKind says an Event's message holds Log Lines, so only users who may read logs get it.
func isLogKind(kind string) bool { return kind == KindLogMatch }

// LogKinds are the Event kinds whose messages hold Log Lines.
var LogKinds = []string{KindLogMatch}

// IsLogTemplate says a Rule Template reads logs: only users who may read logs see its
// Rules, Events and messages.
func IsLogTemplate(id TemplateID) bool {
	return id == TemplateLogMatch || id == TemplateLogErrors || id == TemplateAuthFailed
}

// LogMatchData is the data of a log_match Event.
type LogMatchData struct {
	// Subject is the value the lines were counted per, "" when the Rule counts them together.
	Subject string
	// Per says what Subject is of: "host", "unit", "remoteIp". "" without a Subject.
	Per string
	// Count is how many lines matched in the window, Limit the number it had to exceed.
	Count int64
	Limit int
	// Window is how long the Rule counted over, such as "5 minutes".
	Window   string
	Headline string
	// Rule is the Rule's sentence.
	Rule string
	// First is the oldest matching line's message in the window, with when and where it came from.
	First     string
	FirstAt   string
	FirstFrom string
	// Query is the filter, with Subject, as the Logs page takes it; the link opens the page on it.
	Query string
	// From and To are the window the Rule counted; the link opens the page on it.
	From, To time.Time
}

var logMatchKind = EventKind{
	Kind: KindLogMatch, Label: "Log lines matched", Priority: Normal, Tags: []string{"scroll"},
	Message: MessageTemplate{
		Title: `{{.Headline}}`,
		Body: "{{md .Headline}}. The limit is {{.Limit}}.{{if .First}}\n\nThe first line, at {{.FirstAt}} from {{md .FirstFrom}}: `{{.First}}`{{end}}" +
			"\n\nThe Rule: {{md .Rule}}",
	},
	Sample: LogMatchData{Subject: "198.51.100.7", Per: "remoteIp", Count: 11, Limit: 10, Window: "5 minutes",
		Headline: "198.51.100.7: 11 log lines matched in 5 minutes",
		Rule:     "When more than 10 log lines (field event=auth.failed) arrive in 5 minutes, per remoteIp.",
		First:    "Authentication failed", FirstAt: "2026-12-07 09:30:12 UTC", FirstFrom: "mail stalwart",
		Query: "field=event%3Dauth.failed&field=remoteIp%3D198.51.100.7"},
}

// logPath opens the Logs page on the lines an Event counted: its window and its filter.
func logPath(ev Event) string {
	d := ev.Data.(LogMatchData)
	q := windowQuery(d.From, d.To)
	if d.Query != "" {
		sep := "?"
		if q != "" {
			sep = "&"
		}
		q += sep + d.Query
	}
	return "/logs" + q
}

// SourceNamer names a Data Source by its ID; it gives the ID back when the Source is gone.
type SourceNamer func(id string) string

func (n SourceNamer) name(id string) string {
	if n == nil {
		return id
	}
	return n(id)
}

// logDefaults are what a log template's fields start as.
type logDefaults struct {
	filter, count, window, windowUnit, per, perField string
}

func logParams(d logDefaults) []Field {
	return []Field{
		{Key: "filter", Label: "Lines that match", Type: FieldLogFilter, Default: d.filter,
			Help: "The filter the Logs page takes. Flowmon's own logs are never matched."},
		{Key: "count", Label: "More than", Type: FieldNumber, Required: true, Default: d.count, Help: "lines"},
		{Key: "window", Label: "In", Type: FieldNumber, Required: true, Default: d.window},
		{Key: "window_unit", Label: "Window unit", Type: FieldSelect, Required: true, Default: d.windowUnit, Options: []Option{
			{"minutes", "minutes"}, {"hours", "hours"}}},
		{Key: "per", Label: "Per", Type: FieldSelect, Required: true, Default: d.per, Options: []Option{
			{"none", "nothing"}, {"source", "Data Source"}, {"host", "host"}, {"unit", "unit"}, {"app", "app"},
			{"container", "container"}, {"field", "a field"}},
			Help: "Counts each value on its own, and notifies about each one."},
		{Key: "per_field", Label: "Field", Type: FieldText, Required: true, Default: d.perField, Placeholder: "remoteIp", When: "per=field"},
	}
}

var logMatchTemplate = RuleTemplate{
	ID:       TemplateLogMatch,
	Name:     "Log lines match",
	Sentence: "When more than a number of log lines that match a filter arrive in a time window, per host, unit or field value.",
	Params:   logParams(logDefaults{count: "10", window: "5", windowUnit: "minutes", per: "none"}),
	Kinds:    []EventKind{logMatchKind},
}

var logErrorsTemplate = RuleTemplate{
	ID:       TemplateLogErrors,
	Name:     "A sender's lines contain errors",
	Sentence: "When a log sender's Data Source has more than 5 lines of error or worse in 5 minutes.",
	Builtin:  true,
	Enabled:  false,
	Params:   logParams(logDefaults{filter: "severity=error", count: "5", window: "5", windowUnit: "minutes", per: "source"}),
	Kinds:    []EventKind{logMatchKind},
}

var authFailedTemplate = RuleTemplate{
	ID:       TemplateAuthFailed,
	Name:     "Repeated sign-in failures",
	Sentence: "When Stalwart logs auth.failed more than 10 times in 5 minutes from one remoteIp.",
	Builtin:  true,
	Enabled:  false,
	Params: logParams(logDefaults{filter: "field=event%3Dauth.failed", count: "10", window: "5", windowUnit: "minutes", per: "field",
		perField: "remoteIp"}),
	Kinds: []EventKind{logMatchKind},
}

// logSpec is a log Rule's parameters, checked and converted.
type logSpec struct {
	// filter has no time range, and always leaves Flowmon's own logs out.
	filter logstore.Filter
	// values is the filter as the Logs page takes it, in its canonical form.
	values url.Values
	// limit is how many lines the window may hold before the Rule fires.
	limit   int
	minutes int
	by      logstore.Group
	// per is "none", a column or "field"; perName is what Event data calls it.
	per     string
	perName string
}

func (s logSpec) window() time.Duration { return time.Duration(s.minutes) * time.Minute }

// subjectOf is the Event subject of a counted value of Rule rule.
func (s logSpec) subjectOf(rule, value string) string {
	if s.per == "none" {
		return SubjectPrefix + rule
	}
	return SubjectPrefix + value
}

// valueOf is the counted value an Event subject of this Rule stands for.
func (s logSpec) valueOf(subject string) string {
	if s.per == "none" {
		return ""
	}
	return strings.TrimPrefix(subject, SubjectPrefix)
}

// label is a counted value as a message writes it: a Data Source by its name, and cut when
// it is long. The Event's subject and its link keep the whole value, so two long values that
// start the same stay two.
func (s logSpec) label(value string, names SourceNamer) string {
	if s.per == "source" {
		value = names.name(value)
	}
	return shown(value)
}

// filterFor narrows the filter to the lines of one counted value, and returns it with the
// Logs page's form of it.
func (s logSpec) filterFor(value string) (logstore.Filter, url.Values) {
	f, v := s.filter, url.Values{}
	for k, vals := range s.values {
		v[k] = slices.Clone(vals)
	}
	switch {
	case s.per == "none":
	case s.by.Field != "":
		f.Fields = map[string]string{}
		for k, val := range s.filter.Fields {
			f.Fields[k] = val
		}
		f.Fields[s.by.Field] = value
		v["field"] = append(slices.DeleteFunc(v["field"], func(kv string) bool { return strings.HasPrefix(kv, s.by.Field+"=") }), s.by.Field+"="+value)
	default:
		set := []string{value}
		switch s.by.Column {
		case "source":
			f.Sources = set
		case "host":
			f.Hosts = set
		case "app":
			f.Apps = set
		case "unit":
			f.Units = set
		case "container":
			f.Containers = set
		}
		v[s.by.Column] = set
	}
	return f, v
}

// sentence says what the Rule does.
func (s logSpec) sentence(names SourceNamer) string {
	what := "log lines"
	if w := s.words(names); w != "" {
		what += " (" + w + ")"
	}
	out := fmt.Sprintf("When more than %d %s arrive in %s", s.limit, what, formatDuration(s.window()))
	if s.per != "none" {
		out += ", per " + s.perLabel()
	}
	return out + "."
}

func (s logSpec) perLabel() string {
	if s.per == "source" {
		return "Data Source"
	}
	return s.perName
}

// words describes the filter.
func (s logSpec) words(names SourceNamer) string {
	v := s.values
	var parts []string
	if sev := v.Get("severity"); sev != "" {
		parts = append(parts, "severity "+sev+" or worse")
	}
	for _, k := range []string{"source", "host", "app", "unit", "container"} {
		if x := v.Get(k); x != "" {
			label := k
			if k == "source" {
				label, x = "Data Source", names.name(x)
			}
			parts = append(parts, label+" "+x)
		}
	}
	for _, kv := range v["field"] {
		parts = append(parts, "field "+kv)
	}
	if x := v.Get("q"); x != "" {
		parts = append(parts, "text "+strconv.Quote(x))
	}
	if x := v.Get("regex"); x != "" {
		parts = append(parts, "regex "+strconv.Quote(x))
	}
	return strings.Join(parts, ", ")
}

// headline is the Event's one line.
func (s logSpec) headline(label string, count int64) string {
	lines := strconv.FormatInt(count, 10) + " log lines matched"
	if count == 1 {
		lines = "1 log line matched"
	}
	lines += " in " + formatDuration(s.window())
	if s.per == "none" {
		return lines
	}
	return label + ": " + lines
}

// parseLog checks params against the template and returns the Rule's spec and the params
// to store: defaults filled in, fields that don't apply dropped.
func parseLog(id TemplateID, params map[string]string) (logSpec, map[string]string, error) {
	tpl, ok := templateByID(id)
	if !ok || !IsLogTemplate(id) {
		return logSpec{}, nil, invalid("template", "there is no Rule Template %q you can make Rules from", id)
	}
	for k := range params {
		if !hasField(tpl.Params, k) {
			return logSpec{}, nil, invalid(k, "%s has no setting %q", tpl.Name, k)
		}
	}
	var active []Field
	in := map[string]string{}
	for _, f := range tpl.Params {
		if whenMatches(f.When, tpl.Params, params) {
			f.When = ""
			active = append(active, f)
			in[f.Key] = params[f.Key]
		}
	}
	prepared, _, err := KindSpec{Name: tpl.Name, Fields: active}.prepare(in, nil)
	if err != nil {
		return logSpec{}, nil, err
	}
	s := logSpec{per: prepared["per"]}
	if s.filter, s.values, err = parseLogFilter(prepared["filter"]); err != nil {
		return logSpec{}, nil, err
	}
	if s.limit, _ = strconv.Atoi(prepared["count"]); s.limit > MaxLogLimit {
		return logSpec{}, nil, invalid("count", "More than is at most %d", MaxLogLimit)
	}
	n, _ := strconv.Atoi(prepared["window"])
	s.minutes = n
	if prepared["window_unit"] == "hours" {
		s.minutes = n * 60
	}
	if n < 1 || time.Duration(s.minutes)*time.Minute > MaxWindow {
		return logSpec{}, nil, invalid("window", "In is between 1 minute and 24 hours")
	}
	switch s.per {
	case "none":
	case "field":
		key := strings.TrimSpace(prepared["per_field"])
		if err := checkFieldName(key); err != nil {
			return logSpec{}, nil, invalid("per_field", "%s", err)
		}
		prepared["per_field"] = key
		s.by = logstore.Group{Field: key}
		s.perName = key
		// A value's lines are read with its field in the filter, so both count toward the limit.
		fields := len(s.filter.Fields)
		if _, has := s.filter.Fields[key]; !has {
			fields++
		}
		if fields > logstore.MaxFields {
			return logSpec{}, nil, invalid("per_field", "the filter's fields and this one are more than %d", logstore.MaxFields)
		}
	default:
		s.by, s.perName = logstore.Group{Column: s.per}, s.per
	}
	if err := s.by.Validate(); err != nil {
		return logSpec{}, nil, invalid("per", "%s", strings.TrimPrefix(err.Error(), logstore.ErrBadFilter.Error()+": "))
	}
	if prepared["filter"] != "" {
		prepared["filter"] = s.values.Encode()
	}
	return s, prepared, nil
}

// maxFieldNameLen bounds a field's name.
const maxFieldNameLen = 100

// checkFieldName rejects a field name the Logs page's "name=value" filter can't carry.
func checkFieldName(key string) error {
	switch {
	case key == "":
		return errors.New("Field is required")
	case len(key) > maxFieldNameLen:
		return fmt.Errorf("Field is at most %d characters", maxFieldNameLen)
	case strings.ContainsAny(key, "=&#"):
		return errors.New("Field can't contain =, & or #")
	}
	for _, r := range key {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("Field can't contain spaces or control characters")
		}
	}
	return nil
}

// MaxLogLimit is the largest "more than" a log Rule takes.
const MaxLogLimit = 1_000_000_000

// logFilterKeys are the parameters of the Logs page's filter that a Rule can hold, and
// whether each takes one value. The time range is the Rule's window, and a trace or span is
// one request's, not a Rule's.
var logFilterKeys = map[string]bool{"q": true, "regex": true, "severity": true, "source": true, "host": true, "app": true,
	"unit": true, "container": true, "field": false}

// parseLogFilter reads a filter written as the log search API takes it. It returns what the
// Log Store runs, which never includes Flowmon's own logs, and the filter in its canonical
// form.
func parseLogFilter(query string) (logstore.Filter, url.Values, error) {
	var f logstore.Filter
	raw, err := url.ParseQuery(query)
	if err != nil {
		return f, nil, invalid("filter", "the filter must be written as a query string, such as severity=error&host=mail")
	}
	canon := url.Values{}
	for k, vals := range raw {
		single, known := logFilterKeys[k]
		switch {
		case !known:
			return f, nil, invalid("filter", "a Rule's filter has no %q; its time range is its window", k)
		case single && len(vals) > 1:
			return f, nil, invalid("filter", "%s takes one value", k)
		case k == "field" && len(vals) > logstore.MaxFields:
			return f, nil, invalid("filter", "at most %d fields", logstore.MaxFields)
		}
		for _, x := range vals {
			if x == "" {
				return f, nil, invalid("filter", "%s has no value", k)
			}
		}
		canon[k] = slices.Clone(vals)
	}
	slices.Sort(canon["field"])
	canon["field"] = slices.Compact(canon["field"])
	if len(canon["field"]) == 0 {
		delete(canon, "field")
	}
	if sev := canon.Get("severity"); sev != "" {
		level, ok := severityOf(sev)
		if !ok {
			return f, nil, invalid("filter", "severity must be one of emergency, alert, critical, error, warning, notice, info, debug, or 0 to 7")
		}
		f.AtLeast = &level
		canon.Set("severity", level.String())
	}
	if canon.Get("source") == logstore.FlowmonSource {
		return f, nil, invalid("filter", "Flowmon's own logs can't be matched by a Rule")
	}
	if len(canon["field"]) > 0 {
		f.Fields = map[string]string{}
	}
	for _, kv := range canon["field"] {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return f, nil, invalid("filter", "field must be name=value")
		}
		if prev, dup := f.Fields[k]; dup && prev != v {
			return f, nil, invalid("filter", "field %q has two values", k)
		}
		f.Fields[k] = v
	}
	if x := canon.Get("source"); x != "" {
		f.Sources = []string{x}
	}
	for k, into := range map[string]*[]string{"host": &f.Hosts, "app": &f.Apps, "unit": &f.Units, "container": &f.Containers} {
		if x := canon.Get(k); x != "" {
			*into = []string{x}
		}
	}
	f.Text, f.Regex = canon.Get("q"), canon.Get("regex")
	f.ExcludeSources = []string{logstore.FlowmonSource}
	if err := f.Validate(); err != nil {
		return f, nil, invalid("filter", "%s", strings.TrimPrefix(err.Error(), logstore.ErrBadFilter.Error()+": "))
	}
	return f, canon, nil
}

// severityOf reads a level by name ("warning") or number ("4").
func severityOf(s string) (logstore.Severity, bool) {
	for i := logstore.Emergency; i <= logstore.Debug; i++ {
		if strings.EqualFold(s, i.String()) {
			return i, true
		}
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && logstore.Severity(n).Valid() {
		return logstore.Severity(n), true
	}
	return 0, false
}
