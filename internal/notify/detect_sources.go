package notify

import (
	"context"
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

// Check emits Data Source failing for a Source that has been failing for After, and
// Data Source recovered when it is OK again. A Source that was switched off or deleted
// while unhealthy is forgotten without a message. The state holds the failures that were
// reported and haven't ended.
func (d *SourcesDetector) Check(ctx context.Context, now time.Time) error {
	wait := d.After
	if wait == 0 {
		wait = DefaultSourceFailureWait
	}
	state, err := d.State.NotificationState(ctx, sourceStatePrefix)
	if err != nil {
		return err
	}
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
		case src.Enabled && h.State == datasource.StateFailing && now.Sub(h.Since) >= wait && word != "unhealthy":
			data.Error = h.Error
			reported, err := emitProblem(ctx, d.Emit, Event{ID: "source:" + src.ID + ":unhealthy:" + unixString(h.Since), Rule: string(TemplateSourceUnhealthy),
				Kind: KindSourceUnhealthy, Subject: src.ID, Time: now, Data: data, Diagnosis: h.Diagnosis})
			if err != nil {
				return err
			}
			if !reported {
				continue
			}
			if err := d.State.SetNotificationState(ctx, map[string]string{key: "unhealthy:" + unixString(h.Since)}); err != nil {
				return err
			}
		case word == "unhealthy" && src.Enabled && h.State == datasource.StateOK:
			data.Down = formatDuration(now.Sub(since))
			if err := d.Emit.Emit(ctx, Event{ID: "source:" + src.ID + ":recovered:" + unixString(since), Rule: string(TemplateSourceUnhealthy),
				Kind: KindSourceRecovered, Subject: src.ID, Time: now, Data: data}); err != nil {
				return err
			}
			set[key] = ""
		case word == "unhealthy" && (!src.Enabled || h.State == datasource.StateDisabled):
			set[key] = ""
		}
	}
	for key := range state {
		if !live[key[len(sourceStatePrefix):]] {
			set[key] = ""
		}
	}
	if len(set) == 0 {
		return nil
	}
	return d.State.SetNotificationState(ctx, set)
}
