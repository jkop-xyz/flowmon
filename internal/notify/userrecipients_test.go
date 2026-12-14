package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// people is the App Store as far as notifications see it: a list of accounts that can be
// changed, or taken away.
type people struct {
	mu   sync.Mutex
	list []Account
	down bool
}

func (p *people) accounts(context.Context) ([]Account, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		return nil, errors.New("the App Store is unavailable")
	}
	return append([]Account(nil), p.list...), nil
}

func (p *people) set(f func(a []Account) []Account) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.list = f(p.list)
}

// userRig is an Engine whose Rules can name users, over a real Flow Store.
type userRig struct {
	*rig
	users  *Users
	people *people
}

func newUserRig(t *testing.T, accounts ...Account) *userRig {
	t.Helper()
	r := newRig(t, "")
	p := &people{list: accounts}
	u := NewUsers(UsersOptions{Store: r.store, Channels: r.m, Accounts: p.accounts})
	if err := u.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &userRig{rig: r, users: u, people: p}
}

// personalHook gives a user a personal webhook Channel that posts to s.
func (r *userRig) personalHook(t *testing.T, user, name string, s *sink) string {
	t.Helper()
	st, err := r.m.CreateFor(context.Background(), user, Input{Kind: "webhook", Name: name, Enabled: true, Settings: map[string]string{"url": s.srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	return st.ID
}

// tell makes the Rule send to exactly these Recipients.
func (r *userRig) tell(t *testing.T, rule string, recipients ...string) {
	t.Helper()
	on := true
	if _, err := r.eng.UpdateRule(context.Background(), rule, RuleUpdate{Enabled: &on, Recipients: &recipients}); err != nil {
		t.Fatal(err)
	}
}

// newDevice emits a "new Device" Event about a Device, and sends what is due.
func (r *userRig) newDevice(t *testing.T, mac string) {
	t.Helper()
	ctx := context.Background()
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: mac,
		Data: NewDeviceData{Device: DeviceRef{MAC: mac, Name: "Phone"}}}); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
}

var (
	alice = Account{ID: "u-alice", Username: "alice", Email: "alice@example.org"}
	bob   = Account{ID: "u-bob", Username: "bob", Email: "bob@example.org"}
)

func TestTwoUsersOnDifferentChannelsBothGetOneMessage(t *testing.T) {
	a, b := newSink(t, 200), newSink(t, 200)
	r := newUserRig(t, alice, bob)
	r.personalHook(t, alice.ID, "Alice's hook", a)
	r.personalHook(t, bob.ID, "Bob's hook", b)
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID), UserRecipient(bob.ID))

	r.newDevice(t, "aa:bb:cc:00:00:01")

	if len(a.titles()) != 1 || len(b.titles()) != 1 {
		t.Fatalf("alice got %q, bob got %q; want one message each", a.titles(), b.titles())
	}
	eq(t, states(r.events(t)), []string{"alice via Webhook:sent", "bob via Webhook:sent"})
}

func TestPersonalChannelNamesStayOutOfTheLog(t *testing.T) {
	a := newSink(t, 200)
	r := newUserRig(t, alice)
	r.personalHook(t, alice.ID, "My secret topic", a)
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID))
	r.newDevice(t, "aa:bb:cc:00:00:01")
	for _, e := range r.events(t) {
		for _, d := range e.Deliveries {
			if strings.Contains(d.ChannelName, "secret") {
				t.Errorf("the log shows a personal Channel's name: %q", d.ChannelName)
			}
		}
	}
}

func TestDisablingAUserStopsTheirDeliveries(t *testing.T) {
	a, b := newSink(t, 200), newSink(t, 200)
	r := newUserRig(t, alice, bob)
	r.personalHook(t, alice.ID, "Alice's hook", a)
	r.personalHook(t, bob.ID, "Bob's hook", b)
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID), UserRecipient(bob.ID))
	ctx := context.Background()

	r.newDevice(t, "aa:bb:cc:00:00:01")

	r.people.set(func(l []Account) []Account { l[1].Disabled = true; return l })
	if err := r.users.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	r.newDevice(t, "aa:bb:cc:00:00:02")
	if len(a.titles()) != 2 || len(b.titles()) != 1 {
		t.Fatalf("alice got %d and bob got %d; want 2 and 1", len(a.titles()), len(b.titles()))
	}
	evs := r.events(t)
	eq(t, states(evs[:1]), []string{"alice via Webhook:sent", "bob:suppressed" + ReasonUserDisabled})

	// A message queued before the user was disabled doesn't go either.
	if err := r.eng.Emit(ctx, Event{Rule: string(TemplateNewDevice), Kind: KindNewDevice, Subject: "aa:bb:cc:00:00:03",
		Data: NewDeviceData{Device: DeviceRef{MAC: "aa:bb:cc:00:00:03"}}, Hold: ""}); err != nil {
		t.Fatal(err)
	}
	r.people.set(func(l []Account) []Account { l[0].Disabled = true; return l })
	if err := r.users.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	r.eng.Deliver(ctx)
	if len(a.titles()) != 2 {
		t.Errorf("alice got a message queued before she was disabled: %q", a.titles())
	}
	eq(t, states(r.events(t)[:1]), []string{"alice via Webhook:suppressed" + ReasonUserDisabled, "bob:suppressed" + ReasonUserDisabled})

	// Enabling them again brings their settings back as they were.
	r.people.set(func(l []Account) []Account { l[0].Disabled = false; return l })
	if err := r.users.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	r.newDevice(t, "aa:bb:cc:00:00:04")
	if len(a.titles()) != 3 {
		t.Errorf("alice got %d messages after being enabled again, want 3", len(a.titles()))
	}
}

// Sending to users must not need the App Store (ADR 0001): everything it needs is the
// Flow Store's copy.
func TestSendingToUsersWorksWhileTheAppStoreIsDown(t *testing.T) {
	a := newSink(t, 200)
	r := newUserRig(t, alice)
	r.personalHook(t, alice.ID, "Alice's hook", a)
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID))
	r.people.set(func(l []Account) []Account { return nil })
	r.people.mu.Lock()
	r.people.down = true
	r.people.mu.Unlock()

	if err := r.users.Sync(context.Background()); err == nil {
		t.Fatal("a Sync while the App Store is down should fail")
	}
	r.newDevice(t, "aa:bb:cc:00:00:01")
	if len(a.titles()) != 1 {
		t.Fatalf("alice got %q while the App Store was down, want one message", a.titles())
	}
	// A failed refresh leaves the user and their Channels alone.
	if _, err := r.users.Settings(context.Background(), alice.ID); err != nil {
		t.Errorf("settings while the App Store is down: %v", err)
	}
}

func TestUserWithoutSettingsGetsNothingAndSaysSo(t *testing.T) {
	r := newUserRig(t, alice)
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID))
	ctx := context.Background()
	dir, err := r.users.Directory(ctx)
	if err != nil || len(dir) != 1 || dir[0].Problem != ReasonUserNoSettings {
		t.Fatalf("directory = %+v, %v; want the user flagged as having no settings", dir, err)
	}
	r.newDevice(t, "aa:bb:cc:00:00:01")
	eq(t, states(r.events(t)), []string{"alice:suppressed" + ReasonUserNoSettings})

	// An email address alone isn't a setting: the user has to ask for it, and an admin has
	// to have chosen an SMTP Channel.
	if _, err := r.users.SetSettings(ctx, alice.ID, SettingsUpdate{UseEmail: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if dir, _ = r.users.Directory(ctx); dir[0].Problem != ReasonUserNoSettings {
		t.Errorf("a user who wants email with no SMTP Channel chosen is reachable: %+v", dir[0])
	}
}

func ptr[T any](v T) *T { return &v }

func TestAUserCanTurnARuleOffForThemselves(t *testing.T) {
	a, b := newSink(t, 200), newSink(t, 200)
	r := newUserRig(t, alice, bob)
	r.personalHook(t, alice.ID, "Alice's hook", a)
	r.personalHook(t, bob.ID, "Bob's hook", b)
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID), UserRecipient(bob.ID))
	ctx := context.Background()

	if _, err := r.users.SetSettings(ctx, bob.ID, SettingsUpdate{MutedRules: &[]string{string(TemplateNewDevice)}}); err != nil {
		t.Fatal(err)
	}
	r.newDevice(t, "aa:bb:cc:00:00:01")
	if len(a.titles()) != 1 || len(b.titles()) != 0 {
		t.Fatalf("alice got %d, bob got %d; want 1 and 0", len(a.titles()), len(b.titles()))
	}
	eq(t, states(r.events(t)), []string{"alice via Webhook:sent", "bob:suppressed" + ReasonUserOptedOut})

	if _, err := r.users.SetSettings(ctx, bob.ID, SettingsUpdate{MutedRules: &[]string{"no_such_rule"}}); err == nil {
		t.Error("a Rule that doesn't exist was accepted")
	}
}

func TestEmailGoesToTheUsersAddressThroughTheChosenSMTPChannel(t *testing.T) {
	smtp := startFakeSMTP(t, &fakeSMTP{})
	r := newUserRig(t, alice, bob)
	ctx := context.Background()
	st, err := r.m.Create(ctx, Input{Kind: "email", Name: "Mail", Enabled: true, Settings: emailSettings(smtp, "none")})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.users.SetEmailChannel(ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{alice.ID, bob.ID} {
		if _, err := r.users.SetSettings(ctx, id, SettingsUpdate{UseEmail: ptr(true)}); err != nil {
			t.Fatal(err)
		}
	}
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID), UserRecipient(bob.ID))
	r.newDevice(t, "aa:bb:cc:00:00:01")

	sent := smtp.sent()
	if len(sent) != 2 {
		t.Fatalf("the SMTP server took %d messages, want one for each user", len(sent))
	}
	got := []string{strings.Join(sent[0].To, ","), strings.Join(sent[1].To, ",")}
	if !(got[0] == alice.Email && got[1] == bob.Email) && !(got[0] == bob.Email && got[1] == alice.Email) {
		t.Errorf("recipients = %q; each message should go to one user's address, not the Channel's own", got)
	}

	// The Channel's own addresses aren't a user's: a user who didn't ask for email gets none.
	if _, err := r.users.SetSettings(ctx, bob.ID, SettingsUpdate{UseEmail: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	r.newDevice(t, "aa:bb:cc:00:00:02")
	if n := len(smtp.sent()); n != 3 {
		t.Errorf("the SMTP server took %d messages, want 3", n)
	}
}

func TestAUserWithAnEmptyAddressIsNeverSentToTheChannelsOwnAddresses(t *testing.T) {
	smtp := startFakeSMTP(t, &fakeSMTP{})
	noMail := Account{ID: "u-nomail", Username: "nomail"}
	r := newUserRig(t, noMail)
	ctx := context.Background()
	st, _ := r.m.Create(ctx, Input{Kind: "email", Name: "Mail", Enabled: true, Settings: emailSettings(smtp, "none")})
	_ = r.users.SetEmailChannel(ctx, st.ID)
	_, _ = r.users.SetSettings(ctx, noMail.ID, SettingsUpdate{UseEmail: ptr(true)})
	r.tell(t, string(TemplateNewDevice), UserRecipient(noMail.ID))
	r.newDevice(t, "aa:bb:cc:00:00:01")
	if n := len(smtp.sent()); n != 0 {
		t.Errorf("%d messages sent for a user with no address", n)
	}
}

func TestPersonalChannelsStayOutOfSharedPlaces(t *testing.T) {
	a := newSink(t, 200)
	r := newUserRig(t, alice)
	ctx := context.Background()
	hook := r.personalHook(t, alice.ID, "Alice's hook", a)

	if shared := r.m.ListFor(""); len(shared) != 0 {
		t.Errorf("the shared list holds a personal Channel: %+v", shared)
	}
	if own := r.m.ListFor(alice.ID); len(own) != 1 || own[0].ID != hook {
		t.Errorf("alice's list = %+v", own)
	}
	if err := r.m.Test(ctx, hook); !errors.Is(err, ErrNotFound) {
		t.Errorf("testing a personal Channel as a shared one: %v", err)
	}
	if _, err := r.m.Update(ctx, hook, Input{Name: "x", Enabled: true}); !errors.Is(err, ErrNotFound) {
		t.Errorf("updating a personal Channel as a shared one: %v", err)
	}
	if err := r.m.Delete(ctx, hook); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting a personal Channel as a shared one: %v", err)
	}
	if _, err := r.m.UpdateFor(ctx, bob.ID, hook, Input{Name: "x", Enabled: true}); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user updated alice's Channel: %v", err)
	}
	if _, err := r.m.CreateFor(ctx, alice.ID, Input{Kind: "email", Name: "Mail", Enabled: true, Settings: map[string]string{}}); err == nil {
		t.Error("a user added an SMTP Channel")
	}
	// A Rule can't name a personal Channel directly, only its owner.
	if _, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Recipients: &[]string{hook}}); err == nil {
		t.Error("a Rule named a personal Channel")
	}
	if _, err := r.eng.UpdateRule(ctx, string(TemplateNewDevice), RuleUpdate{Recipients: &[]string{UserRecipient("nobody")}}); err == nil {
		t.Error("a Rule named a user that doesn't exist")
	}
	// Seeding and a new Channel's first-Channel shortcut are about shared Channels.
	r.m.OnCreate(r.eng.ChannelAdded)
	r.personalHook(t, alice.ID, "Second", a)
	rules, _ := r.eng.Rules(ctx)
	for _, v := range rules {
		if len(v.Recipients) != 0 {
			t.Errorf("%s sends to %v after a personal Channel was added", v.ID, v.Recipients)
		}
	}
}

func TestDeletingAUserRemovesTheirPersonalChannels(t *testing.T) {
	a := newSink(t, 200)
	r := newUserRig(t, alice, bob)
	hook := r.personalHook(t, alice.ID, "Alice's hook", a)
	r.tell(t, string(TemplateNewDevice), UserRecipient(alice.ID))
	r.people.set(func(l []Account) []Account { return l[1:] })
	if err := r.users.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.m.List() {
		if c.ID == hook {
			t.Error("a deleted user's personal Channel is still there")
		}
	}
	rules, _ := r.eng.Rules(context.Background())
	for _, v := range rules {
		if v.ID == string(TemplateNewDevice) && len(v.Recipients) != 0 {
			t.Errorf("the Rule still names a deleted user: %v", v.Recipients)
		}
	}
	r.newDevice(t, "aa:bb:cc:00:00:01")
	if len(a.titles()) != 0 {
		t.Errorf("a deleted user got %q", a.titles())
	}
}

func TestReportsSendToUsers(t *testing.T) {
	ctx := context.Background()
	r := newReportRig(t, time.Date(2026, 12, 7, 7, 0, 0, 0, time.UTC), time.UTC)
	p := &people{list: []Account{alice, bob}}
	users := NewUsers(UsersOptions{Store: r.store, Channels: r.m, Accounts: p.accounts})
	if err := users.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := newSink(t, 200), newSink(t, 200)
	if _, err := r.m.CreateFor(ctx, alice.ID, Input{Kind: "webhook", Name: "A", Enabled: true, Settings: map[string]string{"url": a.srv.URL}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.CreateFor(ctx, bob.ID, Input{Kind: "webhook", Name: "B", Enabled: true, Settings: map[string]string{"url": b.srv.URL}}); err != nil {
		t.Fatal(err)
	}
	in := r.input()
	in.Recipients = []string{UserRecipient(alice.ID), UserRecipient(bob.ID), "user:nobody"}
	if _, err := r.rep.Create(ctx, in); err == nil {
		t.Fatal("a Report named a user that doesn't exist")
	}
	in.Recipients = []string{UserRecipient(alice.ID), UserRecipient(bob.ID)}
	if _, err := r.rep.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	// Bob is disabled before the Report goes out.
	p.set(func(l []Account) []Account { l[1].Disabled = true; return l })
	_ = users.Sync(ctx)
	r.clock.Advance(90 * time.Minute)
	for range 2 {
		if err := r.rep.Check(ctx, r.clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.titles()) != 1 || len(b.titles()) != 0 {
		t.Errorf("alice got %q and bob got %q; want one Report for alice and none for bob", a.titles(), b.titles())
	}
	views, _ := r.rep.List(ctx)
	if run := views[0].LastRun; run == nil || len(run.Items) != 2 {
		t.Fatalf("last run = %+v", views[0].LastRun)
	} else if got := run.Items[1]; got.State != "suppressed" || got.ChannelName != "bob" {
		t.Errorf("bob's item = %+v", got)
	}
}

// A personal Channel points wherever its owner likes, and its errors are shown to them,
// so they give the far end's status, never what it wrote.
func TestPersonalChannelErrorsLeaveOutTheReply(t *testing.T) {
	ctx := context.Background()
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("router admin page"))
	}))
	t.Cleanup(far.Close)
	r := newRig(t, "")
	in := Input{Kind: "webhook", Name: "Hook", Enabled: true, Settings: map[string]string{"url": far.URL}}
	shared, err := r.m.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := r.m.CreateFor(ctx, "user-1", in)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.m.Test(ctx, shared.ID); err == nil || !strings.Contains(err.Error(), "router admin page") {
		t.Errorf("shared Channel test: %v", err)
	}
	for name, err := range map[string]error{
		"test":       r.m.TestFor(ctx, "user-1", mine.ID),
		"test input": r.m.TestInputFor(ctx, "user-1", mine.ID, in),
		"send":       r.m.SendMessage(ctx, mine.ID, Message{Title: "t", Body: "b"}),
	} {
		if err == nil || !strings.Contains(err.Error(), "webhook: 403 Forbidden") || strings.Contains(err.Error(), "router admin page") {
			t.Errorf("personal Channel %s: %v", name, err)
		}
	}
}
