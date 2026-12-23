package notify

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// KindView is an Event kind of a Rule, as the UI shows it.
type KindView struct {
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Recovery bool   `json:"recovery,omitempty"`
	// Title and Body are the built-in Message Template; Override is the Rule's own, "" for
	// a part it doesn't change.
	Title    string          `json:"title"`
	Body     string          `json:"body"`
	Override MessageOverride `json:"override"`
	// Placeholders are what the template can use, with an example each.
	Placeholders []Placeholder `json:"placeholders"`
}

// RuleView is a Rule as the API describes it.
type RuleView struct {
	ID       string     `json:"id"`
	Template TemplateID `json:"template"`
	Name     string     `json:"name"`
	// Sentence says what the Rule does, in words.
	Sentence string     `json:"sentence"`
	Kinds    []KindView `json:"kinds"`
	Params   []Field    `json:"params"`
	Builtin  bool       `json:"builtin"`
	Enabled  bool       `json:"enabled"`
	// Recipients are the Channels it sends to, as ids, and the users, as "user:<id>"; ones
	// that were deleted are left out.
	Recipients      []string `json:"recipients"`
	CooldownSeconds int      `json:"cooldownSeconds"`
	// Batches says Events of the Rule about one subject within ten minutes go out as one message.
	Batches bool `json:"batches"`
	// Values are the parameters of a Rule made from a Rule Template; the fields are the template's Params.
	Values map[string]string `json:"values,omitempty"`
	// Problem says why the Rule can't measure anything now, such as no WAN Interface.
	Problem string `json:"problem,omitempty"`
	// LastFired is when the Rule last started a message; nil if it never did.
	LastFired *time.Time `json:"lastFired"`
	// LastSendFailed says a delivery of the Rule's latest message failed.
	LastSendFailed bool `json:"lastSendFailed,omitempty"`
}

// bypassProblem says that the DNS bypass Rule reports nothing while the addresses of sources
// are unknown; "" for none.
func bypassProblem(sources []string) string {
	if len(sources) == 0 {
		return ""
	}
	quoted := make([]string, len(sources))
	for i, name := range sources {
		quoted[i] = `"` + name + `"`
	}
	if len(quoted) == 1 {
		return "The address of the AdGuard Home source " + quoted[0] + " hasn't been found yet, so bypasses aren't reported until it is. " +
			"Correct the source's address, or switch the source off if the server is gone."
	}
	return "The addresses of the AdGuard Home sources " + strings.Join(quoted, ", ") + " haven't been found yet, so bypasses aren't reported until they are. " +
		"Correct the sources' addresses, or switch off those whose server is gone."
}

// RuleUpdate is what a user changes of a Rule. Nil fields stay as they are.
type RuleUpdate struct {
	Enabled         *bool     `json:"enabled"`
	Recipients      *[]string `json:"recipients"`
	CooldownSeconds *int      `json:"cooldownSeconds"`
	// Messages replaces the Rule's own titles and bodies, by Event kind. A kind left out,
	// or with both parts empty, uses the built-in message.
	Messages *map[string]MessageOverride `json:"messages"`
	// Params replaces the parameters of a Rule that isn't built in.
	Params *map[string]string `json:"params"`
}

// MaxCooldown is the longest cooldown a Rule can have.
const MaxCooldown = 30 * 24 * time.Hour

// Rules returns the Rules, in the order of their Rule Templates, then oldest first.
func (e *Engine) Rules(ctx context.Context) ([]RuleView, error) {
	stored, err := e.store.NotificationRules(ctx)
	if err != nil {
		return nil, err
	}
	exists := map[string]bool{}
	for _, c := range shared(e.channels.List()) {
		exists[c.ID] = true
	}
	book, err := loadUserBook(ctx, e.store)
	if err != nil {
		return nil, err
	}
	last, err := e.store.LastNotificationMessages(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RuleView, 0, len(stored))
	for _, r := range stored {
		t, ok := templateByID(TemplateID(r.Template))
		if !ok {
			continue
		}
		v := RuleView{ID: r.ID, Template: t.ID, Name: t.Name, Sentence: t.Sentence, Params: t.Params, Builtin: r.Builtin, Enabled: r.Enabled,
			Recipients: []string{}, CooldownSeconds: int(r.Cooldown / time.Second), Batches: t.Batch, Kinds: []KindView{}}
		if v.Params == nil {
			v.Params = []Field{}
		}
		for _, k := range t.Kinds {
			v.Kinds = append(v.Kinds, KindView{Kind: k.Kind, Label: k.Label, Recovery: k.Recovery, Title: k.Message.Title, Body: k.Message.Body,
				Override: overridesOf(r)[k.Kind], Placeholders: placeholders(k.Sample)})
		}
		if m, ok := last[r.ID]; ok {
			v.LastFired, v.LastSendFailed = &m.At, m.Failed
		}
		switch {
		case t.ID == TemplateDNSBypass && e.heldBy != nil:
			v.Problem = bypassProblem(e.heldBy())
		case isThresholdTemplate(t.ID):
			v.Values = paramsOf(r)
			if spec, _, err := parseThreshold(t.ID, v.Values); err == nil {
				v.Sentence = spec.sentence(e.subjectName(ctx, spec))
				if spec.kind() == kindWAN {
					_, v.Problem, _ = wanValues(ctx, e.wan, spec, e.now().UTC().Truncate(time.Minute).Add(-time.Minute), 1)
				}
			}
		case IsLogTemplate(t.ID):
			v.Values = paramsOf(r)
			if spec, prepared, err := parseLog(t.ID, v.Values); err == nil {
				v.Sentence, v.Values = spec.sentence(e.sourceName), prepared
			}
		}
		var ids []string
		_ = json.Unmarshal([]byte(r.Recipients), &ids)
		for _, id := range ids {
			if uid, isUser := userID(id); isUser {
				exists[id] = book.has(uid)
			}
			if exists[id] {
				v.Recipients = append(v.Recipients, id)
			}
		}
		out = append(out, v)
	}
	order := func(r RuleView) int {
		return slices.IndexFunc(templates, func(t RuleTemplate) bool { return t.ID == r.Template })
	}
	slices.SortStableFunc(out, func(a, b RuleView) int { return order(a) - order(b) })
	return out, nil
}

// UpdateRule changes a Rule's on/off switch, Recipients or cooldown.
func (e *Engine) UpdateRule(ctx context.Context, id string, u RuleUpdate) (RuleView, error) {
	stored, err := e.store.NotificationRules(ctx)
	if err != nil {
		return RuleView{}, err
	}
	i := slices.IndexFunc(stored, func(r flowstore.NotificationRule) bool { return r.ID == id })
	if i < 0 {
		return RuleView{}, ErrNoRule
	}
	r := stored[i]
	if u.Enabled != nil {
		r.Enabled = *u.Enabled
	}
	if u.Recipients != nil {
		if r.Recipients, err = e.recipientsJSON(ctx, *u.Recipients); err != nil {
			return RuleView{}, err
		}
	}
	if u.CooldownSeconds != nil {
		if r.Cooldown, err = cooldownOf(*u.CooldownSeconds); err != nil {
			return RuleView{}, err
		}
	}
	if u.Messages != nil {
		t, _ := templateByID(TemplateID(r.Template))
		if r.Messages, err = e.messagesJSON(t, *u.Messages); err != nil {
			return RuleView{}, err
		}
	}
	if u.Params != nil {
		prepared, err := ruleParams(TemplateID(r.Template), *u.Params)
		if err != nil {
			return RuleView{}, err
		}
		b, _ := json.Marshal(prepared)
		if string(b) != r.Params {
			r.Params = string(b)
			// What it remembered was about the old limit.
			if err := e.resetThresholdState(ctx, r.ID); err != nil {
				return RuleView{}, err
			}
		}
	}
	r.Updated = e.now().UTC()
	if err := e.store.UpdateNotificationRule(ctx, r); err != nil {
		return RuleView{}, err
	}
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

// messagesJSON checks each override against its kind's sample and returns what to store.
func (e *Engine) messagesJSON(t RuleTemplate, in map[string]MessageOverride) (string, error) {
	out := map[string]MessageOverride{}
	for name, o := range in {
		k, ok := t.kind(name)
		if !ok {
			return "", invalid("messages", "%s has no message called %q", t.Name, name)
		}
		o = MessageOverride{Title: strings.TrimSpace(o.Title), Body: strings.TrimSpace(o.Body)}
		if o.empty() {
			continue
		}
		if err := k.validate(o, e.funcs("/")); err != nil {
			var inv *InvalidError
			if errors.As(err, &inv) {
				inv.Field = name + "." + inv.Field
			}
			return "", err
		}
		out[name] = o
	}
	b, _ := json.Marshal(out)
	return string(b), nil
}

// MessagePreviewInput is a Message Template the user is editing.
type MessagePreviewInput struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// MessagePreview is a template filled in. Source says which data it was filled in from:
// "event" for the Rule's latest Event of the kind, "sample" for the example.
type MessagePreview struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	Source string `json:"source"`
	// Error is why the template can't be used, with its line; Field says which part.
	Error string `json:"error,omitempty"`
	Field string `json:"field,omitempty"`
}

// PreviewMessage fills in the template being edited from the Rule's latest Event of the
// kind, or from the kind's example when there is none.
func (e *Engine) PreviewMessage(ctx context.Context, ruleID string, in MessagePreviewInput) (MessagePreview, error) {
	rule, ok, err := e.rule(ctx, ruleID)
	if err != nil {
		return MessagePreview{}, err
	}
	if !ok {
		return MessagePreview{}, ErrNoRule
	}
	t, _ := templateByID(TemplateID(rule.Template))
	k, ok := t.kind(in.Kind)
	if !ok {
		return MessagePreview{}, invalid("kind", "%s has no message called %q", t.Name, in.Kind)
	}
	data, source := k.Sample, "sample"
	subject := ""
	if logged, _, err := e.store.NotificationEvents(ctx, flowstore.NotificationEventQuery{Rule: rule.ID, Kind: k.Kind, Limit: 1}); err == nil && len(logged) > 0 {
		v := reflect.New(reflect.TypeOf(k.Sample))
		if json.Unmarshal([]byte(logged[0].Payload), v.Interface()) == nil {
			data, source, subject = v.Elem().Interface(), "event", logged[0].Subject
		}
	}
	page := linkPath(Event{Kind: k.Kind, Subject: subject, Time: e.now(), Data: data})
	o := MessageOverride{Title: strings.TrimSpace(in.Title), Body: strings.TrimSpace(in.Body)}
	p := MessagePreview{Source: source}
	if err := k.validate(o, e.funcs(page)); err != nil {
		p.Error = err.Error()
		var inv *InvalidError
		if errors.As(err, &inv) {
			p.Error, p.Field = inv.Msg, inv.Field
		}
	}
	// Show what it does on this data even when the example passed, and the built-in text
	// for a part that fails or is empty.
	p.Title, p.Body, _ = k.Message.with(o).renderWith(e.funcs(page), data)
	if p.Error != "" || p.Title == "" || p.Body == "" {
		bt, bb, _ := k.Message.render(data)
		if p.Title == "" || p.Error != "" {
			p.Title = bt
		}
		if p.Body == "" || p.Error != "" {
			p.Body = bb
		}
	}
	p.Body = unescaped(p.Body)
	return p, nil
}

// DeliveryView is what became of an Event for one Channel.
type DeliveryView struct {
	Channel     string `json:"channel"`
	ChannelName string `json:"channelName"`
	// State is pending, sent, failed or suppressed.
	State    string     `json:"state"`
	Attempts int        `json:"attempts"`
	Next     *time.Time `json:"next,omitempty"`
	SentAt   *time.Time `json:"sentAt,omitempty"`
	Error    string     `json:"error,omitempty"`
	// Diagnosis is Error classified when it happened; one stored before diagnoses were is
	// classified from its text.
	Diagnosis *diagnosis.Diagnosis `json:"diagnosis,omitempty"`
	Reason    string               `json:"reason,omitempty"`
	// Batched says the message was sent with another Event's, which has the id Batch.
	Batch string `json:"batch,omitempty"`
	// User is the id of the user the message was for, when a user was named; the Channel
	// name then reads "alice via ntfy", so a personal Channel's own name stays private.
	User string `json:"user,omitempty"`
}

// EventView is a logged Event as the API describes it.
type EventView struct {
	ID        string    `json:"id"`
	Time      time.Time `json:"time"`
	Rule      string    `json:"rule"`
	RuleName  string    `json:"ruleName"`
	Kind      string    `json:"kind"`
	KindLabel string    `json:"kindLabel"`
	Subject   string    `json:"subject"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	// Link is the page of what caused it, from the Flowmon root; absent when it has none.
	Link *EventLink `json:"link,omitempty"`
	// MoreLinks are further pages for readers who may open them, such as the Log lines from
	// a Device around this time, or System logs around this time for an Admin. The stored message link is only Link.
	MoreLinks []EventLink `json:"moreLinks,omitempty"`
	// Note says how the message was written when that isn't the usual way, such as that the
	// Rule's own Message Template failed.
	Note string `json:"note,omitempty"`
	// Diagnosis is the error the Event reports, as it was classified when it happened: a
	// Data Source failing Event's. Absent for an Event that reports none, or one logged
	// before diagnoses were kept.
	Diagnosis *diagnosis.Diagnosis `json:"diagnosis,omitempty"`
	// Servers are the DNS servers a bypass Event names, and Ongoing says that its bypass was
	// reported before and goes on. Absent for other kinds.
	Servers    []string       `json:"servers,omitempty"`
	Ongoing    bool           `json:"ongoing,omitempty"`
	Deliveries []DeliveryView `json:"deliveries"`
}

// EventPage is a page of the log.
type EventPage struct {
	Events []EventView `json:"events"`
	Total  int         `json:"total"`
}

// EventQuery filters the log; see flowstore.NotificationEventQuery.
type EventQuery = flowstore.NotificationEventQuery

// Events returns the log, newest first.
func (e *Engine) Events(ctx context.Context, q EventQuery, who LinkAccess) (EventPage, error) {
	logged, total, err := e.store.NotificationEvents(ctx, q)
	if err != nil {
		return EventPage{}, err
	}
	chans := channelMap(e.channels.List())
	book, err := loadUserBook(ctx, e.store)
	if err != nil {
		return EventPage{}, err
	}
	label, err := e.labeller(ctx)
	if err != nil {
		return EventPage{}, err
	}
	page := EventPage{Events: make([]EventView, 0, len(logged)), Total: total}
	for _, l := range logged {
		v := EventView{ID: l.ID, Time: l.At, Rule: l.Rule, Kind: l.Kind, Subject: l.Subject,
			Title: l.Title, Body: unescaped(l.Body), Note: l.Note, Deliveries: []DeliveryView{}}
		v.RuleName, v.KindLabel = label(l.Rule, l.Kind)
		path := pathOfLink(l.Link)
		if path != "" {
			v.Link = &EventLink{Label: linkLabel(l.Kind, path), Path: path}
		}
		v.MoreLinks = moreLinks(l.Kind, l.At, path, who)
		if l.Diagnosis != "" {
			var reported struct{ Error string }
			_ = json.Unmarshal([]byte(l.Payload), &reported)
			v.Diagnosis = diagnosis.Load(l.Diagnosis, reported.Error)
		}
		if l.Kind == KindDNSBypass {
			b := bypassOf(l)
			v.Servers, v.Ongoing = b.Servers, b.Ongoing
		}
		for _, d := range l.Deliveries {
			dv := DeliveryView{Channel: d.Channel, ChannelName: chans[d.Channel].Name, State: d.State, Attempts: d.Attempts, Error: d.Error,
				Diagnosis: diagnosis.Load(d.Diagnosis, d.Error), Reason: d.Reason, User: d.User}
			if d.User != "" {
				dv.ChannelName = book.label(d.User, chans[d.Channel])
			} else if dv.ChannelName == "" {
				dv.ChannelName = "Deleted channel"
			}
			if !d.Next.IsZero() && d.State == flowstore.DeliveryPending {
				t := d.Next
				dv.Next = &t
			}
			if !d.SentAt.IsZero() {
				t := d.SentAt
				dv.SentAt = &t
			}
			if d.Batch != d.Event {
				dv.Batch = d.Batch
			}
			v.Deliveries = append(v.Deliveries, dv)
		}
		slices.SortFunc(v.Deliveries, func(a, b DeliveryView) int {
			if c := strings.Compare(a.ChannelName, b.ChannelName); c != 0 {
				return c
			}
			return strings.Compare(a.Channel, b.Channel)
		})
		page.Events = append(page.Events, v)
	}
	return page, nil
}

// bypassOf is the data of a logged bypass Event. One logged by Flowmon 2.8.0 or before names
// one server.
func bypassOf(l flowstore.LoggedEvent) DNSBypassData {
	var d DNSBypassData
	_ = json.Unmarshal([]byte(l.Payload), &d)
	if len(d.Servers) == 0 && d.Server != "" {
		d.Servers = []string{d.Server}
	}
	return d
}

// labeller returns what names a Rule and an Event kind of it: "Deleted rule" and the kind
// itself when the Rule is gone.
func (e *Engine) labeller(ctx context.Context) (func(rule, kind string) (ruleName, kindLabel string), error) {
	rules, err := e.store.NotificationRules(ctx)
	if err != nil {
		return nil, err
	}
	templateOf := map[string]TemplateID{}
	for _, r := range rules {
		templateOf[r.ID] = TemplateID(r.Template)
	}
	return func(rule, kind string) (string, string) {
		t, ok := templateByID(templateOf[rule])
		if !ok {
			return "Deleted rule", kind
		}
		if k, ok := t.kind(kind); ok {
			return t.Name, k.Label
		}
		return t.Name, kind
	}, nil
}

// EventRunView is a run of Events of one Rule, kind and subject (flowstore.EventRun).
type EventRunView struct {
	Rule      string    `json:"rule"`
	RuleName  string    `json:"ruleName"`
	Kind      string    `json:"kind"`
	KindLabel string    `json:"kindLabel"`
	Subject   string    `json:"subject"`
	Title     string    `json:"title"`
	Count     int       `json:"count"`
	Newest    time.Time `json:"newest"`
	Addresses int       `json:"addresses"`
	Problem   bool      `json:"problem"`
}

// ChannelDeliveryView is a Channel's newest delivery that was sent or failed.
type ChannelDeliveryView struct {
	Channel   string               `json:"channel"`
	Failed    bool                 `json:"failed"`
	At        time.Time            `json:"at"`
	Error     string               `json:"error,omitempty"`
	Diagnosis *diagnosis.Diagnosis `json:"diagnosis,omitempty"`
}

// EventDigest is what Needs attention reads of the Events since a time, counted over all
// of them (flowstore.NotificationDigest).
type EventDigest struct {
	Events   int                   `json:"events"`
	Runs     []EventRunView        `json:"runs"`
	Channels []ChannelDeliveryView `json:"channels"`
}

// Digest sums the Events since from, leaving out the kinds in exclude.
func (e *Engine) Digest(ctx context.Context, from time.Time, exclude []string) (EventDigest, error) {
	d, err := e.store.NotificationDigest(ctx, from, exclude)
	if err != nil {
		return EventDigest{}, err
	}
	label, err := e.labeller(ctx)
	if err != nil {
		return EventDigest{}, err
	}
	out := EventDigest{Events: d.Events, Runs: make([]EventRunView, 0, len(d.Runs)), Channels: make([]ChannelDeliveryView, 0, len(d.Channels))}
	for _, r := range d.Runs {
		v := EventRunView{Rule: r.Rule, Kind: r.Kind, Subject: r.Subject, Title: r.Title, Count: r.Count, Newest: r.Newest, Addresses: r.Addresses, Problem: r.Problem}
		v.RuleName, v.KindLabel = label(r.Rule, r.Kind)
		out.Runs = append(out.Runs, v)
	}
	for _, c := range d.Channels {
		v := ChannelDeliveryView{Channel: c.Channel, Failed: c.Failed, At: c.At, Error: c.Error}
		if c.Failed {
			v.Diagnosis = diagnosis.Load(c.Diagnosis, c.Error)
		}
		out.Channels = append(out.Channels, v)
	}
	return out, nil
}

// MuteFor is how long a mute lasts.
type MuteFor string

// The lengths a user can pick.
const (
	MuteHour    MuteFor = "1h"
	MuteDay     MuteFor = "1d"
	MuteWeek    MuteFor = "1w"
	MuteForever MuteFor = "forever"
)

// MuteView is a mute as the API describes it.
type MuteView struct {
	Subject string `json:"subject"`
	// Until is when it ends; nil lasts until it is removed.
	Until   *time.Time `json:"until"`
	Created time.Time  `json:"created"`
	By      string     `json:"by,omitempty"`
}

// Mutes returns the mutes in effect.
func (e *Engine) Mutes(ctx context.Context) ([]MuteView, error) {
	stored, err := e.store.NotificationMutes(ctx)
	if err != nil {
		return nil, err
	}
	now := e.now()
	out := []MuteView{}
	for _, m := range stored {
		if !m.Until.IsZero() && !m.Until.After(now) {
			continue
		}
		v := MuteView{Subject: m.Subject, Created: m.Created, By: m.By}
		if !m.Until.IsZero() {
			t := m.Until
			v.Until = &t
		}
		out = append(out, v)
	}
	return out, nil
}

// Mute silences a subject, replacing an earlier mute of it. Events about it are recorded
// and marked suppressed while it lasts.
func (e *Engine) Mute(ctx context.Context, subject string, d MuteFor, by string) (MuteView, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" || len(subject) > 200 {
		return MuteView{}, invalid("subject", "say what to mute")
	}
	now := e.now().UTC()
	m := flowstore.NotificationMute{Subject: subject, Created: now, By: by}
	switch d {
	case MuteHour:
		m.Until = now.Add(time.Hour)
	case MuteDay:
		m.Until = now.Add(24 * time.Hour)
	case MuteWeek:
		m.Until = now.Add(7 * 24 * time.Hour)
	case MuteForever:
	default:
		return MuteView{}, invalid("duration", "the duration is 1h, 1d, 1w or forever")
	}
	if err := e.store.PutNotificationMute(ctx, m); err != nil {
		return MuteView{}, err
	}
	v := MuteView{Subject: subject, Created: now, By: by}
	if !m.Until.IsZero() {
		v.Until = &m.Until
	}
	return v, nil
}

// Unmute lifts a mute. A subject that isn't muted is not an error.
func (e *Engine) Unmute(ctx context.Context, subject string) error {
	return e.store.DeleteNotificationMute(ctx, subject)
}
