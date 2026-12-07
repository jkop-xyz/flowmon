package notify

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// TrafficSource answers about traffic from the minute Rollups. *flowstore.Store implements it.
type TrafficSource interface {
	MinuteTraffic(ctx context.Context, kind flowstore.TrafficKind, from, to time.Time, byPeer bool, only string) ([]flowstore.TrafficRow, error)
}

// RuleSource lists the Rules. *flowstore.Store implements it.
type RuleSource interface {
	NotificationRules(ctx context.Context) ([]flowstore.NotificationRule, error)
}

// ThresholdDetector evaluates the user's threshold Rules once a minute, after the
// Watermark has moved past the minute. Each kind of subject (Device, Local Host, network)
// costs one Rollup query for all Rules, however many there are.
type ThresholdDetector struct {
	State   StateStore
	Emit    Emitter
	Rules   RuleSource
	Traffic TrafficSource
	Name    DeviceNamer
	// Watermark is how long after a minute ends its Rollups may still change.
	Watermark func() time.Duration
	Logger    *slog.Logger

	lastEnd time.Time
}

// thresholdStatePrefix starts the keys of a Rule's state: "<prefix><rule>:<subject>".
func thresholdStatePrefix(rule string) string { return "thr:" + rule + ":" }

type thresholdRule struct {
	id       string
	spec     thresholdSpec
	cooldown time.Duration
}

// loadThresholdRules returns the enabled threshold Rules, skipping any whose params no
// longer check out.
func loadThresholdRules(stored []flowstore.NotificationRule, logger *slog.Logger) []thresholdRule {
	var out []thresholdRule
	for _, r := range stored {
		if r.Builtin || !r.Enabled || !isThresholdTemplate(TemplateID(r.Template)) {
			continue
		}
		spec, _, err := parseThreshold(TemplateID(r.Template), paramsOf(r))
		if err != nil {
			if logger != nil {
				logger.Warn("a threshold rule has invalid settings", "rule", r.ID, "err", err)
			}
			continue
		}
		out = append(out, thresholdRule{r.ID, spec, r.Cooldown})
	}
	return out
}

// Check evaluates the Rules at the end of the latest minute the Watermark has passed.
func (d *ThresholdDetector) Check(ctx context.Context, now time.Time) error {
	var wm time.Duration
	if d.Watermark != nil {
		wm = d.Watermark()
	}
	end := now.Add(-wm).UTC().Truncate(time.Minute)
	if !end.After(d.lastEnd) {
		return nil
	}
	stored, err := d.Rules.NotificationRules(ctx)
	if err != nil {
		return err
	}
	rules := loadThresholdRules(stored, d.Logger)
	if len(rules) > 0 {
		if err := d.evaluate(ctx, end, rules); err != nil {
			return err
		}
	}
	d.lastEnd = end
	return nil
}

func (d *ThresholdDetector) evaluate(ctx context.Context, end time.Time, rules []thresholdRule) error {
	state, err := d.State.NotificationState(ctx, "thr:")
	if err != nil {
		return err
	}
	byKind := map[flowstore.TrafficKind][]thresholdRule{}
	for _, r := range rules {
		byKind[r.spec.kind()] = append(byKind[r.spec.kind()], r)
	}
	updates := map[string]string{}
	for kind, group := range byKind {
		window, byPeer := time.Duration(0), false
		for _, r := range group {
			window = max(window, r.spec.window())
			byPeer = byPeer || r.spec.byPeer()
		}
		rows, err := d.Traffic.MinuteTraffic(ctx, kind, end.Add(-window), end, byPeer, "")
		if err != nil {
			return err
		}
		bySubject := map[string][]flowstore.TrafficRow{}
		for _, row := range rows {
			bySubject[row.Subject] = append(bySubject[row.Subject], row)
		}
		for _, r := range group {
			prefix := thresholdStatePrefix(r.id)
			subjects := map[string]bool{}
			if r.spec.only != "" {
				subjects[r.spec.only] = true
			} else {
				for s := range bySubject {
					subjects[s] = true
				}
				for k := range state {
					if s, ok := strings.CutPrefix(k, prefix); ok {
						subjects[s] = true
					}
				}
			}
			n := r.spec.minutes
			from := end.Add(-r.spec.window())
			for _, subject := range slices.Sorted(maps.Keys(subjects)) {
				vals := r.spec.minuteValues(bySubject[subject], from, n)
				ser := newSeries(r.spec, vals)
				key := prefix + subject
				prev := parseThresholdState(state[key])
				next, act := stepThreshold(prev, end, ser.over(n-1), r.cooldown)
				if act != actNone {
					label, ref := subjectLabel(ctx, d.Name, r.spec, subject)
					ev := Event{ID: fmt.Sprintf("thr:%s:%s:%d", r.id, subject, end.Unix()), Rule: r.id, Kind: KindThreshold, Subject: subject, Time: end,
						Data: ThresholdData{Subject: label, Device: ref, Host: hostOf(r.spec, subject), Headline: r.spec.headline(label, ser.value(n-1)),
							Rule: r.spec.sentence(label), Measured: r.spec.formatValue(ser.value(n - 1)), Limit: r.spec.amount}}
					if act == actStill {
						ev.Hold = stillOverReason
					}
					if err := d.Emit.Emit(ctx, ev); err != nil {
						return err
					}
				}
				if next != prev {
					updates[key] = next.String()
				}
			}
		}
	}
	if len(updates) == 0 {
		return nil
	}
	return d.State.SetNotificationState(ctx, updates)
}

func hostOf(s thresholdSpec, subject string) string {
	if s.subject == "host" {
		return subject
	}
	return ""
}

// stillOverReason is why an Event is held when the cooldown ended and the value is above the limit.
const stillOverReason = "still above the limit; the next message waits until it drops under"

// subjectLabel names the subject for a message and its sentence.
func subjectLabel(ctx context.Context, name DeviceNamer, s thresholdSpec, subject string) (string, DeviceRef) {
	switch s.kind() {
	case flowstore.TrafficNetwork:
		return "The whole network", DeviceRef{}
	case flowstore.TrafficHost:
		return subject, DeviceRef{}
	}
	mac, err := flow.ParseMAC(subject)
	if err != nil || name == nil {
		return subject, DeviceRef{MAC: subject}
	}
	ref := name(ctx, mac)
	return ref.Label(), ref
}
