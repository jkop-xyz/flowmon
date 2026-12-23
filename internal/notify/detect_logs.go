package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// LogSource is what log Rules read from the Log Store. A logstore.Engine implements it.
type LogSource interface {
	CountBy(ctx context.Context, f logstore.Filter, by logstore.Group, bucket time.Duration) ([]logstore.GroupCount, error)
	TopBy(ctx context.Context, f logstore.Filter, by logstore.Group, moreThan int64, limit int) (logstore.Top, error)
	Search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (logstore.Page, error)
}

// LogLag is how long after a minute ends the detector waits for its Log Lines to arrive. A
// line stamped by its sender's clock can still be late; the next minute's window counts it,
// except for a 1-minute window, which never looks back at a minute that was skipped.
const LogLag = 10 * time.Second

const (
	// logQueryTimeout bounds one query of the Log Store, so a slow one can't hold the
	// detectors back; a Rule that times out is skipped this minute.
	logQueryTimeout = 10 * time.Second
	// maxLogFires is how many values one Rule reports in one minute. The others are
	// counted into one summary Event, so a field with thousands of values over the limit
	// can't flood the Activity tab or hold the loop.
	maxLogFires = 20
	// maxTracked is how many values over the limit the Log Store hands back for one Rule.
	maxTracked = 1000
)

// LogsDetector evaluates the log Rules once a minute. A Rule costs one grouped count of the
// Log Store, however many values it counts per, and reads lines only for a Rule that fires.
type LogsDetector struct {
	State  StateStore
	Emit   Emitter
	Rules  RuleSource
	Logs   LogSource
	Logger *slog.Logger
	// SourceName names a Data Source by its ID for messages; nil writes the ID.
	SourceName SourceNamer

	lastEnd time.Time
}

type logRule struct {
	id       string
	spec     logSpec
	cooldown time.Duration
}

// loadLogRules returns the enabled log Rules, skipping any whose params no longer check out.
func loadLogRules(stored []flowstore.NotificationRule, logger *slog.Logger) []logRule {
	var out []logRule
	for _, r := range stored {
		if !r.Enabled || !IsLogTemplate(TemplateID(r.Template)) {
			continue
		}
		spec, _, err := parseLog(TemplateID(r.Template), paramsOf(r))
		if err != nil {
			if logger != nil {
				logger.Warn("a log rule has invalid settings", "rule", r.ID, "err", err)
			}
			continue
		}
		out = append(out, logRule{r.ID, spec, r.Cooldown})
	}
	return out
}

// Check evaluates the Rules at the end of the latest minute the lag has passed. A Rule
// that can't be counted now is skipped: the next minute's window covers the same lines
// (but not for a 1-minute window).
func (d *LogsDetector) Check(ctx context.Context, now time.Time) error {
	end := now.Add(-LogLag).UTC().Truncate(time.Minute)
	if !end.After(d.lastEnd) {
		return nil
	}
	stored, err := d.Rules.NotificationRules(ctx)
	if err != nil {
		return err
	}
	rules := loadLogRules(stored, d.Logger)
	if len(rules) > 0 {
		state, err := d.State.NotificationState(ctx, "thr:")
		if err != nil {
			return err
		}
		updates := map[string]string{}
		for _, r := range rules {
			if err := d.evaluate(ctx, r, end, state, updates); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if d.Logger != nil {
					d.Logger.Warn("a log rule could not be evaluated", "rule", r.id, "err", err)
				}
			}
		}
		if len(updates) > 0 {
			if err := d.State.SetNotificationState(ctx, updates); err != nil {
				return err
			}
		}
	}
	d.lastEnd = end
	return nil
}

// evaluate counts one Rule's window ending at end, and steps its state for every value that
// matters: the ones over the limit, and the ones it remembers. At most maxLogFires values
// are reported; the rest are remembered as over and summed into one Event. A value whose
// Event can't be recorded keeps its state, so the next check tries it again, and doesn't
// hold up the others.
func (d *LogsDetector) evaluate(ctx context.Context, r logRule, end time.Time, state, updates map[string]string) error {
	from := end.Add(-r.spec.window())
	f := r.spec.filter
	f.From, f.To = from, end
	qctx, cancel := context.WithTimeout(ctx, logQueryTimeout)
	defer cancel()
	top, err := d.Logs.TopBy(qctx, f, r.spec.by, int64(r.spec.limit), maxTracked)
	if err != nil {
		return err
	}
	counts := make(map[string]int64, len(top.Values))
	subjects := make(map[string]string, len(top.Values))
	for _, c := range top.Values {
		counts[c.Value] = c.Count
		subjects[r.spec.subjectOf(r.id, c.Value)] = c.Value
	}
	prefix := thresholdStatePrefix(r.id)
	for k := range state {
		if s, ok := strings.CutPrefix(k, prefix); ok {
			if _, counted := subjects[s]; !counted {
				subjects[s] = r.spec.valueOf(s)
			}
		}
	}
	var failed error
	fired, more := 0, max(top.Total-len(top.Values), 0)
	for _, subject := range slices.Sorted(maps.Keys(subjects)) {
		value := subjects[subject]
		key := prefix + subject
		prev := parseThresholdState(state[key])
		next, act := stepThreshold(prev, end, counts[value] > int64(r.spec.limit), r.cooldown)
		switch {
		case act == actNone:
		case fired >= maxLogFires:
			more++
		default:
			fired++
			ev := d.event(ctx, r, subject, value, counts[value], from, end)
			if act == actStill {
				ev.Hold = stillOverReason
			}
			if err := d.Emit.Emit(ctx, ev); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				failed = errors.Join(failed, err)
				continue
			}
		}
		if next != prev {
			updates[key] = next.String()
			state[key] = next.String()
		}
	}
	if more > 0 {
		failed = errors.Join(failed, d.Emit.Emit(ctx, d.summary(r, more, from, end)))
	}
	return failed
}

// summary is the one Event for the values past the cap.
func (d *LogsDetector) summary(r logRule, more int, from, end time.Time) Event {
	what := "values"
	if r.spec.per == "none" {
		what = "lines"
	}
	headline := fmt.Sprintf("and %s more %s %s over the limit", thousands(more), r.spec.perLabel(), what)
	_, q := r.spec.filterFor("")
	data := LogMatchData{Per: r.spec.perName, Count: int64(more), Limit: r.spec.limit, Window: formatDuration(r.spec.window()), Headline: headline,
		Rule: r.spec.sentence(d.SourceName), Query: q.Encode(), From: from, To: end}
	return Event{ID: fmt.Sprintf("log:%s:more:%d", r.id, end.Unix()), Rule: r.id, Kind: KindLogMatch, Subject: SubjectPrefix + r.id + ":more", Time: end, Data: data}
}

// thousands writes n with commas: 1,980.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func (d *LogsDetector) event(ctx context.Context, r logRule, subject, value string, n int64, from, end time.Time) Event {
	f, q := r.spec.filterFor(value)
	label := r.spec.label(value, d.SourceName)
	data := LogMatchData{Count: n, Limit: r.spec.limit, Window: formatDuration(r.spec.window()), Headline: r.spec.headline(label, n),
		Rule: r.spec.sentence(d.SourceName), Query: q.Encode(), From: from, To: end}
	if r.spec.per != "none" {
		data.Subject, data.Per = label, r.spec.perName
	}
	f.From, f.To = from, end
	if line, ok := firstLine(ctx, d.Logs, f, d.Logger); ok {
		data.First, data.FirstAt, data.FirstFrom = describeLine(line)
	}
	return Event{ID: fmt.Sprintf("log:%s:%s:%d", r.id, subject, end.Unix()), Rule: r.id, Kind: KindLogMatch, Subject: subject, Time: end, Data: data}
}

// firstLinePages bounds how many pages firstLine reads of the first minute.
const (
	firstLinePages    = 3
	firstLinePageSize = 500
)

// firstLine is the oldest line f matches. It finds the first minute that has one with a
// count by minute, then reads that minute, so it never reads the whole window. In a minute
// with more than firstLinePages*firstLinePageSize lines it is the oldest of the newest of them.
func firstLine(ctx context.Context, logs LogSource, f logstore.Filter, logger *slog.Logger) (logstore.LogLine, bool) {
	ctx, cancel := context.WithTimeout(ctx, logQueryTimeout)
	defer cancel()
	fail := func(err error) (logstore.LogLine, bool) {
		if logger != nil {
			logger.Debug("the first line of a log rule's match could not be read", "err", err)
		}
		return logstore.LogLine{}, false
	}
	minutes, err := logs.CountBy(ctx, f, logstore.Group{}, time.Minute)
	if err != nil {
		return fail(err)
	}
	if len(minutes) == 0 {
		return logstore.LogLine{}, false
	}
	first := minutes[0].Start
	f.From, f.To = laterOf(f.From, first), earlierOf(f.To, first.Add(time.Minute))
	f.Limit = firstLinePageSize
	var oldest logstore.LogLine
	found := false
	var cursor logstore.Cursor
	for range firstLinePages {
		page, err := logs.Search(ctx, f, cursor)
		if err != nil {
			return fail(err)
		}
		if n := len(page.Lines); n > 0 {
			oldest, found = page.Lines[n-1], true
		}
		if page.Next == "" || page.Incomplete {
			break
		}
		cursor = page.Next
	}
	return oldest, found
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlierOf(a, b time.Time) time.Time {
	if a.IsZero() || b.Before(a) {
		return b
	}
	return a
}

const (
	// maxFirstRunes cuts a line's message in a notification.
	maxFirstRunes = 300
	// maxShownRunes cuts a counted value, and where a line came from. A Log Line may hold
	// thousands of characters in each.
	maxShownRunes = 200
)

// shown is a value from a Log Line as a message writes it: on one line, and cut.
func shown(s string) string { return cut(strings.Join(strings.Fields(s), " "), maxShownRunes) }

// describeLine writes a line for a message: its text on one line without backticks (the
// message puts it in code), when it happened and where it came from.
func describeLine(l logstore.LogLine) (message, at, from string) {
	m := strings.NewReplacer("`", "'", "\r", " ", "\n", " ").Replace(strings.TrimSpace(l.Message))
	if utf8.RuneCountInString(m) > maxFirstRunes {
		m = string([]rune(m)[:maxFirstRunes]) + "…"
	}
	origin := l.Unit
	if origin == "" {
		origin = l.App
	}
	parts := slices.DeleteFunc([]string{l.Host, origin}, func(s string) bool { return s == "" })
	return m, l.Time.UTC().Format("2006-01-02 15:04:05 UTC"), shown(strings.Join(parts, " "))
}
