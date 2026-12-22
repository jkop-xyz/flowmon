package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// maxErrorText cuts what is stored of a send's error.
const maxErrorText = 500

// Run sends due messages until ctx ends: one pass now, then whenever the next one is
// due or Emit queues another. After a restart the first pass picks up what was pending.
func (e *Engine) Run(ctx context.Context) {
	prune := time.NewTicker(6 * time.Hour)
	defer prune.Stop()
	for {
		e.Deliver(ctx)
		wait := time.Minute
		if next, ok, err := e.store.NextNotificationDelivery(ctx); err == nil && ok {
			wait = min(wait, max(next.Sub(e.now()), time.Second))
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-prune.C:
			if n, err := e.store.PruneNotificationEvents(ctx, e.now().Add(-Retention)); err != nil && ctx.Err() == nil {
				e.logger.Warn("pruning old notification events", "err", err)
			} else if n > 0 {
				e.logger.Debug("old notification events pruned", "events", n)
			}
		case <-e.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// group is the deliveries one message carries: a batch's Events for one Channel.
type group struct {
	channel string
	// user is who the message is for when a Rule or Report named a user; empty otherwise.
	user  string
	batch string
	items []flowstore.DueDelivery
}

// Deliver makes one pass: it sends every message that is due and records what came of
// it. A delivery is marked sent only after its Channel took the message, so a crash
// between the two sends it again rather than losing it. A failed send is tried again
// after the next backoff, and marked failed after the last.
func (e *Engine) Deliver(ctx context.Context) {
	e.deliverMu.Lock()
	defer e.deliverMu.Unlock()
	now := e.now().UTC()
	due, err := e.store.DueNotificationDeliveries(ctx, now)
	if err != nil {
		if ctx.Err() == nil {
			e.logger.Error("reading due notifications", "err", err)
		}
		return
	}
	var groups []*group
	for _, d := range due {
		i := slices.IndexFunc(groups, func(g *group) bool { return g.channel == d.Channel && g.user == d.User && g.batch == d.Batch })
		if i < 0 {
			groups = append(groups, &group{channel: d.Channel, user: d.User, batch: d.Batch})
			i = len(groups) - 1
		}
		groups[i].items = append(groups[i].items, d)
	}
	for _, g := range groups {
		if ctx.Err() != nil {
			return
		}
		e.send(ctx, g, now)
	}
}

func (e *Engine) send(ctx context.Context, g *group, now time.Time) {
	msg, err := e.compose(ctx, g)
	attempts := g.items[0].Attempts + 1
	e.logger.Debug("delivery attempt", "channel", g.channel, "user", g.user, "events", len(g.items), "attempt", attempts)
	reason := ""
	if err == nil && g.user != "" {
		// A message for a user is checked again as it goes: they may have been disabled,
		// or turned the Rule off, since it was queued.
		if reason, err = e.addressFor(ctx, g, &msg); err != nil {
			reason = ""
		}
	}
	if err == nil && reason == "" {
		err = e.channels.SendMessage(ctx, g.channel, msg)
		if ctx.Err() != nil {
			return
		}
	}
	update := make([]flowstore.NotificationDelivery, len(g.items))
	for i, it := range g.items {
		u := flowstore.NotificationDelivery{Event: it.Event.ID, Channel: g.channel, User: g.user, Attempts: attempts, Batch: it.Batch}
		switch {
		case reason != "":
			u.State, u.Reason, u.Attempts = flowstore.DeliverySuppressed, reason, it.Attempts
		case err == nil:
			u.State, u.SentAt = flowstore.DeliverySent, now
		case permanent(err) || attempts > len(e.backoff):
			u.State, u.Error, u.Diagnosis = flowstore.DeliveryFailed, truncate(err.Error()), diagnosis.Classify(err).Stored()
		default:
			u.State, u.Error, u.Diagnosis = flowstore.DeliveryPending, truncate(err.Error()), diagnosis.Classify(err).Stored()
			u.Next = now.Add(e.backoff[attempts-1])
		}
		update[i] = u
	}
	if serr := e.store.UpdateNotificationDeliveries(ctx, update); serr != nil && ctx.Err() == nil {
		e.logger.Error("saving the outcome of a notification", "channel", g.channel, "sent", err == nil, "err", serr)
		return
	}
	switch u := update[0]; {
	case reason != "":
		e.logger.Info("notification for a user not sent", "channel", g.channel, "user", g.user, "reason", reason)
	case err == nil:
		e.logger.Info("notification sent", "channel", g.channel, "events", len(g.items), "title", msg.Title)
	case u.State == flowstore.DeliveryFailed:
		e.logger.Warn("notification failed", "channel", g.channel, "events", len(g.items), "attempts", attempts, "err", err)
	default:
		e.logger.Warn("notification not sent; will try again", "channel", g.channel, "attempts", attempts, "retry", u.Next, "err", err)
	}
}

// permanent is an error retrying can't fix.
func permanent(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrChannelUnusable)
}

func truncate(s string) string {
	if utf8.RuneCountInString(s) > maxErrorText {
		return string([]rune(s)[:maxErrorText]) + "…"
	}
	return s
}

// eventJSON is the Event a webhook receives in its "event" field.
type eventJSON struct {
	ID      string          `json:"id"`
	Rule    string          `json:"rule"`
	Kind    string          `json:"kind"`
	Subject string          `json:"subject"`
	Time    time.Time       `json:"time"`
	Data    json.RawMessage `json:"data"`
	// Batch lists every Event the message carries, when it carries several.
	Batch []eventJSON `json:"batch,omitempty"`
}

func eventOf(ev flowstore.NotificationEvent) eventJSON {
	data := json.RawMessage(ev.Payload)
	if !json.Valid(data) {
		data = json.RawMessage("null")
	}
	return eventJSON{ID: ev.ID, Rule: ev.Rule, Kind: ev.Kind, Subject: ev.Subject, Time: ev.At, Data: data}
}

// compose writes the message of a group. One Event is its own message; several of one
// Rule and subject are one message with each Event's text.
func (e *Engine) compose(ctx context.Context, g *group) (Message, error) {
	events := make([]flowstore.NotificationEvent, len(g.items))
	for i, it := range g.items {
		events[i] = it.Event
	}
	slices.SortStableFunc(events, func(a, b flowstore.NotificationEvent) int { return a.At.Compare(b.At) })
	lead := events[0]
	msg := Message{Title: lead.Title, Body: lead.Body, Link: e.absoluteLink(lead.Link)}
	if rule, ok, err := e.rule(ctx, lead.Rule); err == nil && ok {
		if tpl, ok := templateByID(TemplateID(rule.Template)); ok {
			for _, ev := range events {
				if k, ok := tpl.kind(ev.Kind); ok {
					msg.Priority = max(msg.Priority, k.Priority)
					for _, t := range k.Tags {
						if !slices.Contains(msg.Tags, t) {
							msg.Tags = append(msg.Tags, t)
						}
					}
				}
			}
		}
	}
	ej := eventOf(lead)
	if len(events) > 1 {
		bodies := make([]string, len(events))
		same := true
		for i, ev := range events {
			bodies[i] = ev.Body
			ej.Batch = append(ej.Batch, eventOf(ev))
			same = same && ev.Title == lead.Title
		}
		msg.Body = strings.Join(bodies, "\n\n")
		if same {
			msg.Title = fmt.Sprintf("%s (%d)", lead.Title, len(events))
		} else {
			msg.Title = fmt.Sprintf("%s and %d more", lead.Title, len(events)-1)
		}
	}
	raw, err := json.Marshal(ej)
	if err != nil {
		return Message{}, err
	}
	msg.Event = raw
	return msg, nil
}

// addressFor checks that a message for a user should still go, and sets the address of an
// email. It returns why it shouldn't, or an error when that can't be told.
func (e *Engine) addressFor(ctx context.Context, g *group, msg *Message) (reason string, err error) {
	book, err := loadUserBook(ctx, e.store)
	if err != nil {
		return "", err
	}
	c, ok := channelMap(e.channels.List())[g.channel]
	if !ok {
		return "", nil
	}
	address, reason := book.stillWanted(g.user, g.items[0].Event.Rule, slices.ContainsFunc(g.items, func(d flowstore.DueDelivery) bool { return isLogKind(d.Event.Kind) }), c)
	if reason == "" && c.Kind == KindEmail {
		msg.To = []string{address}
	}
	return reason, nil
}
