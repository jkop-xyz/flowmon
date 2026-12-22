package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/sso"
)

// auditEntries reads the audit log through the API, newest first.
func auditEntries(t *testing.T, c *client, query string) []auditEntryJSON {
	t.Helper()
	w := c.do("GET", "/api/audit?limit=500"+query, "")
	if w.Code != http.StatusOK {
		t.Fatalf("audit log: %d %s", w.Code, w.Body.String())
	}
	var got struct{ Entries []auditEntryJSON }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got.Entries
}

// find returns the newest entry with the action and target, or fails.
func find(t *testing.T, entries []auditEntryJSON, action, target string) auditEntryJSON {
	t.Helper()
	for _, e := range entries {
		if e.Action == action && e.Target == target {
			return e
		}
	}
	t.Fatalf("no audit entry for %q on %q in %+v", action, target, entries)
	return auditEntryJSON{}
}

// Every write route in the registry leaves an entry when it succeeds, and reads leave
// none, with no code in the route itself: the router does it. Queries, POSTs that only
// compute a preview, leave none either.
func TestEveryWriteRouteLeavesAnAuditEntry(t *testing.T) {
	s := newUsersServer(t)
	stub := newRouter(s.rt.audit)
	var want []string
	writes := 0
	for _, route := range s.rt.routes {
		method, _, found := strings.Cut(route.Pattern, " ")
		if !found {
			continue
		}
		ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
		if route.Query {
			stub.handleQuery(route.Permission, route.Pattern, ok)
			continue
		}
		stub.handle(route.Permission, route.Pattern, ok)
		if method != "GET" {
			writes++
			want = append(want, auditRoute(route.Permission, route.Pattern).action)
		}
	}
	if writes < 40 {
		t.Fatalf("only %d write routes; the walk would prove little", writes)
	}
	s.now = s.now.Add(time.Minute).Truncate(time.Second) // the walk's entries are the only ones at this time
	walkStart := s.now

	c := &client{t: t, h: requireSession(stub.mux, s.opts), cookies: s.admin.cookies}
	var got []string
	for _, route := range s.rt.routes {
		method, path, found := strings.Cut(route.Pattern, " ")
		if !found {
			continue
		}
		path = strings.NewReplacer("{address}", "192.0.2.1", "{mac}", "aa:bb:cc:dd:ee:ff", "{id}", "7", "{protocol}", "6", "{port}", "80",
			"{index}", "1", "{subject}", "aa:bb:cc:dd:ee:ff", "{tokenId}", "9").Replace(path)
		if w := c.do(method, path, ""); w.Code != http.StatusNoContent {
			t.Fatalf("%s: %d %s", route.Pattern, w.Code, w.Body.String())
		}
	}
	for _, e := range auditEntries(t, s.admin, "") {
		if e.At.Before(walkStart) {
			continue
		}
		got = append(got, e.Action)
		if e.Username != "admin" || e.ClientIP != "192.0.2.44" {
			t.Errorf("%s: actor %q from %q", e.Action, e.Username, e.ClientIP)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("entries %v\nwant    %v", got, want)
	}
}

func TestAuditRouteNamesActionAndTarget(t *testing.T) {
	for _, tc := range []struct {
		perm            auth.Permission
		pattern         string
		action, kind, p string
	}{
		{auth.ExportersWrite, "POST /api/exporters/{address}/approve", "exporters:write approve", "exporters", "address"},
		{auth.ExportersWrite, "PUT /api/exporters/{address}/classification", "exporters:write update classification", "exporters", "address"},
		{auth.UsersAdmin, "PUT /api/users/{id}", "users:admin update", "users", "id"},
		{auth.UsersAdmin, "POST /api/users", "users:admin create", "users", ""},
		{auth.SettingsWrite, "POST /api/geoip/refresh", "settings:write refresh", "geoip", ""},
		{auth.ChannelsWrite, "POST /api/notifications/channels/test", "channels:write test", "notifications/channels", ""},
		{auth.PreferencesWrite, "DELETE /api/me/tokens/{tokenId}", "preferences:write delete", "me/tokens", "tokenId"},
	} {
		got := auditRoute(tc.perm, tc.pattern)
		if got.action != tc.action || got.kind != tc.kind || got.param != tc.p {
			t.Errorf("%s: %+v, want %s %s %s", tc.pattern, got, tc.action, tc.kind, tc.p)
		}
	}
}

func TestAuditRecordsSignInsTokensAndRoleChanges(t *testing.T) {
	s := newUsersServer(t)

	// A failed sign-in names the username tried, from the client's address.
	if _, code := s.login("mallory", "wrong-password-xyz"); code != http.StatusUnauthorized {
		t.Fatalf("login: %d", code)
	}
	id := s.addUser("pat", "viewer", "one-time password")
	if w := s.admin.do("PUT", "/api/users/"+id, `{"role":"operator"}`); w.Code != http.StatusOK {
		t.Fatalf("role change: %d %s", w.Code, w.Body.String())
	}
	s.now = s.now.Add(time.Second) // newest first needs distinct times
	if w := s.admin.do("PUT", "/api/users/"+id, `{"disabled":true}`); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body.String())
	}
	if w := s.admin.do("POST", "/api/users/"+id+"/password", `{"password":"another one-time one"}`); w.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", w.Code, w.Body.String())
	}

	secret, tokenID := issue(t, s.admin, "grafana", "30d", "read", "preferences:write")
	if code := s.withToken(secret, "PUT", "/api/me/overview-layout", `{"sections":[{"id":"load","hidden":false}]}`); code != http.StatusOK {
		t.Fatalf("write with token: %d", code)
	}
	if w := s.admin.do("DELETE", "/api/me/tokens/"+tokenID, ""); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d", w.Code)
	}
	if w := s.admin.do("POST", "/api/auth/logout", ""); w.Code != http.StatusOK {
		t.Fatalf("logout: %d", w.Code)
	}
	s.admin, _ = s.login("admin", goodPassword)
	all := auditEntries(t, s.admin, "")

	failed := find(t, all, "auth login", "")
	for _, e := range all {
		if e.Action == "auth login" && e.Outcome == "failed" {
			failed = e
		}
	}
	if failed.Username != "mallory" || failed.Outcome != "failed" || failed.ClientIP != "192.0.2.44" {
		t.Errorf("failed sign-in: %+v", failed)
	}
	if e := find(t, all, "users:admin update", "pat"); e.Username != "admin" || e.Summary != "disabled: false → true" {
		t.Errorf("disable: %+v", e)
	}
	roleChange := false
	for _, e := range all {
		if e.Action == "users:admin update" && e.Target == "pat" && e.Summary == "role: viewer → operator" {
			roleChange = true
		}
	}
	if !roleChange {
		t.Errorf("no role change entry in %+v", all)
	}
	if e := find(t, all, "users:admin create", "pat"); !strings.Contains(e.Summary, "viewer") {
		t.Errorf("create user: %+v", e)
	}
	if e := find(t, all, "users:admin password", "pat"); !strings.Contains(e.Summary, "password reset") {
		t.Errorf("reset: %+v", e)
	}
	created := find(t, all, "preferences:write create", "grafana")
	if created.Username != "admin" || created.TokenName != "" || !strings.Contains(created.Summary, `"grafana"`) {
		t.Errorf("token created: %+v", created)
	}
	viaToken := find(t, all, "preferences:write update", "")
	if viaToken.Username != "admin" || viaToken.TokenName != "grafana" || viaToken.TokenID != tokenID || viaToken.Summary != "fields: sections" {
		t.Errorf("write with a token: %+v", viaToken)
	}
	if e := find(t, all, "preferences:write delete", "grafana"); !strings.Contains(e.Summary, `"grafana"`) {
		t.Errorf("token revoked: %+v", e)
	}
	find(t, all, "auth logout", "")
	find(t, all, "setup admin", "admin")

	// Filters.
	if got := auditEntries(t, s.admin, "&user=mallory"); len(got) != 1 {
		t.Errorf("user filter: %d entries", len(got))
	}
	if got := auditEntries(t, s.admin, "&target=PAT&action=users:admin"); len(got) != 4 {
		t.Errorf("target and action filter: %d entries", len(got))
	}
	if got := auditEntries(t, s.admin, "&from="+url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))); len(got) != 0 {
		t.Errorf("time filter: %d entries", len(got))
	}
}

func TestAuditLogIsForAdmins(t *testing.T) {
	s := newUsersServer(t)
	c, id := s.signedIn("ola", "operator")
	_ = id
	for _, path := range []string{"/api/audit", "/api/audit/export"} {
		if w := c.do("GET", path, ""); w.Code != http.StatusForbidden {
			t.Errorf("%s as operator: %d", path, w.Code)
		}
	}
	if w := c.do("PUT", "/api/audit/retention", `{"days":30}`); w.Code != http.StatusForbidden {
		t.Errorf("retention as operator: %d", w.Code)
	}
}

func TestAuditExportIsCSVAndSafeInASpreadsheet(t *testing.T) {
	s := newUsersServer(t)
	s.login("=cmd|calc", "nope")
	w := s.admin.do("GET", "/api/audit/export?user="+url.QueryEscape("=cmd|calc"), "")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "time,user,") || !strings.Contains(lines[1], `'=cmd|calc`) {
		t.Errorf("csv:\n%s", w.Body.String())
	}
}

func TestAuditRetentionIsASetting(t *testing.T) {
	s := newUsersServer(t)
	if w := s.admin.do("PUT", "/api/audit/retention", `{"days":0}`); w.Code != http.StatusBadRequest {
		t.Errorf("0 days: %d", w.Code)
	}
	if w := s.admin.do("PUT", "/api/audit/retention", `{"days":30}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d %s", w.Code, w.Body.String())
	}
	if w := s.admin.do("GET", "/api/audit", ""); !strings.Contains(w.Body.String(), `"retentionDays":30`) {
		t.Errorf("%s", w.Body.String())
	}
	if e := find(t, auditEntries(t, s.admin, ""), "users:admin update", ""); e.Summary != "retention: 30 days" {
		t.Errorf("%+v", e)
	}
}

// Entries go by whole UTC days once past the retention.
func TestExpireAuditDeletesByDay(t *testing.T) {
	s := newUsersServer(t)
	st := s.holder.Get()
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{now.AddDate(0, 0, -366).Add(2 * time.Hour), now.AddDate(0, 0, -365).Add(-16 * time.Hour), now.AddDate(0, 0, -365).Add(-14 * time.Hour), now} {
		if err := st.AppendAudit(ctx, appstore.AuditEntry{At: at, Username: "old", Action: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.ExpireAudit(ctx, now); err != nil || n != 2 {
		t.Errorf("deleted %d, %v; want the two from before the day 365 days back", n, err)
	}
	if got, _ := st.ListAudit(ctx, appstore.AuditFilter{Username: "old"}); len(got) != 2 {
		t.Errorf("%d left", len(got))
	}
}

// A failed write is logged and counted, not dropped without a trace.
func TestAuditCountsWriteFailures(t *testing.T) {
	s := newUsersServer(t)
	s.holder.Get().Close()
	a := &auditLog{opts: Options{AppStore: s.holder, Logger: slog.New(slog.DiscardHandler), Now: time.Now}}
	r, _ := http.NewRequest("POST", "/api/x", nil)
	a.record(r, appstore.AuditEntry{Username: "admin", Action: "x"})
	if a.failures.Load() != 1 {
		t.Errorf("failures = %d", a.failures.Load())
	}
}

// No secret value reaches the audit table: passwords, token secrets, the OIDC client
// secret and a Channel's secret fields, whichever way they were sent.
func TestAuditNeverHoldsSecrets(t *testing.T) {
	e := newSSOEnv(t, nil)
	admin := e.browser()
	admin.login("admin")
	const (
		typedPassword = "typed-wrong-pw-5Fk2"
		newUserPW     = "one-time-pw-8Hq1"
		resetPW       = "reset-pw-3Zt9-xx"
		ownPW         = "own-new-pw-7Lm4-yy"
		clientSecret  = "oidc-client-secret-9Pw3"
		channelSecret = "bot-token-4Rv8-secret"
	)
	b := e.browser()
	b.do("POST", "/api/auth/login", `{"username":"admin","password":"`+typedPassword+`"}`)
	b.do("POST", "/api/auth/login", `{"username":"`+typedPassword+`","password":"x"}`) // a password typed into the username box
	w := admin.do("POST", "/api/users", `{"username":"sam","role":"viewer","password":"`+newUserPW+`"}`)
	id := between(w.Body.String(), `"id":"`, `"`)
	admin.do("POST", "/api/users/"+id+"/password", `{"password":"`+resetPW+`"}`)
	admin.do("PUT", "/api/settings/sso", `{"issuer":"`+e.idp.srv.URL+`","clientId":"`+testClientID+`","clientSecret":"`+clientSecret+`"}`)
	admin.do("POST", "/api/notifications/channels", `{"kind":"telegram","name":"t","botToken":"`+channelSecret+`","password":"`+channelSecret+`"}`)
	w = admin.do("POST", "/api/me/tokens", `{"name":"ci","expiry":"30d","permissions":["read"]}`)
	tokenSecret := between(w.Body.String(), `"secret":"`, `"`)
	if !strings.HasPrefix(tokenSecret, "fmt_") {
		t.Fatalf("token: %d %s", w.Code, w.Body.String())
	}
	admin.do("POST", "/api/me/password", `{"currentPassword":"long enough password","newPassword":"`+ownPW+`"}`)

	list, err := e.store.ListAudit(context.Background(), appstore.AuditFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 6 {
		t.Fatalf("only %d entries; the test would prove little: %+v", len(list), list)
	}
	secrets := []string{newUserPW, resetPW, ownPW, clientSecret, channelSecret, tokenSecret, tokenSecret[4:], "long enough password"}
	for _, e := range list {
		row := strings.Join([]string{e.ID, e.UserID, e.Username, e.TokenID, e.TokenName, e.ClientIP, e.Action, e.TargetKind, e.Target, e.Summary, e.Outcome}, "\n")
		for _, secret := range secrets {
			if strings.Contains(row, secret) {
				t.Errorf("entry holds a secret %q: %+v", secret, e)
			}
		}
	}
}

func TestAuditRecordsSingleSignOnAndRoleSync(t *testing.T) {
	e := newSSOEnv(t, func(c *sso.Config) { c.AdminGroup, c.OperatorGroup, c.ViewerGroup, c.CreateUsers = "a", "o", "v", true })
	b := e.browser()
	e.signIn(b, map[string]any{"sub": "sub-kim", "preferred_username": "kim", "groups": []string{"v"}})
	e.signIn(b, map[string]any{"sub": "sub-kim", "preferred_username": "kim", "groups": []string{"o"}})
	e.signIn(b, map[string]any{"sub": "sub-nobody", "preferred_username": "nobody", "groups": []string{"other"}})

	admin := e.browser()
	admin.login("admin")
	h := &client{t: t, h: e.h}
	for _, c := range admin.cookies {
		h.cookies = append(h.cookies, c)
	}
	all := auditEntries(t, h, "")
	var signIn auditEntryJSON
	for _, entry := range all {
		if entry.Action == "auth login" && entry.Username == "kim" {
			signIn = entry
		}
	}
	if signIn.Username != "kim" || signIn.Summary != "signed in with single sign-on" || signIn.ClientIP != "192.168.88.44" {
		t.Errorf("sign-in: %+v", signIn)
	}
	find(t, all, "auth sso account", "kim")
	var summaries []string
	for _, entry := range all {
		if entry.Action == "auth sso account" {
			summaries = append(summaries, entry.Summary)
		}
	}
	if !slices.Contains(summaries, "role: viewer → operator") || !slices.Contains(summaries, "account created with role viewer") {
		t.Errorf("sso account changes: %v", summaries)
	}
	refused := false
	for _, entry := range all {
		refused = refused || (entry.Outcome == "failed" && strings.HasPrefix(entry.Summary, "single sign-on:"))
	}
	if !refused {
		t.Errorf("the refused sign-in left no entry: %+v", all)
	}
}

// kind=change leaves out signing in and out and failed requests, so "Last change" in
// Settings is the last thing someone changed.
func TestAuditChangesLeaveOutSignIns(t *testing.T) {
	s := newUsersServer(t)
	s.now = s.now.Add(time.Second)
	s.addUser("pat", "viewer", "one-time password")
	s.now = s.now.Add(time.Second)
	if _, code := s.login("mallory", "wrong-password-xyz"); code != http.StatusUnauthorized {
		t.Fatalf("login: %d", code)
	}
	if w := s.admin.do("POST", "/api/auth/logout", ""); w.Code != http.StatusOK {
		t.Fatalf("logout: %d", w.Code)
	}
	s.now = s.now.Add(time.Second)
	s.admin, _ = s.login("admin", goodPassword)

	if all := auditEntries(t, s.admin, ""); all[0].Action != "auth login" {
		t.Fatalf("newest entry = %+v, want the sign-in", all[0])
	}
	changes := auditEntries(t, s.admin, "&kind=change")
	if len(changes) == 0 || changes[0].Action != "users:admin create" || changes[0].Target != "pat" {
		t.Errorf("newest change = %+v, want pat being added", changes)
	}
	for _, e := range changes {
		if slices.Contains(appstore.SessionActions, e.Action) || e.Outcome != appstore.AuditOK {
			t.Errorf("a change list holds %+v", e)
		}
	}
	if w := s.admin.do("GET", "/api/audit?kind=everything", ""); w.Code != http.StatusBadRequest {
		t.Errorf("kind=everything: %d, want 400", w.Code)
	}
}
