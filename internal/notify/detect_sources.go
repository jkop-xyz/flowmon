package notify

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/datasource"
)

// SourcesDetector reports a Data Source that keeps failing and, later, is healthy again.
type SourcesDetector struct {
	State StateStore
	Emit  RuleEmitter
	// Sources lists the Data Sources with their health.
	Sources func() []datasource.Status
	// KindTitle names a kind for people ("adguard" is "AdGuard Home").
	KindTitle func(kind string) string
	// After is how long a Source has to fail before it is reported, so one failed poll
	// isn't. Zero uses DefaultSourceFailureWait.
	After time.Duration
}

// DefaultSourceFailureWait is how long a Data Source fails before it is reported.
const DefaultSourceFailureWait = 2 * time.Minute

const sourceStatePrefix = "source:"

// sourceEventID is the id of the Event that a Source is unhealthy, or recovered, from the
// failure that began at since.
func sourceEventID(id, kind, since string) string { return "source:" + id + ":" + kind + ":" + since }

// Check emits Data Source failing for a Source that has been failing for After, and
// Data Source recovered when it is OK again. A Source that was switched off or deleted
// while unhealthy is forgotten without a message. The state holds the failures that were
// reported and haven't ended.
func (d *SourcesDetector) Check(ctx context.Context, now time.Time) error {
	wait := d.After
	if wait == 0 {
		wait = DefaultSourceFailureWait
	}
	state, err := reportedState(ctx, d.State, sourceStatePrefix, now, func(key, kind, since string) string {
		return sourceEventID(strings.TrimPrefix(key, sourceStatePrefix), kind, since)
	})
	if err != nil {
		return err
	}
	var failed error
	live := map[string]bool{}
	set := map[string]string{}
	for _, src := range d.Sources() {
		live[src.ID] = true
		key := sourceStatePrefix + src.ID
		word, since := stateValue(state[key])
		h := src.Health
		title := d.KindTitle(src.Kind)
		data := SourceData{Name: src.Name, Kind: title, KindID: src.Kind}
		switch {
		case src.Enabled && h.State == datasource.StateFailing && now.Sub(h.Since) >= wait && word != KindSourceUnhealthy:
			data.Error = h.Error
			reported, err := emitProblem(ctx, d.Emit, Event{ID: sourceEventID(src.ID, KindSourceUnhealthy, unixString(h.Since)), Rule: string(TemplateSourceUnhealthy),
				Kind: KindSourceUnhealthy, Subject: src.ID, Time: now, Data: data, Diagnosis: h.Diagnosis})
			if err != nil {
				failed = errors.Join(failed, err)
				continue // the next check tries it again
			}
			if !reported {
				continue
			}
			if err := d.State.SetNotificationState(ctx, map[string]string{key: KindSourceUnhealthy + ":" + unixString(h.Since)}); err != nil {
				return err
			}
		case word == KindSourceUnhealthy && src.Enabled && h.State == datasource.StateOK:
			data.Down = formatDuration(now.Sub(since))
			if err := d.Emit.Emit(ctx, Event{ID: sourceEventID(src.ID, KindSourceRecovered, unixString(since)), Rule: string(TemplateSourceUnhealthy),
				Kind: KindSourceRecovered, Subject: src.ID, Time: now, Data: data}); err != nil {
				failed = errors.Join(failed, err)
				continue
			}
			set[key] = ""
		case word == KindSourceUnhealthy && (!src.Enabled || h.State == datasource.StateDisabled):
			set[key] = ""
		}
	}
	for key := range state {
		if !live[key[len(sourceStatePrefix):]] {
			set[key] = ""
		}
	}
	if len(set) == 0 {
		return failed
	}
	return errors.Join(failed, d.State.SetNotificationState(ctx, set))
}
