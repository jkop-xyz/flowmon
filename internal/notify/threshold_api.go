package notify

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// TemplateView is a Rule Template a user can make Rules from, as the API describes it.
type TemplateView struct {
	ID       TemplateID `json:"id"`
	Name     string     `json:"name"`
	Sentence string     `json:"sentence"`
	Params   []Field    `json:"params"`
}

// UserTemplates returns the Rule Templates a user can make Rules from. Without logs, the
// ones that read logs are left out.
func UserTemplates(logs bool) []TemplateView {
	var out []TemplateView
	for _, t := range templates {
		if !t.Builtin && (logs || !IsLogTemplate(t.ID)) {
			out = append(out, TemplateView{t.ID, t.Name, t.Sentence, t.Params})
		}
	}
	return out
}

// RuleCreate is a new Rule made from a Rule Template.
type RuleCreate struct {
	Template        TemplateID        `json:"template"`
	Params          map[string]string `json:"params"`
	Recipients      []string          `json:"recipients"`
	CooldownSeconds *int              `json:"cooldownSeconds"`
	Enabled         *bool             `json:"enabled"`
}

// ruleParams checks the parameters of a Rule made from a Rule Template and returns what to
// store: defaults filled in, fields that don't apply dropped.
func ruleParams(id TemplateID, params map[string]string) (map[string]string, error) {
	switch {
	case isThresholdTemplate(id):
		_, prepared, err := parseThreshold(id, params)
		return prepared, err
	case IsLogTemplate(id):
		_, prepared, err := parseLog(id, params)
		return prepared, err
	}
	return nil, invalid("template", "there is no Rule Template %q you can make Rules from", id)
}

func paramsOf(r flowstore.NotificationRule) map[string]string {
	out := map[string]string{}
	_ = json.Unmarshal([]byte(r.Params), &out)
	return out
}

func (e *Engine) recipientsJSON(ctx context.Context, ids []string) (string, error) {
	return recipientsJSON(ctx, e.store, e.channels, ids)
}

// recipientsJSON checks Recipients of a Rule or Report, Channels by id and users as
// "user:<id>", and returns what to store. A personal Channel can't be named: it is its
// owner's, reached by naming the owner.
func recipientsJSON(ctx context.Context, store userReader, channels Channels, ids []string) (string, error) {
	exists := map[string]bool{}
	for _, c := range shared(channels.List()) {
		exists[c.ID] = true
	}
	book, err := loadUserBook(ctx, store)
	if err != nil {
		return "", err
	}
	out := []string{}
	for _, id := range ids {
		if uid, isUser := userID(id); isUser {
			if !book.has(uid) {
				return "", invalid("recipients", "there is no user %q", uid)
			}
		} else if !exists[id] {
			return "", invalid("recipients", "there is no channel %q", id)
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	b, _ := json.Marshal(out)
	return string(b), nil
}

func cooldownOf(seconds int) (time.Duration, error) {
	d := time.Duration(seconds) * time.Second
	if d < 0 || d > MaxCooldown {
		return 0, invalid("cooldownSeconds", "the cooldown is between 0 and %d days", int(MaxCooldown/(24*time.Hour)))
	}
	return d, nil
}

// subjectName is how a Rule's sentence names its subject: a Device's label, else "" for
// the generic words.
func (e *Engine) subjectName(ctx context.Context, s thresholdSpec) string {
	if s.subject != "device" {
		return ""
	}
	label, _ := subjectLabel(ctx, e.name, s, s.only)
	return label
}

// resetThresholdState forgets what a threshold Rule remembered about its subjects.
func (e *Engine) resetThresholdState(ctx context.Context, id string) error {
	state, err := e.store.NotificationState(ctx, thresholdStatePrefix(id))
	if err != nil || len(state) == 0 {
		return err
	}
	cleared := map[string]string{}
	for k := range state {
		cleared[k] = ""
	}
	return e.store.SetNotificationState(ctx, cleared)
}

// CreateRule makes a Rule from a Rule Template.
func (e *Engine) CreateRule(ctx context.Context, c RuleCreate) (RuleView, error) {
	if t, ok := templateByID(c.Template); ok && t.Builtin {
		return RuleView{}, invalid("template", "%s is a built-in Rule; change it in the list", t.Name)
	}
	prepared, err := ruleParams(c.Template, c.Params)
	if err != nil {
		return RuleView{}, err
	}
	recipients, err := e.recipientsJSON(ctx, c.Recipients)
	if err != nil {
		return RuleView{}, err
	}
	cooldown := DefaultCooldown
	if c.CooldownSeconds != nil {
		if cooldown, err = cooldownOf(*c.CooldownSeconds); err != nil {
			return RuleView{}, err
		}
	}
	stored, err := e.store.NotificationRules(ctx)
	if err != nil {
		return RuleView{}, err
	}
	if n := len(stored); n >= MaxUserRules+len(templates) {
		return RuleView{}, invalid("", "there are %d Rules already; delete one first", MaxUserRules)
	}
	params, _ := json.Marshal(prepared)
	now := e.now().UTC()
	r := flowstore.NotificationRule{ID: newID(), Template: string(c.Template), Params: string(params), Recipients: recipients, Cooldown: cooldown,
		Enabled: c.Enabled == nil || *c.Enabled, Created: now, Updated: now}
	if _, err := e.store.AddNotificationRule(ctx, r); err != nil {
		return RuleView{}, err
	}
	e.logger.Info("notification rule created", "rule", r.ID, "template", r.Template)
	return e.ruleView(ctx, r.ID)
}

// RuleTemplate returns the Rule Template of a Rule, or ErrNoRule.
func (e *Engine) RuleTemplate(ctx context.Context, id string) (TemplateID, error) {
	r, ok, err := e.rule(ctx, id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrNoRule
	}
	return TemplateID(r.Template), nil
}

// DeleteRule removes a Rule that isn't built in. Its Events stay in the log.
func (e *Engine) DeleteRule(ctx context.Context, id string) error {
	r, ok, err := e.rule(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoRule
	}
	if r.Builtin {
		return invalid("", "a built-in Rule can't be deleted; switch it off instead")
	}
	deleted, err := e.store.DeleteNotificationRule(ctx, id, thresholdStatePrefix(id))
	if err != nil {
		return err
	}
	if !deleted {
		return ErrNoRule
	}
	e.logger.Info("notification rule deleted", "rule", id)
	return nil
}

func (e *Engine) ruleView(ctx context.Context, id string) (RuleView, error) {
	views, err := e.Rules(ctx)
	if err != nil {
		return RuleView{}, err
	}
	for _, v := range views {
		if v.ID == id {
			return v, nil
		}
	}
	return RuleView{}, ErrNoRule
}

// PreviewRange is how far back a preview looks.
const PreviewRange = 7 * 24 * time.Hour

// PreviewInput is a Rule to try on the last PreviewRange of traffic.
type PreviewInput struct {
	Template        TemplateID        `json:"template"`
	Params          map[string]string `json:"params"`
	CooldownSeconds *int              `json:"cooldownSeconds"`
}

// PreviewFire is one time the Rule would have fired.
type PreviewFire struct {
	Time    time.Time `json:"time"`
	Subject string    `json:"subject"`
	// Measured is what it measured, such as "2.4 GB".
	Measured string `json:"measured"`
	// Held says the cooldown would have held the message back.
	Held bool `json:"held,omitempty"`
}

// Preview is what a Rule would have done over the last PreviewRange.
type Preview struct {
	Sentence string    `json:"sentence"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	// Sent is how often it would have sent a message, Held how often the cooldown
	// would have held one back.
	Sent int `json:"sent"`
	Held int `json:"held"`
	// DataSince is when the Rollups start, nil when there are none in the range, so a
	// quiet result can be told from no data.
	DataSince *time.Time `json:"dataSince"`
	// Fires is the latest of them, newest first.
	Fires []PreviewFire `json:"fires"`
}

const maxPreviewFires = 20

// ErrNoPreview says previews are not available.
var ErrNoPreview = errors.New("previews are not available")

// PreviewRule runs a Rule over the last PreviewRange of minute Rollups, as the detector
// would have, and counts how often it would have fired.
func (e *Engine) PreviewRule(ctx context.Context, in PreviewInput) (Preview, error) {
	if IsLogTemplate(in.Template) {
		return e.previewLogs(ctx, in)
	}
	spec, _, err := parseThreshold(in.Template, in.Params)
	if err != nil {
		return Preview{}, err
	}
	if e.traffic == nil && spec.kind() != kindWAN {
		return Preview{}, ErrNoPreview
	}
	cooldown := DefaultCooldown
	if in.CooldownSeconds != nil {
		if cooldown, err = cooldownOf(*in.CooldownSeconds); err != nil {
			return Preview{}, err
		}
	}
	var wm time.Duration
	if e.watermark != nil {
		wm = e.watermark()
	}
	to := e.now().Add(-wm).UTC().Truncate(time.Minute)
	from := to.Add(-PreviewRange)
	win := spec.window()
	begin := from.Add(-win)
	n := int(to.Sub(begin) / time.Minute)
	out := Preview{Sentence: spec.sentence(e.subjectName(ctx, spec)), From: from, To: to, Fires: []PreviewFire{}}
	series := map[string][]float64{}
	if spec.kind() == kindWAN {
		vals, problem, err := wanValues(ctx, e.wan, spec, begin, n)
		if err != nil {
			return Preview{}, err
		}
		if problem != "" {
			return Preview{}, invalid("", "%s", problem)
		}
		series["wan"] = vals
		for i, v := range vals {
			if v > 0 {
				t := begin.Add(time.Duration(i) * time.Minute)
				out.DataSince = &t
				break
			}
		}
	} else {
		rows, err := e.traffic.MinuteTraffic(ctx, spec.kind(), begin, to, spec.byPeer(), spec.only)
		if err != nil {
			return Preview{}, err
		}
		bySubject := map[string][]flowdata.TrafficRow{}
		for _, r := range rows {
			bySubject[r.Subject] = append(bySubject[r.Subject], r)
			if out.DataSince == nil || r.Bucket.Before(*out.DataSince) {
				t := r.Bucket
				out.DataSince = &t
			}
		}
		for subject, rs := range bySubject {
			series[subject] = spec.minuteValues(rs, begin, n)
		}
	}
	fires := previewFires(spec, series, begin, n, cooldown, spec.formatValue)
	out.fill(fires, func(subject string) string { l, _ := subjectLabel(ctx, e.name, spec, subject); return l })
	return out, nil
}

// previewFires steps a Rule over each subject's per-minute values, which start at begin and
// cover n minutes, the way the detector does, and returns every time it would have fired.
func previewFires(spec thresholdSpec, series map[string][]float64, begin time.Time, n int, cooldown time.Duration, format func(float64) string) []PreviewFire {
	var fires []PreviewFire
	for subject, vals := range series {
		ser := newSeries(spec, vals)
		var st thresholdState
		for i := spec.minutes - 1; i < n; i++ {
			var act thresholdAction
			at := begin.Add(time.Duration(i+1) * time.Minute)
			if st, act = stepThreshold(st, at, ser.over(i), cooldown); act == actFire || act == actRepeat {
				fires = append(fires, PreviewFire{Time: at, Subject: subject, Measured: format(ser.value(i)), Held: act == actRepeat})
			}
		}
	}
	return fires
}

// fill sets what the Preview reports of fires: how many were sent and held back, and the
// latest ones, with their subjects named by label.
func (p *Preview) fill(fires []PreviewFire, label func(subject string) string) {
	slices.SortFunc(fires, func(a, b PreviewFire) int {
		if c := b.Time.Compare(a.Time); c != 0 {
			return c
		}
		return strings.Compare(a.Subject, b.Subject)
	})
	for _, f := range fires {
		if f.Held {
			p.Held++
		} else {
			p.Sent++
		}
	}
	for i := range min(len(fires), maxPreviewFires) {
		f := fires[i]
		f.Subject = label(f.Subject)
		p.Fires = append(p.Fires, f)
	}
}
