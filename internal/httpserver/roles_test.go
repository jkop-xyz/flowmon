package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/exporters"
	"github.com/jkop-xyz/flowmon/internal/interfaces"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/setup"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storetest"
)

// writePermissions is what each route that isn't plain reading needs, written down
// separately from the registrations so a wrong choice there fails. Every other route
// needs Read.
var writePermissions = map[string]auth.Permission{
	"GET /api/audit":                                             auth.UsersAdmin,
	"GET /api/audit/export":                                      auth.UsersAdmin,
	"PUT /api/audit/retention":                                   auth.UsersAdmin,
	"PUT /api/device-labels/{mac}":                               auth.LabelsWrite,
	"POST /api/devices/{mac}/merge":                              auth.LabelsWrite,
	"DELETE /api/devices/{mac}/merge":                            auth.LabelsWrite,
	"DELETE /api/exporters/{address}":                            auth.ExportersWrite,
	"POST /api/exporters/{address}/approve":                      auth.ExportersWrite,
	"PUT /api/exporters/{address}/classification":                auth.ExportersWrite,
	"DELETE /api/exporters/{address}/classification-changes":     auth.ExportersWrite,
	"PUT /api/exporters/{address}/counting":                      auth.ExportersWrite,
	"POST /api/exporters/{address}/ignore":                       auth.ExportersWrite,
	"POST /api/exporters/{address}/receive":                      auth.ExportersWrite,
	"PUT /api/exporters/{address}/interfaces/{index}":            auth.ExportersWrite,
	"POST /api/exporters/{address}/reprocess":                    auth.ExportersWrite,
	"PUT /api/exporters/{address}/sampling":                      auth.ExportersWrite,
	"PUT /api/geoip":                                             auth.SettingsWrite,
	"POST /api/geoip/refresh":                                    auth.SettingsWrite,
	"POST /api/host-labels":                                      auth.LabelsWrite,
	"PUT /api/host-labels/{id}":                                  auth.LabelsWrite,
	"DELETE /api/host-labels/{id}":                               auth.LabelsWrite,
	"PUT /api/me/overview-layout":                                auth.PreferencesWrite,
	"DELETE /api/me/overview-layout":                             auth.PreferencesWrite,
	"PUT /api/me/getting-started":                                auth.PreferencesWrite,
	"POST /api/notifications/channels":                           auth.ChannelsWrite,
	"PUT /api/notifications/channels/{id}":                       auth.ChannelsWrite,
	"DELETE /api/notifications/channels/{id}":                    auth.ChannelsWrite,
	"POST /api/notifications/channels/test":                      auth.ChannelsWrite,
	"POST /api/notifications/channels/{id}/test":                 auth.ChannelsWrite,
	"GET /api/users":                                             auth.UsersAdmin,
	"POST /api/users":                                            auth.UsersAdmin,
	"PUT /api/users/{id}":                                        auth.UsersAdmin,
	"POST /api/users/{id}/password":                              auth.UsersAdmin,
	"DELETE /api/users/{id}":                                     auth.UsersAdmin,
	"GET /api/users/{id}/tokens":                                 auth.UsersAdmin,
	"DELETE /api/users/{id}/tokens/{tokenId}":                    auth.UsersAdmin,
	"POST /api/me/2fa/setup":                                     auth.PreferencesWrite,
	"POST /api/me/2fa/enable":                                    auth.PreferencesWrite,
	"POST /api/me/2fa/disable":                                   auth.PreferencesWrite,
	"POST /api/me/2fa/recovery-codes":                            auth.PreferencesWrite,
	"DELETE /api/users/{id}/2fa":                                 auth.UsersAdmin,
	"GET /api/settings/two-factor":                               auth.UsersAdmin,
	"PUT /api/settings/two-factor":                               auth.UsersAdmin,
	"POST /api/me/tokens":                                        auth.PreferencesWrite,
	"DELETE /api/me/tokens/{tokenId}":                            auth.PreferencesWrite,
	"PUT /api/me":                                                auth.PreferencesWrite,
	"POST /api/me/password":                                      auth.PreferencesWrite,
	"DELETE /api/me/sessions":                                    auth.PreferencesWrite,
	"DELETE /api/me/sessions/{id}":                               auth.PreferencesWrite,
	"PUT /api/notifications/rules/{id}":                          auth.RulesWrite,
	"POST /api/notifications/rules":                              auth.RulesWrite,
	"POST /api/notifications/rules/preview":                      auth.RulesWrite,
	"POST /api/notifications/rules/{id}/message/preview":         auth.RulesWrite,
	"DELETE /api/notifications/rules/{id}":                       auth.RulesWrite,
	"POST /api/notifications/reports":                            auth.RulesWrite,
	"PUT /api/notifications/reports/{id}":                        auth.RulesWrite,
	"DELETE /api/notifications/reports/{id}":                     auth.RulesWrite,
	"POST /api/notifications/reports/preview":                    auth.RulesWrite,
	"POST /api/notifications/reports/{id}/send":                  auth.RulesWrite,
	"POST /api/notifications/mutes":                              auth.NotificationsMute,
	"DELETE /api/notifications/mutes/{subject}":                  auth.NotificationsMute,
	"PUT /api/notifications/user-email":                          auth.ChannelsWrite,
	"PUT /api/me/notifications":                                  auth.PreferencesWrite,
	"POST /api/me/notifications/channels":                        auth.PreferencesWrite,
	"PUT /api/me/notifications/channels/{channel}":               auth.PreferencesWrite,
	"DELETE /api/me/notifications/channels/{channel}":            auth.PreferencesWrite,
	"POST /api/me/notifications/channels/test":                   auth.PreferencesWrite,
	"POST /api/me/notifications/channels/{channel}/test":         auth.PreferencesWrite,
	"GET /api/users/{id}/notifications":                          auth.UsersAdmin,
	"PUT /api/users/{id}/notifications":                          auth.UsersAdmin,
	"POST /api/users/{id}/notifications/channels":                auth.UsersAdmin,
	"PUT /api/users/{id}/notifications/channels/{channel}":       auth.UsersAdmin,
	"DELETE /api/users/{id}/notifications/channels/{channel}":    auth.UsersAdmin,
	"POST /api/users/{id}/notifications/channels/test":           auth.UsersAdmin,
	"POST /api/users/{id}/notifications/channels/{channel}/test": auth.UsersAdmin,
	"PUT /api/service-names/{protocol}/{port}":                   auth.LabelsWrite,
	"DELETE /api/service-names/{protocol}/{port}":                auth.LabelsWrite,
	"PUT /api/settings":                                          auth.SettingsWrite,
	"GET /api/settings/sso":                                      auth.UsersAdmin,
	"PUT /api/settings/sso":                                      auth.UsersAdmin,
	"POST /api/me/sso/link":                                      auth.PreferencesWrite,
	"DELETE /api/me/sso":                                         auth.PreferencesWrite,
	"GET /api/logs":                                              auth.LogsRead,
	"DELETE /api/logs":                                           auth.SourcesWrite,
	"GET /api/logs/tail":                                         auth.LogsRead,
	"GET /api/logs/facets":                                       auth.LogsRead,
	"GET /api/logs/count":                                        auth.LogsRead,
	"GET /api/logs/histogram":                                    auth.LogsRead,
	"GET /api/logs/session/{spanId}":                             auth.LogsRead,
	"GET /api/system-logs":                                       auth.SystemLogs,
	"GET /api/system-logs/tail":                                  auth.SystemLogs,
	"GET /api/system-logs/facets":                                auth.SystemLogs,
	"GET /api/system-logs/session/{spanId}":                      auth.SystemLogs,
	"GET /api/system-logs/level":                                 auth.SystemLogs,
	"PUT /api/system-logs/level":                                 auth.SystemLogs,
	"PUT /api/system-logs/retention":                             auth.SystemLogs,
	"POST /api/sources":                                          auth.SourcesWrite,
	"POST /api/sources/test":                                     auth.SourcesWrite,
	"POST /api/sources/{id}/rotate":                              auth.SourcesWrite,
	"PUT /api/sources/{id}":                                      auth.SourcesWrite,
	"DELETE /api/sources/{id}":                                   auth.SourcesWrite,
	"DELETE /api/sources/{id}/lines":                             auth.SourcesWrite,
	"GET /api/storage":                                           auth.SettingsWrite,
	"POST /api/storage/connections":                              auth.SettingsWrite,
	"DELETE /api/storage/connections/{id}":                       auth.SettingsWrite,
	"POST /api/storage/test":                                     auth.SettingsWrite,
	"POST /api/storage/moves/{store}":                            auth.SettingsWrite,
	"POST /api/storage/moves/{store}/pause":                      auth.SettingsWrite,
	"POST /api/storage/moves/{store}/resume":                     auth.SettingsWrite,
	"POST /api/storage/moves/{store}/cancel":                     auth.SettingsWrite,
	"DELETE /api/storage/moves/{store}/old-copy":                 auth.SettingsWrite,
}

// Every route under /api/ behind a session answers 403 exactly when the caller's role
// lacks the permission the route registered, for real sessions of each role.
func TestRoutePermissionsPerRole(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	holder := &appstore.Holder{}
	t.Cleanup(func() {
		if s := holder.Get(); s != nil {
			s.Close()
		}
	})
	m := auth.NewManager(holder.Get, auth.Options{})
	ctrl := setup.New(setup.Options{Holder: holder, Auth: m, BootstrapPath: filepath.Join(dir, "bootstrap.json"), DefaultSQLitePath: filepath.Join(dir, "flowmon.db")})

	fs, err := storetest.Open(ctx, filepath.Join(dir, "f.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	reg, _ := exporters.Load(ctx, exporters.Options{Persister: fs})
	ifs, _ := interfaces.Load(ctx, fs)
	logs, err := logduckdb.Open(ctx, filepath.Join(dir, "logs.duckdb"), logduckdb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	box, err := secret.LoadOrCreate(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	storage, err := storeengine.NewConnections(storeengine.NewRegistry(clickhouse.Engine()), fs, box, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	h, rt := build(Options{UI: builtUI, Auth: m, Setup: ctrl, Exporters: reg, Now: time.Now, Storage: storage, LogStore: &LogStoreOptions{Engine: logs},
		FlowStore:  &FlowStoreOptions{Store: fs.File, Cap: &fs.Cap, Data: fs},
		SystemLogs: &SystemLogsOptions{Ring: ownlog.NewRing(10), Levels: ownlog.NewLevelSwitch(slog.LevelInfo, nil, nil)},
		Interfaces: &InterfaceOptions{Registry: ifs, Stats: fakeStats{}, Changes: fs, RawRetention: func() time.Duration { return time.Hour }}})

	admin := &client{t: t, h: h}
	if w := admin.do("POST", "/api/setup/database", `{"token":"`+ctrl.Token()+`","database":{"driver":"sqlite"}}`); w.Code != http.StatusOK {
		t.Fatalf("database step: %d %s", w.Code, w.Body.String())
	}
	if w := admin.do("POST", "/api/setup/admin", `{"token":"`+ctrl.Token()+`","username":"admin","password":"long enough password"}`); w.Code != http.StatusOK {
		t.Fatalf("admin step: %d %s", w.Code, w.Body.String())
	}
	hash, _ := auth.HashPassword("long enough password")
	clients := map[auth.Role]*client{auth.RoleAdmin: admin}
	for _, role := range []auth.Role{auth.RoleOperator, auth.RoleViewer} {
		if _, err := holder.Get().CreateUser(ctx, string(role), hash, string(role), time.Now()); err != nil {
			t.Fatal(err)
		}
		c := &client{t: t, h: h}
		if w := c.do("POST", "/api/auth/login", `{"username":"`+string(role)+`","password":"long enough password"}`); w.Code != http.StatusOK {
			t.Fatalf("login %s: %d %s", role, w.Code, w.Body.String())
		}
		clients[role] = c
	}

	if len(rt.routes) < 60 {
		t.Fatalf("only %d routes registered; the walk would prove little", len(rt.routes))
	}
	registered := map[string]bool{}
	for _, route := range rt.routes {
		registered[route.Pattern] = true
		wantPerm, ok := writePermissions[route.Pattern]
		if !ok {
			wantPerm = auth.Read
		}
		if route.Permission != wantPerm {
			t.Errorf("%s needs %s, want %s", route.Pattern, route.Permission, wantPerm)
		}
		method, path, _ := strings.Cut(route.Pattern, " ")
		if path == "" { // the /api/ fallback has no method
			method, path = "GET", route.Pattern
		}
		path = strings.NewReplacer("{address}", "192.168.88.1", "{mac}", "aa:bb:cc:dd:ee:ff", "{ip}", "192.168.88.2",
			"{protocol}", "6", "{port}", "80", "{index}", "1", "{id}", "1", "{subject}", "aa:bb:cc:dd:ee:ff", "{tokenId}", "1", "{spanId}", "s1").Replace(path)
		if strings.HasSuffix(path, "logs/tail") {
			path += "?after=bad" // a stream would never end; a bad cursor is refused before it starts
		}
		for role, c := range clients {
			code := serve(c, method, path)
			if forbidden, want := code == http.StatusForbidden, !role.Can(route.Permission); forbidden != want {
				t.Errorf("%s %s as %s: status %d, want 403=%v (needs %s)", method, path, role, code, want, route.Permission)
			}
		}
	}

	for pattern := range writePermissions {
		if !registered[pattern] {
			t.Errorf("%s is not registered", pattern)
		}
	}

	// The session-authenticated backup download needs Backup; it is not on the router.
	for role, want := range map[auth.Role]bool{auth.RoleViewer: true, auth.RoleOperator: true, auth.RoleAdmin: false} {
		if got := serve(clients[role], "GET", "/api/flow-store/backup") == http.StatusForbidden; got != want {
			t.Errorf("backup as %s: forbidden=%v, want %v", role, got, want)
		}
	}
}

// serve sends a request and returns the status, treating a handler panic (a route that
// needs a dependency this test leaves out) as having passed the permission check.
func serve(c *client, method, path string) (code int) {
	defer func() {
		if recover() != nil {
			code = http.StatusInternalServerError
		}
	}()
	body := ""
	if method != "GET" && method != "DELETE" {
		body = "{}"
	}
	return c.do(method, path, body).Code
}

func TestSessionReportsRoleAndPermissions(t *testing.T) {
	c, ctrl := newAuthServer(t)
	c.do("POST", "/api/setup/database", `{"token":"`+ctrl.Token()+`","database":{"driver":"sqlite"}}`)
	c.do("POST", "/api/setup/admin", `{"token":"`+ctrl.Token()+`","username":"admin","password":"long enough password"}`)
	w := c.do("GET", "/api/auth/session", "")
	var got struct {
		User struct {
			Role        string
			Permissions []string
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.User.Role != "admin" || len(got.User.Permissions) != len(auth.RoleAdmin.Permissions()) {
		t.Errorf("%s, %v", w.Body.String(), err)
	}
	if strings.Contains(w.Body.String(), "isAdmin") {
		t.Error("isAdmin is gone")
	}
}
