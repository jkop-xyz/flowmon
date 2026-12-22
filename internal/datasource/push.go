package datasource

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
)

// QuietAfterKey is the setting the Manager adds to every Push kind: how long a Source may
// receive no line before it turns unhealthy.
const QuietAfterKey = "quiet_after"

// QuietNever is the QuietAfterKey value for senders that are quiet by nature.
const QuietNever = "never"

// DefaultQuietAfter is the QuietAfterKey default.
const DefaultQuietAfter = "30m"

// minQuietAfter is the shortest quiet time that can be set.
const minQuietAfter = time.Minute

// quietTick is how often the Manager looks at every running Push Source.
const quietTick = time.Second

// rateWindow is what "lines in the last minute" counts over.
const rateWindow = time.Minute

// infoOf is k's description with the settings the Manager adds for its kind of Source.
func infoOf(k Kind) KindInfo {
	info := k.Info()
	if info.Push {
		info.Fields = append(info.Fields[:len(info.Fields):len(info.Fields)], Field{
			Key: QuietAfterKey, Label: "Quiet after", Type: FieldText, Default: DefaultQuietAfter,
			Help: "How long without a line before this Source turns failing and the \"Data Source failing\" Rule fires: 30m, 2h, 1d. \"never\" for a sender that is quiet by nature. At least 1m."})
	}
	return info
}

// ParseQuietAfter reads a QuietAfterKey value: a duration such as "30m", "2h" or "1d", or
// "never", which is 0. Empty means the default.
func ParseQuietAfter(v string) (time.Duration, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "":
		v = DefaultQuietAfter
	case QuietNever:
		return 0, nil
	}
	days := strings.HasSuffix(v, "d")
	if days {
		v = strings.TrimSuffix(v, "d") + "h"
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("must be a time such as 30m, 2h or 1d, or never")
	}
	if days {
		d *= 24
	}
	if d < minQuietAfter {
		return 0, fmt.Errorf("must be at least 1m, or never")
	}
	return d, nil
}

// quietAfter reads the setting of a normalized Source; 0 is never.
func quietAfter(s Settings) time.Duration {
	d, _ := ParseQuietAfter(s[QuietAfterKey])
	return d
}

// pushState is what the Manager keeps for a running Push Source: when it last heard from
// the sender, and the lines of the last minute. Guarded by Manager.mu.
type pushState struct {
	quiet time.Duration // 0: never
	// since is when the run began; a Source that never received a line is quiet from then.
	since    time.Time
	lastLine time.Time
	// goneQuiet is set while the Source is unhealthy because it went quiet, as opposed to
	// any other failure, which a line must not hide.
	goneQuiet bool
	buckets   [60]bucket
	shown     int // the count in Health.Detail
}

type bucket struct {
	sec int64
	n   int
}

func newPushState(now time.Time, quiet time.Duration) *pushState {
	return &pushState{quiet: quiet, since: now, shown: -1}
}

// clearQuiet is called when a report other than Received changes the health: whatever
// it says, the Source is no longer failing for being quiet.
func (p *pushState) clearQuiet() {
	if p != nil {
		p.goneQuiet = false
	}
}

func (p *pushState) count(now time.Time) int {
	total, sec := 0, now.Unix()
	for _, b := range p.buckets {
		if b.n > 0 && sec-b.sec < int64(rateWindow/time.Second) && b.sec <= sec {
			total += b.n
		}
	}
	return total
}

func (p *pushState) detail(now time.Time) string {
	p.shown = p.count(now)
	if p.shown == 1 {
		return "1 line in the last minute"
	}
	return fmt.Sprintf("%d lines in the last minute", p.shown)
}

// received counts n lines at now. A Source that was quiet, or hasn't reported yet, is
// healthy; one that failed for another reason stays so.
func (p *pushState) received(h *Health, n int, now time.Time) {
	if p == nil {
		return
	}
	b := &p.buckets[now.Unix()%int64(len(p.buckets))]
	if b.sec != now.Unix() {
		*b = bucket{sec: now.Unix()}
	}
	b.n += n
	p.lastLine = now
	h.LastSuccess = &now
	if h.State == StateStarting || (h.State == StateFailing && p.goneQuiet) {
		h.State, h.Since, p.goneQuiet = StateOK, now, false
		h.Error, h.Diagnosis = "", nil
	}
	if h.State == StateOK {
		h.Detail = p.detail(now)
	}
}

// check ages the count and turns a Source that has been quiet for too long unhealthy.
func (p *pushState) check(h *Health, now time.Time) {
	switch h.State {
	case StateOK:
		if p.shown != p.count(now) {
			h.Detail = p.detail(now)
		}
	case StateFailing:
		if p.goneQuiet {
			h.Error, h.Diagnosis = p.quietError(now)
		}
		return
	case StateStarting:
	default:
		return
	}
	if p.quiet == 0 {
		return
	}
	last := p.lastLine
	if last.IsZero() {
		last = p.since
	}
	if now.Sub(last) >= p.quiet {
		h.State, h.Since, h.LastError, p.goneQuiet = StateFailing, now, &now, true
		h.Error, h.Diagnosis = p.quietError(now)
	}
}

// quiet is the error of a Source that has heard nothing, and its Diagnosis.
func (p *pushState) quietError(now time.Time) (string, *diagnosis.Diagnosis) {
	last := p.lastLine
	if last.IsZero() {
		last = p.since
	}
	min := int(now.Sub(last) / time.Minute)
	text := fmt.Sprintf("No lines for %d minutes", min)
	if min == 1 {
		text = "No lines for 1 minute"
	}
	return text, diagnosis.NoLinesFor(min, text)
}

// tickPush checks every running Push Source once a second, so that a sender that has
// stopped is noticed and "lines in the last minute" falls back to 0.
func (m *Manager) tickPush(ctx context.Context) {
	t := time.NewTicker(quietTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.checkPush()
		}
	}
}

func (m *Manager) checkPush() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for _, e := range m.entries {
		if e.run != nil && e.push != nil {
			e.push.check(&e.health, now)
		}
	}
}
