package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// Event is something that happened, which a Rule may turn into a message. Detectors
// build them and pass them to Engine.Emit.
type Event struct {
	// ID, when set, makes Emit safe to repeat: an Event with an id that is recorded
	// already is dropped. Detectors set it from the transition they saw, so a crash
	// between emitting and saving what they saw doesn't send twice.
	ID string
	// Rule is the id of the Rule it is for; a built-in Rule's id is its template's.
	Rule string
	// Kind is one of the Rule Template's kinds.
	Kind string
	// Subject is what it is about, such as a Device's MAC, a Data Source's id or
	// CollectionSubject. Cooldowns, batches and mutes work per subject.
	Subject string
	// Time is when it happened; zero is now.
	Time time.Time
	// Data is the typed value the kind's message is written from.
	Data any
	// Diagnosis is the error the Event reports, classified where it happened, such as a
	// Data Source's; nil for none. The log keeps it, so the Event keeps its diagnosis
	// after the error is gone.
	Diagnosis *diagnosis.Diagnosis
	// Hold, when set, records the Event as suppressed for this reason instead of sending
	// it, and it doesn't count toward the cooldown: ReasonLearning for something a new install
	// hasn't had time to learn is normal, or a detector's own reason.
	Hold string
	// Network, when set, is where hosts share one subject's worth of messages: an alert is
	// recorded as suppressed when one about any address in it went out in the last NetworkQuiet.
	// Hold doesn't apply to a subject of a Network until an Event about it has counted, so a
	// host whose first alert was suppressed for its Network has its turn once that is quiet.
	Network netip.Prefix
}

// Emitter takes Events. *Engine implements it.
type Emitter interface {
	Emit(ctx context.Context, ev Event) error
}

// EngineStore keeps Rules, Events, deliveries and mutes. *flowstore.Store implements it.
type EngineStore interface {
	NotificationRules(ctx context.Context) ([]flowstore.NotificationRule, error)
	AddNotificationRule(ctx context.Context, r flowstore.NotificationRule) (bool, error)
	UpdateNotificationRule(ctx context.Context, r flowstore.NotificationRule) error
	DeleteNotificationRule(ctx context.Context, id, statePrefix string) (bool, error)
	LastNotificationMessages(ctx context.Context) (map[string]flowstore.LastMessage, error)
	NotificationState(ctx context.Context, prefix string) (map[string]string, error)
	NotificationUsers(ctx context.Context) ([]flowstore.NotificationUser, error)
	SetNotificationState(ctx context.Context, values map[string]string) error
	AddNotificationEvent(ctx context.Context, e flowstore.NotificationEvent, ds []flowstore.NotificationDelivery) error
	LastCountedNotificationEvent(ctx context.Context, rule, subject string) (time.Time, string, bool, error)
	CountedNotificationSubjects(ctx context.Context, rule string, after time.Time) ([]string, error)
	OpenNotificationBatches(ctx context.Context, rule, subject string, now time.Time) (map[flowstore.BatchKey]flowstore.OpenBatch, error)
	DueNotificationDeliveries(ctx context.Context, now time.Time) ([]flowstore.DueDelivery, error)
	NextNotificationDelivery(ctx context.Context) (time.Time, bool, error)
	UpdateNotificationDeliveries(ctx context.Context, ds []flowstore.NotificationDelivery) error
	NotificationEvents(ctx context.Context, q flowstore.NotificationEventQuery) ([]flowstore.LoggedEvent, int, error)
	NotificationDigest(ctx context.Context, from time.Time, exclude []string) (flowstore.NotificationDigest, error)
	PruneNotificationEvents(ctx context.Context, before time.Time) (int64, error)
	NotificationMutes(ctx context.Context) ([]flowstore.NotificationMute, error)
	PutNotificationMute(ctx context.Context, m flowstore.NotificationMute) error
	DeleteNotificationMute(ctx context.Context, subject string) error
}

// Channels are the destinations messages go to. *Manager implements it.
type Channels interface {
	List() []Status
	SendMessage(ctx context.Context, id string, m Message) error
}

// EngineOptions configure an Engine.
type EngineOptions struct {
	Store    EngineStore
	Channels Channels
	// PublicURL returns the Public URL in effect, "" when unset; messages link there.
	PublicURL func() string
	Logger    *slog.Logger
	Now       func() time.Time
	// BatchWindow overrides BatchWindow, for tests.
	BatchWindow time.Duration
	// Backoff overrides the waits before each retry, for tests.
	Backoff []time.Duration
	// Traffic answers Rule previews; nil turns previews off.
	Traffic TrafficSource
	// Logs answers log Rule previews; nil turns them off.
	Logs LogSource
	// SourceName names a Data Source by its ID in log Rules' sentences and messages; nil
	// writes the ID.
	SourceName SourceNamer
	// WAN reads the WAN load for Rules about it; nil means none is known.
	WAN WANReader
	// DeviceName names a Device in a Rule's sentence; nil uses its MAC.
	DeviceName DeviceNamer
	// Watermark is how long after a minute ends its Rollups may still change; previews
	// stop that long before now. Nil is none.
	Watermark func() time.Duration
	// BypassHeldBy names the DNS Data Sources whose unknown address keeps the DNS bypass Rule
	// from reporting anything; nil means none does.
	BypassHeldBy func() []string
}

// DefaultBackoff is how long a failed send waits before each retry. A send that fails
// after the last is marked failed.
var DefaultBackoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// Retention is how long the log keeps Events.
const Retention = 90 * 24 * time.Hour

// Engine records Events, decides whether each is sent, and sends them. State lives in
// the Flow Store, so a restart loses nothing (ADR 0006).
type Engine struct {
	store      EngineStore
	channels   Channels
	publicURL  func() string
	logger     *slog.Logger
	now        func() time.Time
	window     time.Duration
	backoff    []time.Duration
	traffic    TrafficSource
	logs       LogSource
	sourceName SourceNamer
	wan        WANReader
	name       DeviceNamer
	watermark  func() time.Duration
	heldBy     func() []string

	wake chan struct{}
	// emitMu makes deciding and recording one Event atomic, so two Events of one batch
	// can't both start it; deliverMu lets one send pass run at a time.
	emitMu    sync.Mutex
	deliverMu sync.Mutex
}

// NewEngine returns an Engine. Seed creates the built-in Rules; Run starts sending.
func NewEngine(opts EngineOptions) *Engine {
	e := &Engine{store: opts.Store, channels: opts.Channels, publicURL: opts.PublicURL, logger: opts.Logger, now: opts.Now,
		window: opts.BatchWindow, backoff: opts.Backoff, traffic: opts.Traffic, logs: opts.Logs, sourceName: opts.SourceName, wan: opts.WAN, name: opts.DeviceName, watermark: opts.Watermark, heldBy: opts.BypassHeldBy, wake: make(chan struct{}, 1)}
	if e.logger == nil {
		e.logger = slog.Default()
	}
	if e.now == nil {
		e.now = time.Now
	}
	if e.publicURL == nil {
		e.publicURL = func() string { return "" }
	}
	if e.window == 0 {
		e.window = BatchWindow
	}
	if e.backoff == nil {
		e.backoff = DefaultBackoff
	}
	return e
}

// Seed creates the built-in Rules that don't exist, on, sending to every Channel that
// exists now. A Rule that exists is left as the user set it, so Seed is safe to run at
// every start.
func (e *Engine) Seed(ctx context.Context) error {
	ids := []string{}
	for _, c := range shared(e.channels.List()) {
		ids = append(ids, c.ID)
	}
	recipients, _ := json.Marshal(ids)
	now := e.now().UTC()
	for _, t := range templates {
		if !t.Builtin {
			continue
		}
		added, err := e.store.AddNotificationRule(ctx, flowstore.NotificationRule{ID: string(t.ID), Template: string(t.ID), Params: "{}",
			Recipients: string(recipients), Cooldown: DefaultCooldown, Enabled: t.Enabled, Builtin: true, Created: now, Updated: now})
		if err != nil {
			return fmt.Errorf("creating the built-in Rule %s: %w", t.ID, err)
		}
		if added {
			e.logger.Info("built-in notification rule created", "rule", t.ID, "enabled", t.Enabled, "channels", len(ids))
		}
	}
	return nil
}

// ChannelAdded makes a new Channel the Recipient of each built-in Rule the user never
// changed that has no Channel to send to. Rules are seeded at first start, usually
// before any Channel exists; without this they'd stay silent until someone opened the
// Rules tab.
func (e *Engine) ChannelAdded(ctx context.Context, id string) {
	rules, err := e.store.NotificationRules(ctx)
	if err != nil {
		e.logger.Error("adding a channel to the built-in rules", "err", err)
		return
	}
	exists := map[string]bool{}
	for _, c := range shared(e.channels.List()) {
		exists[c.ID] = c.ID != id
	}
	for _, r := range rules {
		var ids []string
		_ = json.Unmarshal([]byte(r.Recipients), &ids)
		if !r.Builtin || !r.Updated.Equal(r.Created) || slices.ContainsFunc(ids, func(c string) bool { return exists[c] }) {
			continue
		}
		b, _ := json.Marshal([]string{id})
		r.Recipients = string(b)
		// Updated stays, so the Rule still counts as one the user never changed.
		if err := e.store.UpdateNotificationRule(ctx, r); err != nil {
			e.logger.Error("adding a channel to a built-in rule", "rule", r.ID, "err", err)
			continue
		}
		e.logger.Info("built-in notification rule sends to its first channel", "rule", r.ID, "channel", id)
	}
}

func (e *Engine) rule(ctx context.Context, id string) (flowstore.NotificationRule, bool, error) {
	rules, err := e.store.NotificationRules(ctx)
	if err != nil {
		return flowstore.NotificationRule{}, false, err
	}
	for _, r := range rules {
		if r.ID == id {
			return r, true, nil
		}
	}
	return flowstore.NotificationRule{}, false, nil
}

// RuleOn reports whether the built-in Rule of a template is switched on. Emit records
// nothing for one that is off, so a detector that remembers what it reported asks first.
func (e *Engine) RuleOn(ctx context.Context, kind TemplateID) (bool, error) {
	r, ok, err := e.rule(ctx, string(kind))
	return ok && r.Enabled, err
}

// reasons deliveries are suppressed.
const (
	ReasonMuted    = "muted"
	ReasonCooldown = "cooldown"
	ReasonLearning = "learning"
	ReasonNetwork  = "network"
)

// NetworkQuiet is how long after a message about one address of an Event's Network the
// others there are held back.
const NetworkQuiet = 24 * time.Hour

// Emit records ev and queues it for the Rule's Recipients, unless the Rule is off. A
// repeat within the Rule's cooldown, or about a muted subject, is recorded and marked
// suppressed instead. An alert of a Rule that batches waits for the batch window and goes
// out with the others of its Rule and subject.
func (e *Engine) Emit(ctx context.Context, ev Event) error {
	rule, ok, err := e.rule(ctx, ev.Rule)
	if err != nil {
		return err
	}
	if !ok {
		e.logger.Warn("an event is for a rule that doesn't exist", "rule", ev.Rule, "kind", ev.Kind)
		return nil
	}
	if !rule.Enabled {
		return nil
	}
	tpl, ok := templateByID(TemplateID(rule.Template))
	if !ok {
		return fmt.Errorf("rule %s uses the unknown template %q", rule.ID, rule.Template)
	}
	kind, ok := tpl.kind(ev.Kind)
	if !ok {
		return fmt.Errorf("template %s has no event kind %q", tpl.ID, ev.Kind)
	}
	if ev.Time.IsZero() {
		ev.Time = e.now()
	}
	// The log keeps the path, so a link follows the Public URL as it is when the message is sent.
	link := linkPath(ev)
	title, body, note, err := e.compose1(rule, kind, ev.Data, link)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(ev.Data)
	if err != nil {
		return err
	}

	e.emitMu.Lock()
	defer e.emitMu.Unlock()
	now := e.now().UTC()
	at := ev.Time.UTC()
	if ev.Time.IsZero() || at.After(now) {
		at = now
	}
	id := ev.ID
	if id == "" {
		id = newID()
	}
	rec := flowstore.NotificationEvent{ID: id, At: at, Rule: rule.ID, Kind: ev.Kind, Subject: ev.Subject, Title: title, Body: body, Link: link,
		Payload: string(payload), Note: note}
	if ev.Diagnosis != nil {
		rec.Diagnosis = ev.Diagnosis.Stored()
	}

	muted, err := e.isMuted(ctx, ev.Subject, now)
	if err != nil {
		return err
	}
	if ev.Hold != "" && ev.Network.IsValid() {
		_, _, found, err := e.store.LastCountedNotificationEvent(ctx, rule.ID, ev.Subject)
		if err != nil {
			return err
		}
		if !found {
			ev.Hold = ""
		}
	}
	var open map[flowstore.BatchKey]flowstore.OpenBatch
	cooling, crowded := false, false
	switch {
	case muted, ev.Hold != "":
	default:
		if tpl.Batch && !kind.Recovery {
			if open, err = e.store.OpenNotificationBatches(ctx, rule.ID, ev.Subject, now); err != nil {
				return err
			}
		}
		if len(open) == 0 && !kind.Recovery && rule.Cooldown > 0 {
			last, lastKind, found, err := e.store.LastCountedNotificationEvent(ctx, rule.ID, ev.Subject)
			if err != nil {
				return err
			}
			// An alert after a recovery is a new problem, not a repeat.
			if prev, known := tpl.kind(lastKind); found && known && !prev.Recovery && at.Sub(last) < rule.Cooldown {
				cooling = true
			}
		}
		if len(open) == 0 && !kind.Recovery && ev.Network.IsValid() {
			told, err := e.store.CountedNotificationSubjects(ctx, rule.ID, at.Add(-NetworkQuiet))
			if err != nil {
				return err
			}
			crowded = slices.ContainsFunc(told, func(subject string) bool {
				a, err := netip.ParseAddr(subject)
				return err == nil && ev.Network.Contains(a)
			})
		}
	}

	var recipients []string
	_ = json.Unmarshal([]byte(rule.Recipients), &recipients)
	known := channelMap(e.channels.List())
	book, err := loadUserBook(ctx, e.store)
	if err != nil {
		return err
	}
	joined := false
	var deliveries []flowstore.NotificationDelivery
	for _, t := range book.targets(recipients, rule.ID, isLogKind(ev.Kind), known) {
		d := flowstore.NotificationDelivery{Event: id, Channel: t.Channel, User: t.User, State: flowstore.DeliverySuppressed, Batch: id}
		ch, exists := known[t.Channel]
		switch {
		case t.Reason != "":
			d.Reason = t.Reason
		case !exists:
			d.Reason = "the channel was deleted"
		case ch.Problem != "":
			d.Reason = "the channel can't be used: " + ch.Problem
		case !ch.Enabled:
			d.Reason = "the channel is switched off"
		case muted:
			d.Reason = ReasonMuted
		case ev.Hold != "":
			d.Reason = ev.Hold
		case cooling:
			d.Reason = ReasonCooldown
		case crowded:
			d.Reason = ReasonNetwork
		default:
			d.State, d.Next = flowstore.DeliveryPending, now
			if tpl.Batch && !kind.Recovery {
				d.Next = now.Add(e.window)
				if b, ok := open[flowstore.BatchKey{Channel: t.Channel, User: t.User}]; ok {
					d.Batch, d.Next = b.Lead, b.Due
					joined = true
				}
			}
		}
		deliveries = append(deliveries, d)
	}
	rec.Counted = !muted && !cooling && !crowded && !joined && ev.Hold == ""
	e.logger.Debug("rule evaluated an event", "rule", rule.ID, "kind", ev.Kind, "subject", ev.Subject, "deliveries", len(deliveries),
		"muted", muted, "cooling", cooling, "network", crowded, "batched", joined, "held", ev.Hold != "")
	if err := e.store.AddNotificationEvent(ctx, rec, deliveries); err != nil {
		return err
	}
	select {
	case e.wake <- struct{}{}:
	default:
	}
	return nil
}

// compose1 writes an Event's message: from the Rule's own Message Template when it has one
// for the kind, and from the built-in one when it hasn't or when the user's fails. A
// message is never lost to a template mistake; note says what went wrong.
func (e *Engine) compose1(rule flowstore.NotificationRule, kind EventKind, data any, page string) (title, body, note string, err error) {
	if ov, ok := overridesOf(rule)[kind.Kind]; ok && !ov.empty() {
		title, body, err = kind.Message.with(ov).renderWith(e.funcs(page), data)
		if err == nil && (title == "" || body == "") {
			err = errors.New("it wrote nothing")
		}
		if err == nil {
			return title, body, "", nil
		}
		e.logger.Warn("a message template failed; the built-in one is used", "rule", rule.ID, "kind", kind.Kind, "err", err)
		note = "Your message template failed (" + err.Error() + "), so the built-in message was used."
	}
	title, body, err = kind.Message.render(data)
	return title, body, note, err
}

func overridesOf(r flowstore.NotificationRule) map[string]MessageOverride {
	out := map[string]MessageOverride{}
	_ = json.Unmarshal([]byte(r.Messages), &out)
	return out
}

// funcs is messageFuncs plus eventlink, the Public URL address of page, the Flowmon page the
// Event is about; "" without a Public URL.
func (e *Engine) funcs(page string) template.FuncMap {
	f := messageFuncs(e.link)
	f["eventlink"] = func() string { return e.link(page) }
	return f
}

func (e *Engine) link(path string) string {
	base := strings.TrimRight(e.publicURL(), "/")
	if base == "" {
		return ""
	}
	return base + path
}

func (e *Engine) isMuted(ctx context.Context, subject string, now time.Time) (bool, error) {
	mutes, err := e.store.NotificationMutes(ctx)
	if err != nil {
		return false, err
	}
	for _, m := range mutes {
		if m.Subject == subject && (m.Until.IsZero() || m.Until.After(now)) {
			return true, nil
		}
	}
	return false, nil
}

// ErrNoRule is an id that isn't a Rule.
var ErrNoRule = errors.New("no such rule")
