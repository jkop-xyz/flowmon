package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/settings"
)

// systemLogsServer is a log server whose ring holds a few of Flowmon's own records.
type systemLogsServer struct {
	*logServer
	ring    *ownlog.Ring
	levels  *ownlog.LevelSwitch
	changes []ownlog.Change
}

func newSystemLogsServer(t *testing.T) *systemLogsServer {
	t.Helper()
	ss := &systemLogsServer{ring: ownlog.NewRing(100)}
	ss.levels = ownlog.NewLevelSwitch(slog.LevelInfo, nil, func(c ownlog.Change) { ss.changes = append(ss.changes, c) })
	env := settings.Env{LocalNetworks: classify.DefaultLocalNetworks(), Retention: flowdata.DefaultRetention(), LogRetention: 30 * 24 * time.Hour}
	m, err := settings.Load(context.Background(), memSettings{}, env)
	if err != nil {
		t.Fatal(err)
	}
	ls := newLogServer(t, LogSearchLimits{}, func(o *Options) {
		o.SystemLogs = &SystemLogsOptions{Ring: ss.ring, Levels: ss.levels, Settings: m}
		o.LogStore.Queue, o.LogStore.Keeper, o.LogStore.RetentionDays = fakeQueue{}, fakeKeeper{}, func() int { return 30 }
		o.LogStore.Sizes = fakeSizes(func(context.Context) (map[string]logstore.SourceUse, error) {
			return map[string]logstore.SourceUse{logstore.FlowmonSource: {Lines: 5}, "ds-otlp": {Lines: 2}}, nil
		})
	})
	ss.logServer = ls
	now := ls.now
	for i, app := range []string{"collector", "notify", "datasource.adguard"} {
		ss.ring.Add(logstore.LogLine{Time: now.Add(time.Duration(i-5) * time.Minute), Source: logstore.FlowmonSource, Host: "box", App: app,
			Severity: logstore.Info, Message: "own record from " + app})
	}
	return ss
}

func (s *systemLogsServer) search(c *client, query string) (int, logSearchJSON) {
	s.t.Helper()
	w := c.do("GET", "/api/system-logs?"+query, "")
	var out logSearchJSON
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			s.t.Fatalf("%s: %v", w.Body.String(), err)
		}
	}
	return w.Code, out
}

func TestSystemLogsAreForAdminsOnly(t *testing.T) {
	s := newSystemLogsServer(t)
	paths := []struct{ method, path, body string }{
		{"GET", "/api/system-logs", ""}, {"GET", "/api/system-logs/facets", ""}, {"GET", "/api/system-logs/tail?after=bad", ""},
		{"GET", "/api/system-logs/session/span1", ""}, {"GET", "/api/system-logs/level", ""},
		{"PUT", "/api/system-logs/level", `{"level":"debug","duration":"15m"}`}, {"PUT", "/api/system-logs/retention", `{"days":3}`},
	}
	for _, p := range paths {
		for who, c := range map[string]*client{"operator": s.operator, "viewer": s.viewer} {
			if code := c.do(p.method, p.path, p.body).Code; code != http.StatusForbidden {
				t.Errorf("%s %s %s: %d, want 403", who, p.method, p.path, code)
			}
		}
		if code := (&client{t: t, h: s.h}).do(p.method, p.path, p.body).Code; code != http.StatusUnauthorized {
			t.Errorf("signed out %s %s: %d", p.method, p.path, code)
		}
	}
	if s.levels.Var.Level() != slog.LevelInfo || len(s.changes) != 0 {
		t.Error("a refused request changed the level")
	}
	// A token holds system:logs only when asked for; logs:read is not enough.
	secret, _ := issue(t, s.admin, "logs", "30d", "read", "logs:read")
	if code := s.withToken(secret, "GET", "/api/system-logs", ""); code != http.StatusForbidden {
		t.Errorf("token with logs:read only: %d, want 403", code)
	}
	secret, _ = issue(t, s.admin, "system", "30d", "read", "system:logs")
	if code := s.withToken(secret, "GET", "/api/system-logs", ""); code != http.StatusOK {
		t.Errorf("token with system:logs: %d, want 200", code)
	}
}

func TestSystemLogsShowOnlyFlowmonRecordsAndFilterByComponent(t *testing.T) {
	s := newSystemLogsServer(t)
	s.seed() // other Data Sources' lines are in the Log Store too
	s.append(logstore.LogLine{Time: s.now.Add(-2 * time.Hour), Source: logstore.FlowmonSource, App: "collector", Message: "own record from before the ring"})
	code, got := s.search(s.admin, "")
	// Three ring records, then history from the Log Store, older than the ring's oldest.
	if want := []string{"own record from datasource.adguard", "own record from notify", "own record from collector", "own record from before the ring"}; code != http.StatusOK || !slices.Equal(messages(got.Lines), want) {
		t.Fatalf("%d %v", code, messages(got.Lines))
	}
	for _, l := range got.Lines {
		if l.Source != logstore.FlowmonSource {
			t.Errorf("System logs shows a line of %s: %q", l.Source, l.Message)
		}
	}
	if _, got = s.search(s.admin, "source=ds-otlp"); len(got.Lines) != 4 || got.Lines[0].Source != logstore.FlowmonSource {
		t.Errorf("asking for another source got %v", messages(got.Lines))
	}
	if _, got = s.search(s.admin, "app=notify"); !slices.Equal(messages(got.Lines), []string{"own record from notify"}) {
		t.Errorf("component filter: %v", messages(got.Lines))
	}
	var f logFacetsJSON
	_ = json.Unmarshal(s.admin.do("GET", "/api/system-logs/facets", "").Body.Bytes(), &f)
	if len(f.Apps) != 3 {
		t.Errorf("component facets: %+v", f.Apps)
	}
	// The Logs page's own routes still leave Flowmon out for an Operator.
	_, other := s.logServer.search(s.operator, "")
	if slices.Contains(messages(other.Lines), "own record from notify") {
		t.Error("the Logs page shows the ring buffer")
	}
}

// The ring is the source of truth when the Log Store is broken.
func TestSystemLogsWorkWithABrokenLogStore(t *testing.T) {
	s := newSystemLogsServer(t)
	s.seed()
	s.append(logstore.LogLine{Time: s.now.Add(-2 * time.Hour), Source: logstore.FlowmonSource, Message: "history"})
	s.eng.Close()
	code, got := s.search(s.admin, "")
	if code != http.StatusOK || len(got.Lines) != 3 {
		t.Fatalf("%d %v", code, messages(got.Lines))
	}
	if !slices.Contains(got.CutShort, cutShortStore) {
		t.Errorf("cutShort %v does not say the Log Store couldn't be read", got.CutShort)
	}
	if code := s.admin.do("GET", "/api/system-logs/facets", "").Code; code != http.StatusOK {
		t.Errorf("facets: %d", code)
	}
}

func TestSystemLogsLevelSwitch(t *testing.T) {
	s := newSystemLogsServer(t)
	var st systemLevelJSON
	w := s.admin.do("PUT", "/api/system-logs/level", `{"level":"debug","duration":"15m"}`)
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if st.Level != "debug" || st.Base != "info" || st.RevertAt == nil || time.Until(*st.RevertAt) < 14*time.Minute || time.Until(*st.RevertAt) > 15*time.Minute {
		t.Errorf("state %+v", st)
	}
	if s.levels.Var.Level() != slog.LevelDebug {
		t.Error("the level did not change")
	}
	if len(s.changes) != 1 || s.changes[0].Actor.Username != "admin" || s.changes[0].Actor.ClientIP == "" {
		t.Errorf("audited changes %+v: want one, by admin", s.changes)
	}
	for _, body := range []string{`{"level":"loud","duration":"15m"}`, `{"level":"debug","duration":"3h"}`, `{"level":"debug"}`} {
		if code := s.admin.do("PUT", "/api/system-logs/level", body).Code; code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, code)
		}
	}
	if w := s.admin.do("PUT", "/api/system-logs/level", `{"level":"info","duration":"restart"}`); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	var back systemLevelJSON
	_ = json.Unmarshal(s.admin.do("GET", "/api/system-logs/level", "").Body.Bytes(), &back)
	if back.Level != "info" || back.RevertAt != nil || back.Ring.Size != 100 || back.RetentionDays != 7 {
		t.Errorf("state after %+v", back)
	}
}

func TestSystemLogsRetentionIsSetHereAndAudited(t *testing.T) {
	s := newSystemLogsServer(t)
	if code := s.admin.do("PUT", "/api/system-logs/retention", `{"days":3}`).Code; code != http.StatusOK {
		t.Fatalf("%d", code)
	}
	if got := s.opts.SystemLogs.Settings.Current().SystemLogRetention; got != 72*time.Hour {
		t.Errorf("retention %v", got)
	}
	if code := s.admin.do("PUT", "/api/system-logs/retention", `{"days":0}`).Code; code != http.StatusBadRequest {
		t.Errorf("0 days: %d", code)
	}
	list := s.admin.do("GET", "/api/audit?action=system%3Alogs", "").Body.String()
	if !strings.Contains(list, "system:logs update") || !strings.Contains(list, "Flowmon logs kept 3 days") {
		t.Errorf("audit log: %s", list)
	}
}

// Flowmon's source never shows in a list an Operator can read: the Log Store card's
// counters, and the Data Sources.
func TestFlowmonSourceDoesNotLeakIntoLists(t *testing.T) {
	s := newSystemLogsServer(t)
	for who, c := range map[string]*client{"operator": s.operator, "viewer": s.viewer, "admin": s.admin} {
		for _, path := range []string{"/api/log-store", "/api/log-store/sizes", "/api/sources"} {
			w := c.do("GET", path, "")
			if w.Code != http.StatusOK && w.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s %s: %d", who, path, w.Code)
			}
			if has := strings.Contains(w.Body.String(), logstore.FlowmonSource); has != (who == "admin" && path != "/api/sources") {
				t.Errorf("%s %s lists the Flowmon source: %v\n%s", who, path, has, w.Body.String())
			}
		}
	}
}

type fakeQueue struct{}

func (fakeQueue) Stats() logstore.QueueStats { return logstore.QueueStats{Capacity: 10} }
func (fakeQueue) Counts() map[string]logstore.SourceCounts {
	return map[string]logstore.SourceCounts{logstore.FlowmonSource: {Accepted: 5}, "ds-otlp": {Accepted: 2}}
}

func (fakeQueue) Forget(string) {}

type fakeKeeper struct{}

func (fakeKeeper) Status() logstore.Status { return logstore.Status{} }

// The Logs retention caps Flowmon's own logs, so the page can't promise more than it keeps.
func TestSystemLogsRetentionIsCappedByTheLogsRetention(t *testing.T) {
	s := newSystemLogsServer(t)
	var st systemLevelJSON
	_ = json.Unmarshal(s.admin.do("GET", "/api/system-logs/level", "").Body.Bytes(), &st)
	if st.LogsRetentionDays != 30 || st.EffectiveRetentionDays != 7 {
		t.Errorf("logs %v effective %v, want 30 and 7", st.LogsRetentionDays, st.EffectiveRetentionDays)
	}
	if w := s.admin.do("PUT", "/api/system-logs/retention", `{"days":31}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Logs retention") {
		t.Errorf("31 days: %d %s", w.Code, w.Body.String())
	}
	if code := s.admin.do("PUT", "/api/system-logs/retention", `{"days":30}`).Code; code != http.StatusOK {
		t.Errorf("30 days: %d", code)
	}
}
