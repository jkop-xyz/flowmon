package notify

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// LogSource is what log Rules read from the Log Store. A logstore.Engine implements it.
type LogSource interface {
	CountBy(ctx context.Context, f logstore.Filter, by logstore.Group, bucket time.Duration) ([]logstore.GroupCount, error)
	Search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (logstore.Page, error)
}

// LogLag is how long after a minute ends the detector waits for its Log Lines to arrive. A
// line stamped by its sender's clock can still be late; the next minute's window counts it.
const LogLag = 10 * time.Second

// firstLineTimeout bounds the search for a message's first line, so a slow Log Store can't
// hold a Rule back.
const firstLineTimeout = 5 * time.Second

// LogsDetector evaluates the log Rules once a minute. A Rule costs one grouped count of the
// Log Store, however many values it counts per; the lines are only read for a Rule that fires.
type LogsDetector struct {
	State  StateStore
	Emit   Emitter
	Rules  RuleSource
	Logs   LogSource
	Logger *slog.Logger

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
// that can't be counted now is skipped: the next minute's window covers the same lines.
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
// matters: the ones over the limit, and the ones it remembers.
func (d *LogsDetector) evaluate(ctx context.Context, r logRule, end time.Time, state, updates map[string]string) error {
	from := end.Add(-r.spec.window())
	f := r.spec.filter
	f.From, f.To = from, end
	counts, err := d.Logs.CountBy(ctx, f, r.spec.by, 0)
	if err != nil {
		return err
	}
	byValue := map[string]int64{}
	subjects := map[string]string{}
	for _, c := range counts {
		byValue[c.Value] = c.Count
		subjects[r.spec.subjectOf(c.Value)] = c.Value
	}
	prefix := thresholdStatePrefix(r.id)
	for k := range state {
		if s, ok := strings.CutPrefix(k, prefix); ok {
			if _, counted := subjects[s]; !counted {
				subjects[s] = s
			}
		}
	}
	for _, subject := range slices.Sorted(maps.Keys(subjects)) {
		value := subjects[subject]
		n := byValue[value]
		key := prefix + subject
		prev := parseThresholdState(state[key])
		next, act := stepThreshold(prev, end, n > int64(r.spec.limit), r.cooldown)
		if act != actNone {
			ev := d.event(ctx, r, subject, value, n, from, end)
			if act == actStill {
				ev.Hold = stillOverReason
			}
			if err := d.Emit.Emit(ctx, ev); err != nil {
				return err
			}
		}
		if next != prev {
			updates[key] = next.String()
			state[key] = next.String()
		}
	}
	return nil
}

func (d *LogsDetector) event(ctx context.Context, r logRule, subject, value string, n int64, from, end time.Time) Event {
	f, q := r.spec.filterFor(value)
	data := LogMatchData{Count: n, Limit: r.spec.limit, Window: formatDuration(r.spec.window()), Headline: r.spec.headline(value, n),
		Rule: r.spec.sentence(), Query: q.Encode(), From: from, To: end}
	if r.spec.per != "none" {
		data.Subject, data.Per = value, r.spec.perName
	}
	f.From, f.To = from, end
	if line, ok := firstLine(ctx, d.Logs, f); ok {
		data.First, data.FirstAt, data.FirstFrom = describeLine(line)
	}
	return Event{ID: fmt.Sprintf("log:%s:%s:%d", r.id, subject, end.Unix()), Rule: r.id, Kind: KindLogMatch, Subject: subject, Time: end, Data: data}
}

// firstLinePages bounds how far back firstLine pages to find the oldest line.
const (
	firstLinePages    = 3
	firstLinePageSize = 500
)

// firstLine is the oldest line f matches, or the oldest of the newest firstLinePages*firstLinePageSize
// when it matches more than that: reading every line of a busy window would cost more than the message is worth.
func firstLine(ctx context.Context, logs LogSource, f logstore.Filter) (logstore.LogLine, bool) {
	ctx, cancel := context.WithTimeout(ctx, firstLineTimeout)
	defer cancel()
	f.Limit = firstLinePageSize
	var oldest logstore.LogLine
	found := false
	var cursor logstore.Cursor
	for range firstLinePages {
		page, err := logs.Search(ctx, f, cursor)
		if err != nil {
			break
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

// maxFirstRunes cuts a line's message in a notification.
const maxFirstRunes = 300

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
	return m, l.Time.UTC().Format("2006-01-02 15:04:05 UTC"), strings.Join(parts, " ")
}
