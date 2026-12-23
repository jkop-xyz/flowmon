package notify

import (
	"context"
	"time"

	"github.com/jkop-xyz/flowmon/internal/collector"
)

// FlowsDetector reports Flows stopping and resuming: approved Exporters exist but no
// Flows arrived for WarnAfter, which is the "no Flows" banner's condition.
type FlowsDetector struct {
	State StateStore
	Emit  RuleEmitter
	// Status is the collector's status with Exporter approvals merged in.
	Status    func() collector.Status
	WarnAfter time.Duration
}

const flowsStateKey = "flows"

// flowsEventID is the id of the Event that Flows stopped, or resumed after they had last
// arrived at since.
func flowsEventID(kind, since string) string { return "flows:" + kind + ":" + since }

// Check emits Flows stopped when they go quiet and Flows resumed when one arrives again.
// Its state is a stop that was reported and hasn't ended.
func (d *FlowsDetector) Check(ctx context.Context, now time.Time) error {
	state, err := reportedState(ctx, d.State, flowsStateKey, now, func(_, kind, since string) string { return flowsEventID(kind, since) })
	if err != nil {
		return err
	}
	st := d.Status()
	since, quiet := st.Quiet(now, d.WarnAfter)
	word, stoppedSince := stateValue(state[flowsStateKey])
	switch {
	case quiet && word != KindFlowsStopped:
		ev := Event{ID: flowsEventID(KindFlowsStopped, unixString(since)), Rule: string(TemplateFlowsStopped), Kind: KindFlowsStopped, Subject: CollectionSubject, Time: now,
			Data: FlowsStoppedData{Quiet: formatDuration(now.Sub(since)), From: st.LastAcceptedFrom}}
		if st.LastAccepted != nil {
			data := ev.Data.(FlowsStoppedData)
			data.Last = formatTime(*st.LastAccepted)
			ev.Data = data
		}
		if reported, err := emitProblem(ctx, d.Emit, ev); err != nil || !reported {
			return err
		}
		return d.State.SetNotificationState(ctx, map[string]string{flowsStateKey: KindFlowsStopped + ":" + unixString(since)})
	case word == KindFlowsStopped && st.LastAccepted != nil && st.LastAccepted.Truncate(time.Second).After(stoppedSince):
		ev := Event{ID: flowsEventID(KindFlowsResumed, unixString(stoppedSince)), Rule: string(TemplateFlowsStopped), Kind: KindFlowsResumed, Subject: CollectionSubject, Time: now,
			Data: FlowsResumedData{Exporter: st.LastAcceptedFrom, Gap: formatDuration(st.LastAccepted.Sub(stoppedSince))}}
		if err := d.Emit.Emit(ctx, ev); err != nil {
			return err
		}
		return d.State.SetNotificationState(ctx, map[string]string{flowsStateKey: ""})
	case word == KindFlowsStopped && !quiet && approvedExporters(st) == 0:
		// Every Exporter was removed or ignored: there is nothing left to resume.
		return d.State.SetNotificationState(ctx, map[string]string{flowsStateKey: ""})
	}
	return nil
}

func approvedExporters(st collector.Status) int {
	n := 0
	for _, e := range st.Exporters {
		if e.Approval == "approved" {
			n++
		}
	}
	return n
}
