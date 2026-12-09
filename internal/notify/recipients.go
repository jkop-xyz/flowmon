package notify

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// A Recipient of a Rule or Report is a Channel, written as its id, or a user, written
// "user:<id>" (ADR 0007). A user is reached through their own settings: the personal
// Channels they switched on, and their email address through the SMTP Channel an admin
// chose. Everything needed to decide that is in the Flow Store, so it works when the App
// Store is down.
const userPrefix = "user:"

// UserRecipient is the Recipient that names the user with this id.
func UserRecipient(id string) string { return userPrefix + id }

// userID is the id in a "user:<id>" Recipient.
func userID(recipient string) (string, bool) { return strings.CutPrefix(recipient, userPrefix) }

// Why a user gets nothing.
const (
	ReasonUserGone       = "the user doesn't exist any more"
	ReasonUserDisabled   = "the user is disabled"
	ReasonUserOptedOut   = "the user turned this Rule off for themselves"
	ReasonUserNoSettings = "the user has no notification settings"
	ReasonUserNoEmail    = "the user has no email address to send to"
	ReasonUserNoLogs     = "the user can't read logs"
)

// emailChannelKey is where the id of the SMTP Channel users' email goes through is kept.
const emailChannelKey = "users:email-channel"

// userReader is what recipients are resolved from. *flowstore.Store implements it.
type userReader interface {
	NotificationUsers(ctx context.Context) ([]flowstore.NotificationUser, error)
	NotificationState(ctx context.Context, prefix string) (map[string]string, error)
}

// userBook is the users and the default SMTP Channel at one moment.
type userBook struct {
	users map[string]flowstore.NotificationUser
	// emailChannel is the id of the SMTP Channel users' email goes through, "" for none.
	emailChannel string
}

func loadUserBook(ctx context.Context, store userReader) (userBook, error) {
	list, err := store.NotificationUsers(ctx)
	if err != nil {
		return userBook{}, err
	}
	state, err := store.NotificationState(ctx, emailChannelKey)
	if err != nil {
		return userBook{}, err
	}
	b := userBook{users: make(map[string]flowstore.NotificationUser, len(list)), emailChannel: state[emailChannelKey]}
	for _, u := range list {
		b.users[u.ID] = u
	}
	return b, nil
}

func mutedRulesOf(u flowstore.NotificationUser) []string {
	var out []string
	_ = json.Unmarshal([]byte(u.MutedRules), &out)
	return out
}

// target is one place a message goes: a Channel, and the user it is for when a user was
// named. A target with a Reason is recorded as suppressed and not sent.
type target struct {
	Channel string
	User    string
	Reason  string
}

func usable(c Status, ok bool) bool { return ok && c.Enabled && c.Problem == "" }

// emailTarget is the SMTP Channel for the user's email address, if they asked for email,
// have an address and an admin chose a Channel that works.
func (b userBook) emailTarget(u flowstore.NotificationUser, channels map[string]Status) (string, bool) {
	if !u.UseEmail || u.Email == "" || b.emailChannel == "" {
		return "", false
	}
	c, ok := channels[b.emailChannel]
	if !usable(c, ok) || c.Kind != KindEmail || c.Owner != "" {
		return "", false
	}
	return b.emailChannel, true
}

// personal are the user's own Channels that are switched on and work, by id.
func personal(id string, channels map[string]Status) []string {
	var out []string
	for cid, c := range channels {
		if c.Owner == id && usable(c, true) {
			out = append(out, cid)
		}
	}
	slices.Sort(out)
	return out
}

// problem says why a user gets nothing, "" when something reaches them, and returns where
// it goes. rule is the Rule the message is from, "" for a Report; logs says the message
// holds log lines, which only a user who may read logs gets.
func (b userBook) problem(id, rule string, logs bool, channels map[string]Status) (string, []target) {
	u, ok := b.users[id]
	switch {
	case !ok:
		return ReasonUserGone, nil
	case u.Disabled:
		return ReasonUserDisabled, nil
	case rule != "" && slices.Contains(mutedRulesOf(u), rule):
		return ReasonUserOptedOut, nil
	case logs && !u.ReadsLogs:
		return ReasonUserNoLogs, nil
	}
	var ts []target
	for _, cid := range personal(id, channels) {
		ts = append(ts, target{Channel: cid, User: id})
	}
	if cid, ok := b.emailTarget(u, channels); ok {
		ts = append(ts, target{Channel: cid, User: id})
	}
	if len(ts) == 0 {
		return ReasonUserNoSettings, nil
	}
	return "", ts
}

// targets expands Recipients into the places a message goes, sorted and without repeats.
// A Channel named directly is a target even when it can't be used: the caller records why.
func (b userBook) targets(recipients []string, rule string, logs bool, channels map[string]Status) []target {
	var out []target
	for _, r := range recipients {
		id, isUser := userID(r)
		if !isUser {
			out = append(out, target{Channel: r})
			continue
		}
		reason, ts := b.problem(id, rule, logs, channels)
		if reason != "" {
			ts = []target{{User: id, Reason: reason}}
		}
		out = append(out, ts...)
	}
	slices.SortFunc(out, func(a, c target) int {
		if d := strings.Compare(a.User, c.User); d != 0 {
			return d
		}
		return strings.Compare(a.Channel, c.Channel)
	})
	return slices.Compact(out)
}

// stillWanted says, at send time, why a queued message for a user should not go after
// all: they were disabled, deleted or turned the Rule off since it was queued. For an
// email Channel it returns the address the message goes to.
func (b userBook) stillWanted(id, rule string, logs bool, c Status) (address, reason string) {
	u, ok := b.users[id]
	switch {
	case !ok:
		return "", ReasonUserGone
	case u.Disabled:
		return "", ReasonUserDisabled
	case rule != "" && slices.Contains(mutedRulesOf(u), rule):
		return "", ReasonUserOptedOut
	case logs && !u.ReadsLogs:
		return "", ReasonUserNoLogs
	case c.Kind == KindEmail && (!u.UseEmail || u.Email == "" || c.ID != b.emailChannel):
		return "", ReasonUserNoEmail
	}
	return u.Email, ""
}

func channelMap(list []Status) map[string]Status {
	out := make(map[string]Status, len(list))
	for _, c := range list {
		out[c.ID] = c
	}
	return out
}

// shared is the Channels a Rule or Report may name directly.
func shared(list []Status) []Status {
	return slices.DeleteFunc(slices.Clone(list), func(c Status) bool { return c.Owner != "" })
}

func (b userBook) has(id string) bool { _, ok := b.users[id]; return ok }

// label names a message's destination for a user: "alice via ntfy", or just "alice" when
// it went nowhere. A personal Channel's own name is the owner's and the admins' business,
// so the log, which anyone may read, leaves it out.
func (b userBook) label(id string, c Status) string {
	name := b.users[id].Username
	if name == "" {
		name = "Deleted user"
	}
	if c.ID == "" {
		return name
	}
	return name + " via " + c.KindName
}
