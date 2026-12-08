package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/settings"
)

// SystemLogsOptions wires System logs (#219): Flowmon's own log, its level switch and
// how long the Log Store keeps it. It needs LogStore for the history behind the ring.
type SystemLogsOptions struct {
	Ring     *ownlog.Ring
	Levels   *ownlog.LevelSwitch
	Settings *settings.Manager
	// Dropped is how many records the Log Store's queue turned away.
	Dropped func() int64
}

// historySource reads the ring buffer, then the Log Store.
type historySource struct{ h ownlog.History }

func (s historySource) search(ctx context.Context, f logstore.Filter, page logstore.Cursor) (logstore.Page, []string, error) {
	p, err := s.h.Search(ctx, f, page)
	var extra []string
	if p.StoreErr != nil {
		extra = []string{cutShortStore}
	}
	return p.Page, extra, err
}
func (s historySource) tail(ctx context.Context, f logstore.Filter, after logstore.Cursor) (logstore.TailPage, error) {
	return s.h.Tail(ctx, f, after)
}
func (s historySource) facets(ctx context.Context, f logstore.Filter, n int) (logstore.Facets, error) {
	return s.h.Facets(ctx, f, n)
}

// session: Flowmon's own records carry no span.
func (historySource) session(context.Context, string) ([]logstore.LogLine, error) { return nil, nil }

var levelNames = map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError}

func levelName(l slog.Level) string {
	switch {
	case l <= slog.LevelDebug:
		return "debug"
	case l <= slog.LevelInfo:
		return "info"
	case l <= slog.LevelWarn:
		return "warn"
	}
	return "error"
}

// levelDurations are what the page offers; "restart" keeps the level until the next start.
var levelDurations = map[string]time.Duration{"15m": 15 * time.Minute, "1h": time.Hour, "restart": 0}

type systemLevelJSON struct {
	Level string `json:"level"`
	// Base is the level Flowmon started with (FLOWMON_LOG_LEVEL) and goes back to.
	Base string `json:"base"`
	// RevertAt is when the level goes back; absent for "until restart" and when it is the base.
	RevertAt *time.Time `json:"revertAt,omitempty"`
	Now      time.Time  `json:"now"`
	Ring     struct {
		Size int `json:"size"`
		Len  int `json:"len"`
	} `json:"ring"`
	RetentionDays float64 `json:"retentionDays"`
	// LogsRetentionDays is the Logs retention, which also caps Flowmon's own logs, as does
	// the disk budget (FLOWMON_LOG_STORE_MAX_GB), which can drop days sooner.
	LogsRetentionDays float64 `json:"logsRetentionDays"`
	// EffectiveRetentionDays is what applies now: the shorter of the two retentions.
	EffectiveRetentionDays float64 `json:"effectiveRetentionDays"`
	// Dropped counts records the Log Store queue turned away since start.
	Dropped int64 `json:"dropped"`
}

func registerSystemLogs(rt *router, opts Options) {
	so := opts.SystemLogs
	if so == nil || so.Ring == nil || opts.LogStore == nil {
		return
	}
	registerLogRoutes(rt, opts, logRoutes{prefix: "/api/system-logs", perm: auth.SystemLogs,
		src: historySource{ownlog.History{Ring: so.Ring, Store: opts.LogStore.Engine}}})

	state := func() systemLevelJSON {
		st := so.Levels.State()
		out := systemLevelJSON{Level: levelName(st.Level), Base: levelName(st.Base), RevertAt: optionalTime(st.RevertAt), Now: opts.Now()}
		out.Ring.Size, out.Ring.Len = so.Ring.Size(), so.Ring.Len()
		if so.Settings != nil {
			v := so.Settings.Current()
			out.RetentionDays = v.SystemLogRetention.Hours() / 24
			out.LogsRetentionDays = v.LogRetention.Hours() / 24
			out.EffectiveRetentionDays = min(out.RetentionDays, out.LogsRetentionDays)
		}
		if so.Dropped != nil {
			out.Dropped = so.Dropped()
		}
		return out
	}
	rt.handle(auth.SystemLogs, "GET /api/system-logs/level", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, state())
	})
	// The level switch writes its own audit entries, the revert too, so the route isn't
	// audited by the router as well.
	rt.handleQuery(auth.SystemLogs, "PUT /api/system-logs/level", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Level    string `json:"level"`
			Duration string `json:"duration"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		level, ok := levelNames[strings.ToLower(req.Level)]
		if !ok {
			errorJSON(w, http.StatusBadRequest, "level is debug, info, warn or error")
			return
		}
		d, ok := levelDurations[req.Duration]
		if !ok {
			errorJSON(w, http.StatusBadRequest, "duration is 15m, 1h or restart")
			return
		}
		p, _ := auth.PrincipalFrom(r.Context())
		who := ownlog.Actor{UserID: p.UserID, Username: p.Username, ClientIP: opts.audit.clientIP(r)}
		if p.Token != nil {
			who.TokenID, who.TokenName = p.Token.ID, p.Token.Name
		}
		so.Levels.Set(level, d, who)
		writeJSON(w, http.StatusOK, state())
	})
	rt.handle(auth.SystemLogs, "PUT /api/system-logs/retention", func(w http.ResponseWriter, r *http.Request) {
		if so.Settings == nil {
			errorJSON(w, http.StatusServiceUnavailable, "settings are not available")
			return
		}
		var req struct {
			Days float64 `json:"days"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		d := time.Duration(req.Days * float64(24*time.Hour))
		if logs := so.Settings.Current().LogRetention; d > logs {
			errorJSON(w, http.StatusBadRequest, "Flowmon's logs can't be kept longer than the Logs retention ("+strconv.FormatFloat(logs.Hours()/24, 'f', -1, 64)+" days, Settings, Retention): it drops whole days of every log")
			return
		}
		_, err := so.Settings.Update(r.Context(), settings.Update{SystemLogs: &d})
		switch {
		case errors.Is(err, settings.ErrInvalid):
			errorJSON(w, http.StatusBadRequest, err.Error())
		case err != nil:
			opts.Logger.Error("saving settings", "err", err)
			errorJSON(w, http.StatusInternalServerError, "saving the settings failed")
		default:
			auditSet(r, "system-logs", "retention", "Flowmon logs kept "+strconv.FormatFloat(req.Days, 'f', -1, 64)+" days")
			writeJSON(w, http.StatusOK, state())
		}
	})
}
