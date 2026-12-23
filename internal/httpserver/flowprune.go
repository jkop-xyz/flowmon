package httpserver

import (
	"net/http"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/settings"
)

// flowPruneWait is how long a request waits for old Flow Data to be gone. The delete goes on
// without it.
const flowPruneWait = 20 * time.Second

// flowPruneKinds are the kinds of Flow Data as the retention settings name them.
var flowPruneKinds = map[string]flowdata.Table{"raw": flowdata.TableFlows, "minute": flowdata.TableRollupMinute,
	"hour": flowdata.TableRollupHour, "dns": flowdata.TableDNS}

// pruneDaysJSON is what a prune would drop of one kind.
type pruneDaysJSON struct {
	Days   int        `json:"days"`
	Oldest *time.Time `json:"oldest,omitempty"`
	Newest *time.Time `json:"newest,omitempty"`
}

// flowPruned answers a prune.
type flowPruned struct {
	// Done is false while the delete goes on.
	Done bool `json:"done"`
	// Dropped names what went, such as flows_20261201.
	Dropped []string `json:"dropped"`
}

// flowPruneOf reads which kinds to drop, and how old: ?olderThanDays=30&kind=raw&kind=dns.
func flowPruneOf(w http.ResponseWriter, r *http.Request) (flowdata.Retention, bool) {
	var out flowdata.Retention
	q := r.URL.Query()
	days, err := strconv.Atoi(q.Get("olderThanDays"))
	if most := int(settings.MaxRetention.Hours() / 24); err != nil || days < 1 || days > most {
		errorJSON(w, http.StatusBadRequest, "olderThanDays is a number of days from 1 to "+strconv.Itoa(most))
		return out, false
	}
	keep := time.Duration(days) * 24 * time.Hour
	for _, kind := range q["kind"] {
		switch kind {
		case "raw":
			out.Raw = keep
		case "minute":
			out.Minute = keep
		case "hour":
			out.Hour = keep
		case "dns":
			out.DNS = keep
		default:
			errorJSON(w, http.StatusBadRequest, "kind is raw, minute, hour or dns")
			return out, false
		}
	}
	switch {
	case out == flowdata.Retention{}:
		errorJSON(w, http.StatusBadRequest, "name at least one kind: raw, minute, hour or dns")
		return out, false
	case out.Hour > 0 && out.Minute == 0, out.Minute > 0 && out.Raw == 0:
		// The same order as the retention settings: long ranges read the coarser kinds.
		errorJSON(w, http.StatusBadRequest, "hour goes only with minute, and minute only with raw")
		return out, false
	}
	return out, true
}

// registerFlowPrune adds the delete of old Flow Data apart from retention, and its preview.
func registerFlowPrune(rt *router, opts Options) {
	p := opts.FlowStore.Pruner
	if p == nil {
		return
	}
	rt.handle(auth.SettingsWrite, "GET /api/flow-store/old", func(w http.ResponseWriter, r *http.Request) {
		what, ok := flowPruneOf(w, r)
		if !ok {
			return
		}
		days, err := p.Preview(r.Context(), what, opts.Now())
		if queryError(w, r, opts.Logger, "old flow data", err) {
			return
		}
		out := map[string]pruneDaysJSON{}
		for kind, t := range flowPruneKinds {
			if d, ok := days[t]; ok {
				j := pruneDaysJSON{Days: len(d)}
				if len(d) > 0 {
					j.Oldest, j.Newest = &d[0], &d[len(d)-1]
				}
				out[kind] = j
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
	rt.handle(auth.SettingsWrite, "DELETE /api/flow-store/old", func(w http.ResponseWriter, r *http.Request) {
		what, ok := flowPruneOf(w, r)
		if !ok {
			return
		}
		opts.Logger.Info("deleting old flow data", "what", r.URL.RawQuery, "by", currentUser(r.Context()))
		result, err := p.Prune(what, opts.Now())
		if err != nil {
			errorJSON(w, http.StatusConflict, "raw Flows are being reprocessed: try again when that is done")
			return
		}
		wait := time.NewTimer(flowPruneWait)
		defer wait.Stop()
		select {
		case res := <-result:
			if queryError(w, r, opts.Logger, "deleting old flow data", res.Err) {
				return
			}
			if res.Dropped == nil {
				res.Dropped = []string{}
			}
			opts.Logger.Info("deleted old flow data", "tables", res.Dropped)
			writeJSON(w, http.StatusOK, flowPruned{Done: true, Dropped: res.Dropped})
		case <-wait.C:
			writeJSON(w, http.StatusOK, flowPruned{Dropped: []string{}})
		case <-r.Context().Done():
		}
	})
}
