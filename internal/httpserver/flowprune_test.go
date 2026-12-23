package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jkop-xyz/flowmon/internal/flowdata"
)

type fakePruner struct{ asked []flowdata.Retention }

func (f *fakePruner) Preview(_ context.Context, r flowdata.Retention, now time.Time) (map[flowdata.Table][]time.Time, error) {
	return map[flowdata.Table][]time.Time{flowdata.TableFlows: {now.AddDate(0, 0, -9), now.AddDate(0, 0, -8)}, flowdata.TableDNS: {}}, nil
}

func (f *fakePruner) Prune(r flowdata.Retention, _ time.Time) (<-chan flowdata.PruneResult, error) {
	f.asked = append(f.asked, r)
	out := make(chan flowdata.PruneResult, 1)
	out <- flowdata.PruneResult{Dropped: []string{"flows_20261201"}}
	return out, nil
}

func TestDeletingOldFlowData(t *testing.T) {
	week := 7 * 24 * time.Hour
	for query, want := range map[string]flowdata.Retention{
		"olderThanDays=7&kind=raw":                                {Raw: week},
		"olderThanDays=7&kind=raw&kind=minute&kind=hour&kind=dns": {Raw: week, Minute: week, Hour: week, DNS: week},
		"olderThanDays=7&kind=dns":                                {DNS: week},
		"olderThanDays=7":                                         {},
		"olderThanDays=0&kind=raw":                                {},
		"olderThanDays=9999&kind=raw":                             {},
		"kind=raw":                                                {},
		"olderThanDays=7&kind=flows":                              {},
		"olderThanDays=7&kind=hour":                               {},
		"olderThanDays=7&kind=minute&kind=hour":                   {},
		"olderThanDays=7&kind=raw&kind=hour":                      {},
	} {
		p := &fakePruner{}
		now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
		h := New(Options{UI: builtUI, Now: func() time.Time { return now }, FlowStore: &FlowStoreOptions{Store: fakeDisk{}, Pruner: p}})
		do := func(method string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, "/api/flow-store/old?"+query, nil))
			return rec
		}
		got, del := do(http.MethodGet), do(http.MethodDelete)
		if want == (flowdata.Retention{}) {
			if got.Code != http.StatusBadRequest || del.Code != http.StatusBadRequest || p.asked != nil {
				t.Errorf("%s: %d and %d, asked for %+v; want 400", query, got.Code, del.Code, p.asked)
			}
			continue
		}
		if s := strings.TrimSpace(got.Body.String()); s != `{"dns":{"days":0},"raw":{"days":2,"oldest":"2026-12-14T00:00:00Z","newest":"2026-12-15T00:00:00Z"}}` {
			t.Errorf("preview of %s: %d %s", query, got.Code, s)
		}
		if s := strings.TrimSpace(del.Body.String()); s != `{"done":true,"dropped":["flows_20261201"]}` || len(p.asked) != 1 || p.asked[0] != want {
			t.Errorf("%s: %d %s, asked for %+v", query, del.Code, s, p.asked)
		}
	}
}
