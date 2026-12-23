package httpserver

import (
	"errors"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/settings"
)

type localNetworksJSON struct {
	Value    []string `json:"value"`
	Defaults []string `json:"defaults"`
	Locked   bool     `json:"locked"`
	Env      string   `json:"env"`
}

type retentionJSON struct {
	Seconds float64 `json:"seconds"`
	Locked  bool    `json:"locked"`
	Env     string  `json:"env"`
}

type lineJSON struct {
	DownBps uint64 `json:"downBps"`
	UpBps   uint64 `json:"upBps"`
}

type publicURLJSON struct {
	Value  string `json:"value"`
	Locked bool   `json:"locked"`
	Env    string `json:"env"`
}

type settingsJSON struct {
	PublicURL     publicURLJSON            `json:"publicUrl"`
	LearningDays  int                      `json:"learningDays"`
	Line          lineJSON                 `json:"line"`
	LocalNetworks localNetworksJSON        `json:"localNetworks"`
	Retention     map[string]retentionJSON `json:"retention"`
	// LogSourceDays is how many days the lines of a Data Source are kept, by its ID, when
	// that isn't retention.logs.
	LogSourceDays map[string]float64 `json:"logSourceRetentionDays"`
	MinDays       int                `json:"minRetentionDays"`
	MaxDays       int                `json:"maxRetentionDays"`
}

func prefixStrings(ps []netip.Prefix) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.String()
	}
	return out
}

func toSettingsJSON(m *settings.Manager) settingsJSON {
	v, l := m.Current(), m.Locks()
	own := map[string]float64{}
	for source, keep := range v.SourceLogRetention {
		own[source] = keep.Hours() / 24
	}
	return settingsJSON{
		LogSourceDays: own,
		PublicURL:     publicURLJSON{Value: v.PublicURL, Locked: l.PublicURL, Env: "FLOWMON_PUBLIC_URL"},
		LearningDays:  v.LearningDays,
		Line:          lineJSON{v.Line.Down, v.Line.Up},
		LocalNetworks: localNetworksJSON{Value: prefixStrings(v.LocalNetworks), Defaults: prefixStrings(m.DefaultLocalNetworks()),
			Locked: l.LocalNetworks, Env: "FLOWMON_LOCAL_NETWORKS"},
		Retention: map[string]retentionJSON{
			"raw":    {v.Retention.Raw.Seconds(), l.RetentionRaw, "FLOWMON_RETENTION_RAW"},
			"minute": {v.Retention.Minute.Seconds(), l.RetentionMinute, "FLOWMON_RETENTION_MINUTE"},
			"hour":   {v.Retention.Hour.Seconds(), l.RetentionHour, "FLOWMON_RETENTION_HOUR"},
			"dns":    {v.Retention.DNS.Seconds(), l.RetentionDNS, "FLOWMON_RETENTION_DNS"},
			"logs":   {v.LogRetention.Seconds(), l.RetentionLogs, "FLOWMON_RETENTION_LOGS"},
		},
		MinDays: int(settings.MinRetention.Hours() / 24),
		MaxDays: int(settings.MaxRetention.Hours() / 24),
	}
}

func registerSettings(rt *router, opts Options) {
	rt.handle(auth.Read, "GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{}
		if opts.AppStore != nil {
			h := opts.AppStore.Health()
			st := map[string]any{"configured": opts.AppStore.Get() != nil, "available": h.Available}
			if !h.Since.IsZero() {
				st["since"] = h.Since
			}
			// Where the App Store is, and the errors that name it, are for admins.
			p, _ := auth.PrincipalFrom(r.Context())
			admin := p.Can(auth.SettingsWrite)
			if h.Error != "" && admin {
				st["error"] = h.Error
			}
			if s := opts.AppStore.Get(); s != nil {
				st["driver"] = s.Driver()
				if admin {
					st["location"] = s.Location()
				}
			}
			out["appStore"] = st
		}
		out["collection"] = collectionHealth(opts)
		if fs := flowStoreStatus(r.Context(), opts); fs != nil {
			out["flowStore"] = fs
		}
		if ls := logStoreStatus(r.Context(), opts); ls != nil {
			out["logStore"] = ls
		}
		writeJSON(w, http.StatusOK, out)
	})

	m := opts.Settings
	rt.handle(auth.Read, "GET /api/settings", func(w http.ResponseWriter, _ *http.Request) {
		if m == nil {
			errorJSON(w, http.StatusServiceUnavailable, "settings are not available")
			return
		}
		writeJSON(w, http.StatusOK, toSettingsJSON(m))
	})
	rt.handle(auth.SettingsWrite, "PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			errorJSON(w, http.StatusServiceUnavailable, "settings are not available")
			return
		}
		var req struct {
			LocalNetworks []string           `json:"localNetworks"`
			Retention     map[string]float64 `json:"retentionDays"`
			// LogSources sets how long the lines of single Data Sources are kept; null makes
			// it retention.logs again.
			LogSources   map[string]*float64 `json:"logSourceRetentionDays"`
			Line         *lineJSON           `json:"line"`
			PublicURL    *string             `json:"publicUrl"`
			LearningDays *int                `json:"learningDays"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		u := settings.Update{PublicURL: req.PublicURL, LearningDays: req.LearningDays}
		if req.Line != nil {
			u.Line = &settings.Line{Down: req.Line.DownBps, Up: req.Line.UpBps}
		}
		if req.LocalNetworks != nil {
			u.LocalNetworks = []netip.Prefix{}
			for _, s := range req.LocalNetworks {
				p, err := netip.ParsePrefix(strings.TrimSpace(s))
				if err != nil {
					errorJSON(w, http.StatusBadRequest, s+" is not a prefix such as 192.168.88.0/24")
					return
				}
				u.LocalNetworks = append(u.LocalNetworks, p)
			}
		}
		for source, days := range req.LogSources {
			if source == logstore.FlowmonSource {
				errorJSON(w, http.StatusBadRequest, "how long Flowmon's own logs are kept is set under Diagnostics")
				return
			}
			if u.SourceLogs == nil {
				u.SourceLogs = map[string]*time.Duration{}
			}
			u.SourceLogs[source] = nil
			if days != nil {
				d := time.Duration(*days * float64(24*time.Hour))
				u.SourceLogs[source] = &d
			}
		}
		for name, days := range req.Retention {
			d := time.Duration(days * float64(24*time.Hour))
			switch name {
			case "raw":
				u.Raw = &d
			case "minute":
				u.Minute = &d
			case "hour":
				u.Hour = &d
			case "dns":
				u.DNS = &d
			case "logs":
				u.Logs = &d
			default:
				errorJSON(w, http.StatusBadRequest, "retention is raw, minute, hour, dns or logs")
				return
			}
		}
		_, err := m.Update(r.Context(), u)
		switch {
		case errors.Is(err, settings.ErrInvalid), errors.Is(err, settings.ErrLocked):
			errorJSON(w, http.StatusBadRequest, err.Error())
		case err != nil:
			opts.Logger.Error("saving settings", "err", err)
			errorJSON(w, http.StatusInternalServerError, "saving the settings failed")
		default:
			writeJSON(w, http.StatusOK, toSettingsJSON(m))
		}
	})
}

// AppStoreHolder reports the App Store and its health. *appstore.Holder implements it.
type AppStoreHolder interface {
	Get() *appstore.Store
	Health() appstore.Health
}
