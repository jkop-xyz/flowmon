package notify

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// A detector watches one source of Events and reports each change it sees to an Emitter:
// a transition, such as Flows going quiet and then coming back, not the state they are in.
// What it last saw is kept in the Flow Store, so a restart doesn't repeat a message. A
// detector saves it after emitting, and gives each Event an id made from the transition,
// so a crash in between sends the Event once, not twice.

// Detector is checked every DetectInterval.
type Detector interface {
	Check(ctx context.Context, now time.Time) error
}

// DetectInterval is how often detectors are checked.
const DetectInterval = 30 * time.Second

// RunDetectors checks every detector, now and then every interval, until ctx ends.
func RunDetectors(ctx context.Context, logger *slog.Logger, interval time.Duration, now func() time.Time, ds ...Detector) {
	check := func() {
		start := time.Now()
		defer func() {
			logger.Debug("rule detectors checked", "detectors", len(ds), "took", time.Since(start).String())
		}()
		for _, d := range ds {
			if err := d.Check(ctx, now()); err != nil && ctx.Err() == nil {
				logger.Error("a notification detector failed", "detector", fmt.Sprintf("%T", d), "err", err)
			}
		}
	}
	check()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			check()
		}
	}
}

// StateStore keeps what detectors last saw. *flowstore.Store implements it.
type StateStore interface {
	NotificationState(ctx context.Context, prefix string) (map[string]string, error)
	SetNotificationState(ctx context.Context, values map[string]string) error
}

const timeFormat = "2006-01-02 15:04 UTC"

func formatTime(t time.Time) string { return t.UTC().Format(timeFormat) }

// formatDuration says how long in the two largest units that matter: "3 minutes", "2 hours".
func formatDuration(d time.Duration) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return strconv.Itoa(n) + " " + unit + "s"
	}
	switch {
	case d < time.Minute:
		return plural(max(int(d.Seconds()), 1), "second")
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute")
	case d < 48*time.Hour:
		h := int(d.Hours())
		if m := int(d.Minutes()) % 60; m != 0 && d < 6*time.Hour {
			return plural(h, "hour") + " " + plural(m, "minute")
		}
		return plural(h, "hour")
	}
	return plural(int(d.Hours()/24), "day")
}

func unixString(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

func parseUnix(s string) (time.Time, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(n, 0).UTC(), true
}

// stateValue splits "<word>:<unix>" into its parts.
func stateValue(v string) (word string, at time.Time) {
	word, rest, _ := strings.Cut(v, ":")
	at, _ = parseUnix(rest)
	return word, at
}
