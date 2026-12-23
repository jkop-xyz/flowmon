package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// TrafficSource answers about traffic from the minute Rollups. *flowstore.Store implements it.
type TrafficSource interface {
	MinuteTraffic(ctx context.Context, kind flowdata.TrafficKind, from, to time.Time, byPeer bool, only string) ([]flowdata.TrafficRow, error)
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
	// WAN reads the WAN load from SNMP Interface Counters; nil leaves WAN Rules unevaluated.
	WAN  WANReader
	Name DeviceNamer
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
		if !r.Enabled || !isThresholdTemplate(TemplateID(r.Template)) {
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
	byKind := map[flowdata.TrafficKind][]thresholdRule{}
	for _, r := range rules {
		byKind[r.spec.kind()] = append(byKind[r.spec.kind()], r)
	}
	updates := map[string]string{}
	// A subject whose Event can't be recorded keeps its state, so the next check tries it
	// again, and doesn't hold up the others.
	var failed error
	for _, r := range byKind[kindWAN] {
		vals, problem, err := wanValues(ctx, d.WAN, r.spec, end.Add(-r.spec.window()), r.spec.minutes)
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		if problem != "" {
			continue // nothing to measure: the Rule records nothing
		}
		failed = errors.Join(failed, d.apply(ctx, r, "wan", vals, end, state, updates))
	}
	delete(byKind, kindWAN)
	for kind, group := range byKind {
		window, byPeer := time.Duration(0), false
		for _, r := range group {
			window = max(window, r.spec.window())
			byPeer = byPeer || r.spec.byPeer()
		}
		rows, err := d.Traffic.MinuteTraffic(ctx, kind, end.Add(-window), end, byPeer, "")
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		bySubject := map[string][]flowdata.TrafficRow{}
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
			from := end.Add(-r.spec.window())
			for _, subject := range slices.Sorted(maps.Keys(subjects)) {
				vals := r.spec.minuteValues(bySubject[subject], from, r.spec.minutes)
				failed = errors.Join(failed, d.apply(ctx, r, subject, vals, end, state, updates))
			}
		}
	}
	if len(updates) == 0 {
		return failed
	}
	return errors.Join(failed, d.State.SetNotificationState(ctx, updates))
}

// apply steps one Rule's state for a subject, given its per-minute values ending at end,
// and emits what that calls for. Changed state goes into updates.
func (d *ThresholdDetector) apply(ctx context.Context, r thresholdRule, subject string, vals []float64, end time.Time, state, updates map[string]string) error {
	n := r.spec.minutes
	ser := newSeries(r.spec, vals)
	key := thresholdStatePrefix(r.id) + subject
	prev := parseThresholdState(state[key])
	next, act := stepThreshold(prev, end, ser.over(n-1), r.cooldown)
	if act != actNone {
		label, ref := subjectLabel(ctx, d.Name, r.spec, subject)
		ev := Event{ID: fmt.Sprintf("thr:%s:%s:%d", r.id, subject, end.Unix()), Rule: r.id, Kind: KindThreshold, Subject: subject, Time: end,
			Data: ThresholdData{Subject: label, Device: ref, Host: hostOf(r.spec, subject), Headline: r.spec.headline(label, ser.value(n-1)),
				Rule: r.spec.sentence(label), Measured: r.spec.formatValue(ser.value(n - 1)), Limit: r.spec.amount,
				From: end.Add(-r.spec.window()), To: end}}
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
	return nil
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
	case kindWAN:
		return "The WAN", DeviceRef{}
	case flowdata.TrafficNetwork:
		return "The whole network", DeviceRef{}
	case flowdata.TrafficHost:
		return subject, DeviceRef{}
	}
	mac, err := flow.ParseMAC(subject)
	if err != nil || name == nil {
		return subject, DeviceRef{MAC: subject}
	}
	ref := name(ctx, mac)
	return ref.Label(), ref
}
