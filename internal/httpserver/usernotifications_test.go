package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/notify"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// notifyServer is a server with real Notification Channels, users as Recipients and an
// Engine, over the same Flow Store.
type notifyServer struct {
	*usersServer
	engine *notify.Engine
	users  *notify.Users
	chans  *notify.Manager
}

func newNotifyServer(t *testing.T, more ...func(*Options)) *notifyServer {
	t.Helper()
	ctx := context.Background()
	store, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	box, err := secret.LoadOrCreate(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	ns := &notifyServer{}
	// Personal Channels here reach the tests' local receivers.
	ns.chans = notify.New(notify.Options{Store: store, Box: box, Version: "test", PersonalClient: notify.NewClient()})
	ns.engine = notify.NewEngine(notify.EngineOptions{Store: store, Channels: ns.chans})
	ns.usersServer = newUsersServer(t, func(o *Options) {
		ns.users = notify.NewUsers(notify.UsersOptions{Store: store, Channels: ns.chans, Accounts: func(ctx context.Context) ([]notify.Account, error) {
			st := ns.usersServer.holder.Usable()
			if st == nil {
				return nil, io.ErrClosedPipe
			}
			list, err := st.ListUsers(ctx)
			out := make([]notify.Account, len(list))
			for i, u := range list {
				out[i] = notify.Account{ID: u.ID, Username: u.Username, Email: u.Email, Disabled: u.Disabled}
			}
			return out, err
		}})
		o.Notifications, o.NotificationUsers = ns.chans, ns.users
		for _, f := range more {
			f(o)
		}
	})
	return ns
}

// hook is a local webhook that counts what it is sent.
func hook(t *testing.T) (url string, count *atomic.Int32) {
	t.Helper()
	count = new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		count.Add(1)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, count
}

func channelBody(name, url string) string {
	return `{"kind":"webhook","name":"` + name + `","enabled":true,"settings":{"url":"` + url + `"}}`
}

func idOf(t *testing.T, body string) string {
	t.Helper()
	var st struct{ ID string }
	if err := json.Unmarshal([]byte(body), &st); err != nil || st.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return st.ID
}

func TestPersonalChannelsAreTheirOwnersAndAdminsOnly(t *testing.T) {
	s := newNotifyServer(t)
	url, _ := hook(t)
	alice, aliceID := s.signedIn("alice", "viewer")
	bob, _ := s.signedIn("bob", "viewer")
	op, _ := s.signedIn("op", "operator")

	w := alice.do("POST", "/api/me/notifications/channels", channelBody("Alice's topic", url))
	if w.Code != http.StatusOK {
		t.Fatalf("a viewer adding their own Channel: %d %s", w.Code, w.Body)
	}
	chID := idOf(t, w.Body.String())
	own := "/api/me/notifications/channels/" + chID

	// The owner sees it; the shared list never does, for anyone.
	if w := alice.do("GET", "/api/me/notifications", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Alice's topic") {
		t.Errorf("owner's settings: %d %s", w.Code, w.Body)
	}
	for name, c := range map[string]*client{"owner": alice, "other viewer": bob, "operator": op, "admin": s.admin} {
		if w := c.do("GET", "/api/notifications/channels", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Alice's topic") {
			t.Errorf("shared list as %s: %d %s", name, w.Code, w.Body)
		}
	}
	// Another viewer can't read it or change it, by any route.
	for _, call := range [][3]string{
		{"GET", "/api/users/" + aliceID + "/notifications", ""},
		{"PUT", "/api/users/" + aliceID + "/notifications", `{"useEmail":true}`},
		{"PUT", "/api/users/" + aliceID + "/notifications/channels/" + chID, channelBody("mine now", url)},
		{"DELETE", "/api/users/" + aliceID + "/notifications/channels/" + chID, ""},
		{"POST", "/api/users/" + aliceID + "/notifications/channels/" + chID + "/test", ""},
		{"PUT", "/api/notifications/channels/" + chID, channelBody("mine now", url)},
		{"DELETE", "/api/notifications/channels/" + chID, ""},
		{"POST", "/api/notifications/channels/" + chID + "/test", ""},
	} {
		if w := bob.do(call[0], call[1], call[2]); w.Code != http.StatusForbidden {
			t.Errorf("%s %s as another viewer: %d, want 403", call[0], call[1], w.Code)
		}
	}
	// Their own routes look Channels up by owner: someone else's is not found. Nor can an
	// operator, who may edit Rules, read it or reach it through the shared routes.
	for name, c := range map[string]*client{"other viewer": bob, "operator": op} {
		for _, call := range [][3]string{
			{"PUT", "/api/me/notifications/channels/" + chID, channelBody("mine now", url)},
			{"DELETE", "/api/me/notifications/channels/" + chID, ""},
			{"POST", "/api/me/notifications/channels/" + chID + "/test", ""},
		} {
			if w := c.do(call[0], call[1], call[2]); w.Code != http.StatusNotFound {
				t.Errorf("%s %s as %s: %d, want 404", call[0], call[1], name, w.Code)
			}
		}
		if w := c.do("GET", "/api/me/notifications", ""); strings.Contains(w.Body.String(), "Alice's topic") {
			t.Errorf("%s sees alice's Channel in their own settings: %s", name, w.Body)
		}
	}
	// A Channel is shared only if an admin made it: the operator's shared edit finds nothing.
	if w := op.do("PUT", "/api/notifications/channels/"+chID, channelBody("mine now", url)); w.Code != http.StatusForbidden {
		t.Errorf("operator editing through the shared route: %d, want 403", w.Code)
	}
	if w := s.admin.do("PUT", "/api/notifications/channels/"+chID, channelBody("mine now", url)); w.Code != http.StatusNotFound {
		t.Errorf("admin editing a personal Channel through the shared route: %d, want 404", w.Code)
	}
	// The owner and an admin can.
	if w := alice.do("PUT", own, channelBody("Renamed", url)); w.Code != http.StatusOK {
		t.Errorf("owner edit: %d %s", w.Code, w.Body)
	}
	if w := s.admin.do("GET", "/api/users/"+aliceID+"/notifications", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Renamed") {
		t.Errorf("admin read: %d %s", w.Code, w.Body)
	}
	if w := s.admin.do("POST", "/api/users/"+aliceID+"/notifications/channels/"+chID+"/test", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Errorf("admin test: %d %s", w.Code, w.Body)
	}
	// A user can't add an SMTP Channel for themselves.
	if w := alice.do("POST", "/api/me/notifications/channels", `{"kind":"email","name":"Mail","enabled":true,"settings":{}}`); w.Code != http.StatusBadRequest {
		t.Errorf("a user adding an SMTP Channel: %d %s", w.Code, w.Body)
	}
	if w := alice.do("DELETE", own, ""); w.Code != http.StatusNoContent {
		t.Errorf("owner delete: %d", w.Code)
	}
}

func TestDisablingAUserThroughTheAPIStopsTheirMessages(t *testing.T) {
	ctx := context.Background()
	s := newNotifyServer(t)
	aURL, a := hook(t)
	bURL, b := hook(t)
	alice, aliceID := s.signedIn("alice", "viewer")
	bob, bobID := s.signedIn("bob", "viewer")
	for c, u := range map[*client]string{alice: aURL, bob: bURL} {
		if w := c.do("POST", "/api/me/notifications/channels", channelBody("Mine", u)); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
	}
	// The Rules tab lists both, each with a working address.
	w := s.admin.do("GET", "/api/notifications/users", "")
	if w.Code != http.StatusOK || strings.Count(w.Body.String(), `"problem"`) != 1 {
		t.Errorf("directory: %d %s", w.Code, w.Body)
	}
	recipients := []string{notify.UserRecipient(aliceID), notify.UserRecipient(bobID)}
	on := true
	if err := s.engine.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine.UpdateRule(ctx, "new_device", notify.RuleUpdate{Enabled: &on, Recipients: &recipients}); err != nil {
		t.Fatal(err)
	}
	emit := func(mac string) {
		t.Helper()
		if err := s.engine.Emit(ctx, notify.Event{Rule: "new_device", Kind: notify.KindNewDevice, Subject: mac,
			Data: notify.NewDeviceData{Device: notify.DeviceRef{MAC: mac, Name: "Phone"}}}); err != nil {
			t.Fatal(err)
		}
		s.engine.Deliver(ctx)
	}
	emit("aa:bb:cc:00:00:01")
	if a.Load() != 1 || b.Load() != 1 {
		t.Fatalf("alice got %d and bob got %d, want 1 each", a.Load(), b.Load())
	}

	if w := s.admin.do("PUT", "/api/users/"+bobID, `{"disabled":true}`); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	emit("aa:bb:cc:00:00:02")
	if a.Load() != 2 || b.Load() != 1 {
		t.Errorf("after disabling bob, alice got %d and bob got %d; want 2 and 1", a.Load(), b.Load())
	}

	// The App Store goes down; sending to users doesn't depend on it.
	s.holder.Get().Close()
	if w := alice.do("GET", "/api/me", ""); w.Code == http.StatusOK {
		t.Log("the session is still served from a cache; the App Store is closed")
	}
	emit("aa:bb:cc:00:00:03")
	if a.Load() != 3 {
		t.Errorf("alice got %d messages with the App Store down, want 3", a.Load())
	}
}

func TestUserTurnsARuleOffForThemselvesThroughTheAPI(t *testing.T) {
	ctx := context.Background()
	s := newNotifyServer(t)
	url, got := hook(t)
	alice, aliceID := s.signedIn("alice", "viewer")
	if w := alice.do("POST", "/api/me/notifications/channels", channelBody("Mine", url)); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	_ = s.engine.Seed(ctx)
	recipients := []string{notify.UserRecipient(aliceID)}
	on := true
	_, _ = s.engine.UpdateRule(ctx, "new_device", notify.RuleUpdate{Enabled: &on, Recipients: &recipients})

	if w := alice.do("PUT", "/api/me/notifications", `{"mutedRules":["new_device"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mutedRules":["new_device"]`) {
		t.Fatalf("mute: %d %s", w.Code, w.Body)
	}
	if w := alice.do("PUT", "/api/me/notifications", `{"mutedRules":["nope"]}`); w.Code != http.StatusBadRequest {
		t.Errorf("an unknown Rule: %d", w.Code)
	}
	_ = s.engine.Emit(ctx, notify.Event{Rule: "new_device", Kind: notify.KindNewDevice, Subject: "aa:bb:cc:00:00:01",
		Data: notify.NewDeviceData{Device: notify.DeviceRef{MAC: "aa:bb:cc:00:00:01"}}})
	s.engine.Deliver(ctx)
	if got.Load() != 0 {
		t.Errorf("a Rule the user turned off for themselves sent %d messages", got.Load())
	}
	// Their email address on the profile reaches the copy.
	if w := alice.do("PUT", "/api/me", `{"email":"alice@example.org"}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if w := alice.do("GET", "/api/me/notifications", ""); !strings.Contains(w.Body.String(), `"address":"alice@example.org"`) {
		t.Errorf("the copy lacks the new address: %s", w.Body)
	}
}

// Someone who can change neither Rules nor Channels sees which shared Channels there are,
// not where they send or what the far end answered.
func TestSharedChannelSettingsNeedRulesOrChannelsWrite(t *testing.T) {
	const reply = "far end reply: 403 token expired"
	failed := []notify.DeliveryView{{Channel: "c1", ChannelName: "Ops", State: "failed", Error: reply}}
	log := fakeLog{page: notify.EventPage{Events: []notify.EventView{{ID: "e1", Deliveries: failed}}, Total: 1}}
	reports := fakeReports{list: []notify.ReportView{{ID: "r1", LastRun: &notify.RunView{Items: []notify.RunItem{{Channel: "c1", State: "failed", Error: reply, Diagnosis: &diagnosis.Diagnosis{Code: diagnosis.Unknown, Raw: reply}}}}}}}
	s := newNotifyServer(t, func(o *Options) { o.NotificationLog, o.Reports = log, reports })
	far, _ := hook(t)
	w := s.admin.do("POST", "/api/notifications/channels", channelBody("Ops", far+"/hooks/path-token"))
	if w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	id := idOf(t, w.Body.String())
	w = s.admin.do("POST", "/api/notifications/channels", `{"kind":"ntfy","name":"Phones","enabled":true,"settings":{"server":"`+far+`"},"secrets":{"topic":"private-topic"}}`)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "private-topic") || !strings.Contains(w.Body.String(), `"secretsSet":["topic"]`) {
		t.Fatalf("add ntfy with its topic sealed: %d %s", w.Code, w.Body)
	}
	s.admin.do("POST", "/api/notifications/channels/"+id+"/test", "")

	keys := func(c *client, headers ...string) []string {
		t.Helper()
		var list []map[string]any
		w := c.do("GET", "/api/notifications/channels", "", headers...)
		if err := json.Unmarshal(w.Body.Bytes(), &list); w.Code != http.StatusOK || err != nil || len(list) != 2 {
			t.Fatalf("list: %d %s", w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "private-topic") {
			t.Errorf("the list carries the ntfy topic: %s", w.Body)
		}
		var out []string
		for k := range list[0] {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	viewer, _ := s.signedIn("vera", "viewer")
	if got := strings.Join(keys(viewer), " "); got != "enabled failing id kind kindName name testedAt" {
		t.Errorf("a viewer sees %s", got)
	}
	readOnly, _ := issue(t, s.admin, "read only", "30d", "read")
	if got := strings.Join(keys(&client{t: t, h: s.h}, "Authorization", "Bearer "+readOnly), " "); got != "enabled failing id kind kindName name testedAt" {
		t.Errorf("a read-only token sees %s", got)
	}
	op, _ := s.signedIn("olga", "operator")

	// A Channel whose test failed shows as failing to a viewer, without the reason.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "secret-reason", http.StatusInternalServerError)
	}))
	defer down.Close()
	w = s.admin.do("POST", "/api/notifications/channels", channelBody("Down", down.URL+"/hooks/x"))
	if w.Code != http.StatusOK {
		t.Fatalf("add down: %d %s", w.Code, w.Body)
	}
	downID := idOf(t, w.Body.String())
	s.admin.do("POST", "/api/notifications/channels/"+downID+"/test", "")
	w = viewer.do("GET", "/api/notifications/channels", "")
	if !strings.Contains(w.Body.String(), `"failing":true`) || strings.Contains(w.Body.String(), "secret-reason") || strings.Contains(w.Body.String(), "lastTest") {
		t.Errorf("a viewer sees a failing Channel as: %s", w.Body)
	}
	s.admin.do("DELETE", "/api/notifications/channels/"+downID, "")
	for name, c := range map[string]*client{"operator": op, "admin": s.admin} {
		if got := keys(c); !slices.Contains(got, "settings") || !slices.Contains(got, "lastTest") {
			t.Errorf("%s sees %v", name, got)
		}
	}

	// What a far end answered a delivery is shown to the same people; the rest see only
	// that it failed.
	for _, path := range []string{"/api/notifications/events", "/api/notifications/reports"} {
		for name, c := range map[string]*client{"viewer": viewer, "operator": op, "admin": s.admin} {
			w := c.do("GET", path, "")
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"failed"`) {
				t.Fatalf("%s as %s: %d %s", path, name, w.Code, w.Body)
			}
			if shown := strings.Contains(w.Body.String(), reply); shown != (c != viewer) {
				t.Errorf("%s as %s shows the reply: %v", path, name, shown)
			}
		}
	}
}

type fakeLog struct {
	NotificationLog
	page notify.EventPage
}

func (f fakeLog) Events(context.Context, notify.EventQuery, notify.LinkAccess) (notify.EventPage, error) {
	// A copy, so a handler that changes the page changes no other request's.
	p := f.page
	p.Events = slices.Clone(p.Events)
	for i := range p.Events {
		p.Events[i].Deliveries = slices.Clone(p.Events[i].Deliveries)
	}
	return p, nil
}

type fakeReports struct {
	NotificationReports
	list []notify.ReportView
}

func (f fakeReports) List(context.Context) ([]notify.ReportView, error) {
	out := slices.Clone(f.list)
	for i := range out {
		if out[i].LastRun != nil {
			run := *out[i].LastRun
			run.Items = slices.Clone(run.Items)
			out[i].LastRun = &run
		}
	}
	return out, nil
}

// Where a user's messages go is changed only from a signed-in session, never with an API
// token, as with two-factor settings.
func TestTokensCantChangeWhereMessagesGo(t *testing.T) {
	s := newNotifyServer(t)
	url, got := hook(t)
	vera, veraID := s.signedIn("vera", "viewer")
	w := vera.do("POST", "/api/me/notifications/channels", channelBody("Mine", url))
	if w.Code != http.StatusOK {
		t.Fatalf("a session adding a personal Channel: %d %s", w.Code, w.Body)
	}
	own := idOf(t, w.Body.String())
	prefs, _ := issue(t, vera, "prefs", "30d", "read", "preferences:write")
	admin, _ := issue(t, s.admin, "admin", "30d", "read", "users:admin")
	for _, call := range []struct{ token, method, path, body string }{
		{prefs, "POST", "/api/me/notifications/channels", channelBody("Elsewhere", url)},
		{prefs, "PUT", "/api/me/notifications/channels/" + own, channelBody("Elsewhere", url+"/x")},
		{prefs, "PUT", "/api/me", `{"email":"someone@example.org"}`},
		{admin, "POST", "/api/users/" + veraID + "/notifications/channels", channelBody("Elsewhere", url)},
		{admin, "PUT", "/api/users/" + veraID + "/notifications/channels/" + own, channelBody("Elsewhere", url+"/x")},
	} {
		if code := s.withToken(call.token, call.method, call.path, call.body); code != http.StatusForbidden {
			t.Errorf("%s %s with a token: %d, want 403", call.method, call.path, code)
		}
	}
	w = vera.do("GET", "/api/me/notifications", "")
	if strings.Contains(w.Body.String(), "Elsewhere") || strings.Contains(w.Body.String(), "someone@example.org") {
		t.Errorf("a token changed the settings: %s", w.Body)
	}
	// Reading, muting and testing still work with a token.
	if code := s.withToken(prefs, "GET", "/api/me/notifications", ""); code != http.StatusOK {
		t.Errorf("reading with a token: %d", code)
	}
	if code := s.withToken(prefs, "POST", "/api/me/notifications/channels/"+own+"/test", ""); code != http.StatusOK || got.Load() != 1 {
		t.Errorf("testing with a token: %d, %d sent", code, got.Load())
	}
	// A session still changes them.
	if w := vera.do("PUT", "/api/me", `{"email":"vera@example.org"}`); w.Code != http.StatusOK {
		t.Errorf("a session changing the email: %d %s", w.Code, w.Body)
	}
}
