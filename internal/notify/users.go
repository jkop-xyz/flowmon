package notify

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// ErrNoUser is an id that isn't a user.
var ErrNoUser = errors.New("no such user")

// Account is a user as the App Store knows them: the part a message needs.
type Account struct {
	ID       string
	Username string
	Email    string
	Disabled bool
	// ReadsLogs says the user's role may read logs.
	ReadsLogs bool
}

// UsersStore keeps the copy of the users and their notification settings. *flowstore.Store
// implements it.
type UsersStore interface {
	userReader
	SyncNotificationUsers(ctx context.Context, users []flowstore.NotificationUser) ([]string, error)
	SetNotificationUserSettings(ctx context.Context, id string, useEmail bool, mutedRules string) error
	SetNotificationState(ctx context.Context, values map[string]string) error
	NotificationRules(ctx context.Context) ([]flowstore.NotificationRule, error)
}

// UsersOptions configure Users.
type UsersOptions struct {
	Store    UsersStore
	Channels *Manager
	// Accounts lists the users in the App Store; it fails while the App Store is down.
	Accounts func(ctx context.Context) ([]Account, error)
	Logger   *slog.Logger
}

// Users keeps the Flow Store's copy of each user's delivery addresses and their
// notification settings (ADR 0007). Messages are written to users from the copy, so
// sending works while the App Store is down; Sync refreshes it when a user changes and
// whenever the App Store answers.
type Users struct {
	store    UsersStore
	channels *Manager
	accounts func(ctx context.Context) ([]Account, error)
	logger   *slog.Logger
}

// NewUsers returns Users.
func NewUsers(o UsersOptions) *Users {
	u := &Users{store: o.Store, channels: o.Channels, accounts: o.Accounts, logger: o.Logger}
	if u.logger == nil {
		u.logger = slog.Default()
	}
	return u
}

// Sync copies the users' username, email and disabled flag from the App Store, and drops
// the copy, and the personal Channels, of a user that is gone. While the App Store is
// down it fails and changes nothing, so the copy keeps being used.
func (u *Users) Sync(ctx context.Context) error {
	accounts, err := u.accounts(ctx)
	if err != nil {
		return err
	}
	copies := make([]flowstore.NotificationUser, len(accounts))
	keep := make(map[string]bool, len(accounts))
	for i, a := range accounts {
		copies[i] = flowstore.NotificationUser{ID: a.ID, Username: a.Username, Email: a.Email, Disabled: a.Disabled, ReadsLogs: a.ReadsLogs}
		keep[a.ID] = true
	}
	gone, err := u.store.SyncNotificationUsers(ctx, copies)
	if err != nil {
		return err
	}
	if len(gone) > 0 {
		u.logger.Info("notification settings of deleted users removed", "users", len(gone))
	}
	return u.channels.DeleteOwnedBy(ctx, keep)
}

// UserRef is a user who can be picked as a Recipient. Problem says why a message to them
// would go nowhere, "" when it reaches them.
type UserRef struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Disabled bool   `json:"disabled"`
	// ReadsLogs says the user's role may read logs, so a log Rule's message can reach them.
	ReadsLogs bool   `json:"readsLogs"`
	Problem   string `json:"problem,omitempty"`
}

// Directory lists the users, by username, with whether a message reaches each.
func (u *Users) Directory(ctx context.Context) ([]UserRef, error) {
	book, err := loadUserBook(ctx, u.store)
	if err != nil {
		return nil, err
	}
	chans := channelMap(u.channels.List())
	list, err := u.store.NotificationUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]UserRef, 0, len(list))
	for _, c := range list {
		reason, _ := book.problem(c.ID, "", false, chans)
		out = append(out, UserRef{ID: c.ID, Username: c.Username, Disabled: c.Disabled, ReadsLogs: c.ReadsLogs, Problem: reason})
	}
	return out, nil
}

// EmailSettings is how a user's email address is used.
type EmailSettings struct {
	// Address is the user's email address from their profile; empty for none.
	Address string `json:"address"`
	// Use says the user wants messages at Address.
	Use bool `json:"use"`
	// Available says an admin chose an SMTP Channel that works, so Use has an effect.
	Available bool `json:"available"`
}

// UserSettings is a user's notification settings as the API shows them.
type UserSettings struct {
	ID       string        `json:"id"`
	Username string        `json:"username"`
	Email    EmailSettings `json:"email"`
	// MutedRules are the Rules the user turned off for themselves.
	MutedRules []string `json:"mutedRules"`
	// Channels are the user's personal Channels.
	Channels []Status `json:"channels"`
	// Kinds are the kinds of Channel the user can add.
	Kinds []KindInfo `json:"kinds"`
	// Problem says why a message to the user goes nowhere, "" when it reaches them.
	Problem string `json:"problem,omitempty"`
}

// Settings returns the notification settings of a user.
func (u *Users) Settings(ctx context.Context, id string) (UserSettings, error) {
	book, err := loadUserBook(ctx, u.store)
	if err != nil {
		return UserSettings{}, err
	}
	c, ok := book.users[id]
	if !ok {
		return UserSettings{}, ErrNoUser
	}
	chans := channelMap(u.channels.List())
	_, available := book.emailTarget(flowstore.NotificationUser{UseEmail: true, Email: "x"}, chans)
	s := UserSettings{ID: id, Username: c.Username, Email: EmailSettings{Address: c.Email, Use: c.UseEmail, Available: available},
		MutedRules: mutedRulesOf(c), Channels: u.channels.ListFor(id), Kinds: PersonalKinds()}
	if s.MutedRules == nil {
		s.MutedRules = []string{}
	}
	s.Problem, _ = book.problem(id, "", false, chans)
	return s, nil
}

// SettingsUpdate is what a user changes. Nil fields stay as they are.
type SettingsUpdate struct {
	UseEmail   *bool     `json:"useEmail"`
	MutedRules *[]string `json:"mutedRules"`
}

// SetSettings changes a user's notification settings.
func (u *Users) SetSettings(ctx context.Context, id string, in SettingsUpdate) (UserSettings, error) {
	book, err := loadUserBook(ctx, u.store)
	if err != nil {
		return UserSettings{}, err
	}
	c, ok := book.users[id]
	if !ok {
		return UserSettings{}, ErrNoUser
	}
	use, muted := c.UseEmail, mutedRulesOf(c)
	if in.UseEmail != nil {
		use = *in.UseEmail
	}
	if in.MutedRules != nil {
		rules, err := u.store.NotificationRules(ctx)
		if err != nil {
			return UserSettings{}, err
		}
		muted = nil
		for _, r := range *in.MutedRules {
			if !slices.ContainsFunc(rules, func(x flowstore.NotificationRule) bool { return x.ID == r }) {
				return UserSettings{}, invalid("mutedRules", "there is no Rule %q", r)
			}
			if !slices.Contains(muted, r) {
				muted = append(muted, r)
			}
		}
	}
	mj, _ := json.Marshal(muted)
	if muted == nil {
		mj = []byte("[]")
	}
	if err := u.store.SetNotificationUserSettings(ctx, id, use, string(mj)); err != nil {
		return UserSettings{}, err
	}
	return u.Settings(ctx, id)
}

// Has says whether the user is known.
func (u *Users) Has(ctx context.Context, id string) (bool, error) {
	book, err := loadUserBook(ctx, u.store)
	return book.has(id), err
}

// EmailChannel is the id of the SMTP Channel users' email goes through; "" for none.
func (u *Users) EmailChannel(ctx context.Context) (string, error) {
	book, err := loadUserBook(ctx, u.store)
	return book.emailChannel, err
}

// SetEmailChannel chooses the SMTP Channel users' email goes through; "" chooses none, and
// then users get no email.
func (u *Users) SetEmailChannel(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id != "" {
		c, ok := channelMap(u.channels.List())[id]
		if !ok || c.Owner != "" || c.Kind != KindEmail {
			return invalid("channel", "pick one of the email (SMTP) Channels")
		}
	}
	return u.store.SetNotificationState(ctx, map[string]string{emailChannelKey: id})
}

// Check refreshes the copy; it makes Users a Detector, run every minute, so users created
// any way at all (single sign-on, first-run setup) get their copy, and one that missed a
// change while the App Store was down catches up. A down App Store is not an error here:
// the copy is what sending uses then.
func (u *Users) Check(ctx context.Context, _ time.Time) error {
	if err := u.Sync(ctx); err != nil && ctx.Err() == nil {
		u.logger.Debug("the users notification settings were not refreshed", "err", err)
	}
	return nil
}
