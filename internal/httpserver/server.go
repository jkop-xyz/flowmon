// Package httpserver serves Flowmon's JSON API and the embedded web UI.
package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"

	chproto "github.com/ClickHouse/clickhouse-go/v2/lib/proto"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/exporters"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/ingest"
	"github.com/jkop-xyz/flowmon/internal/services"
	"github.com/jkop-xyz/flowmon/internal/settings"
	"github.com/jkop-xyz/flowmon/internal/setup"
	"github.com/jkop-xyz/flowmon/internal/sso"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// Options configures the handler.
type Options struct {
	// Version is reported by the health endpoint.
	Version string
	// UI is the built frontend, rooted at the directory that contains index.html.
	UI fs.FS
	// Logger receives request errors.
	Logger *slog.Logger
	// Stopping ends when Flowmon begins to stop. The requests that last as long as the client
	// likes, a Live tail and a backup, end with it. Nil never ends.
	Stopping context.Context
	// Collector provides the Sources page. Nil serves an empty list.
	Collector interface{ Status() collector.Status }
	// Timing adds per-Exporter timing to the Sources page.
	Timing interface {
		Timing(exporter netip.Addr) *collector.TimingStatus
		Sampling(exporter netip.Addr) *collector.SamplingStatus
		Counting(exporter netip.Addr) *collector.CountingStatus
	}
	// Flows answers the Overview's queries.
	Flows interface {
		Bandwidth(ctx context.Context, q flowdata.BandwidthQuery) (flowdata.BandwidthResult, error)
		Top(ctx context.Context, q flowdata.TopQuery) (flowdata.TopResult, error)
	}
	// Watermark says how recent data may still change, for "incomplete" shading.
	Watermark interface{ MaxWatermark() time.Duration }
	// Auth and Setup enable login and first-run setup. Without Auth, the API is open
	// (tests only).
	Auth  *auth.Manager
	Setup *setup.Controller
	// SSO signs people in with an OpenID Connect provider; nil leaves it off.
	SSO *sso.Manager
	// Exporters holds approvals; nil treats every Exporter as approved (tests).
	Exporters *exporters.Registry
	// Interfaces wires Interfaces, Interface Roles and reprocessing.
	Interfaces *InterfaceOptions
	// SNMP wires SNMP settings and Reconciliation.
	SNMP *SNMPOptions
	// GeoIP reports the GeoIP databases in use and changes their settings. Nil reports none.
	GeoIP GeoIP
	// Remote wires the Remote IPs screens.
	Remote *RemoteOptions
	// Hosts wires Host Labels, Host Names and the Local Host screens.
	Hosts *HostOptions
	// Domains wires the domain views.
	Domains *DomainOptions
	// Sources configures Data Sources (Settings).
	Sources Sources
	// Notifications configures Notification Channels.
	Notifications Notifications
	// NotificationUsers manages users as Recipients: their notification settings and the
	// copy of their delivery addresses.
	NotificationUsers NotificationUsers
	// NotificationLog answers about notification Events, Rules and mutes.
	NotificationLog NotificationLog
	// Reports manages scheduled Reports.
	Reports NotificationReports
	// Devices answers about Devices.
	Devices DeviceStore
	// DeviceData reads the Flow Data the Device pages show.
	DeviceData DeviceData
	// Search and SearchData answer the search box from the Flow Store's state and its Flow
	// Data; nil leaves out what each knows.
	Search     SearchStore
	SearchData SearchData
	// InterfaceCounters reads SNMP devices' Interface Counters.
	InterfaceCounters InterfaceStore
	// Usage says who is using the internet now, for the Overview.
	Usage UsageStore
	// RouterOS asks MikroTik about releases and security notices, for the Overview; nil
	// leaves them unknown.
	RouterOS RouterOSInfo
	// Settings holds Local Networks and retention.
	Settings *settings.Manager
	// AppStore reports App Store health for the outage banner.
	AppStore AppStoreHolder
	// NoFlowsWarning is how long without Flows before the UI warns; 0 turns it off.
	NoFlowsWarning time.Duration
	// Metrics wires /metrics and the pipeline counters on the Sources page.
	Metrics *MetricsOptions
	// FlowStore wires the Flow Store card, backups and the disk cap.
	FlowStore *FlowStoreOptions
	// LogStore wires the Log Store card and the footer.
	LogStore *LogStoreOptions
	// Storage lists the external storage engines and the connections to them.
	Storage *storeengine.Connections
	// Moves move the stores between engines, one Mover per store.
	Moves []*storemove.Mover
	// SystemLogs wires System logs: Flowmon's own log and its level switch. It needs LogStore.
	SystemLogs *SystemLogsOptions
	// OTLP receives logs at /otlp/ with a Data Source's key instead of a session; nil leaves it off.
	OTLP http.Handler
	// Journal receives systemd-journal-upload at /journal/<key>/upload; nil leaves it off.
	Journal http.Handler
	// Explorer answers the Flow Explorer.
	Explorer FlowStore
	// Services names Service Ports.
	Services *services.Directory
	// Now returns the current time; tests replace it.
	Now func() time.Time

	// audit writes the audit log; build sets it.
	audit *auditLog
	// links knows which Device held an address, for log lines and Host Names; build sets it.
	links *logLinks
}

// New returns the root handler: the API under /api/ and the single-page UI everywhere
// else. Everything under /api/ except health, setup and login needs a session. Unsafe
// cross-origin browser requests are rejected (CSRF protection), and every response
// carries the security headers.
func New(opts Options) http.Handler {
	h, _ := build(opts)
	return h
}

// build returns the root handler and the router behind the session, so a test can walk
// every route.
func build(opts Options) (http.Handler, *router) {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	opts.audit = &auditLog{opts: opts}
	opts.links = newLogLinks(opts)

	public := http.NewServeMux()
	public.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": opts.Version})
	})
	registerAuth(public, opts)
	registerMetrics(public, opts)

	rt := newRouter(opts.audit)
	rt.handle(auth.Read, "GET /api/exporters", func(w http.ResponseWriter, _ *http.Request) {
		st, ps := collectorStatus(opts)
		writeJSON(w, http.StatusOK, struct {
			collector.Status
			Pipeline *ingest.Stats `json:"pipeline,omitempty"`
			// Now is this server's clock, which the other times are by: a reader's own may differ.
			Now time.Time `json:"now"`
		}{st, ps, opts.Now()})
	})
	registerExporters(rt, opts)
	registerInterfaces(rt, opts)
	registerSNMP(rt, opts)
	registerRemote(rt, opts)
	registerHosts(rt, opts)
	registerDomains(rt, opts)
	registerDevices(rt, opts)
	registerSearch(rt, opts)
	registerSNMPDevices(rt, opts)
	registerOverview(rt, opts)
	registerRouterOS(rt, opts)
	registerOverviewLayout(rt, opts)
	registerUsers(rt, opts)
	registerMe(rt, opts)
	registerTokens(rt, opts)
	registerTwoFactor(rt, opts)
	registerSSO(public, rt, opts)
	registerServices(rt, opts)
	registerFlows(rt, opts)
	registerSettings(rt, opts)
	registerAudit(rt, opts)
	registerSources(rt, opts)
	registerStorage(rt, opts)
	registerNotifications(rt, opts)
	registerUserNotifications(rt, opts)
	registerNotificationLog(rt, opts)
	registerReports(rt, opts)
	registerFlowStore(public, rt, opts)
	registerLogStore(rt, opts)
	registerSystemLogs(rt, opts)
	rt.handle(auth.Read, "GET /api/overview/bandwidth", func(w http.ResponseWriter, r *http.Request) {
		if opts.Flows == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "flow store not available"})
			return
		}
		q, err := bandwidthQuery(r, opts.Now())
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		res, err := opts.Flows.Bandwidth(r.Context(), q)
		if queryError(w, r, opts.Logger, "bandwidth", err) {
			return
		}
		writeJSON(w, http.StatusOK, withIncomplete{Result: res, IncompleteFrom: incompleteFrom(opts),
			Changes: classificationChanges(r, opts, q.From, q.To, q.Exporter)})
	})
	rt.handle(auth.Read, "GET /api/overview/top", func(w http.ResponseWriter, r *http.Request) {
		if opts.Flows == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "flow store not available"})
			return
		}
		bq, err := bandwidthQuery(r, opts.Now())
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		q := flowdata.TopQuery{Dimension: flowdata.TopDimension(r.URL.Query().Get("dimension")), From: bq.From, To: bq.To, Exporter: bq.Exporter, Limit: 10}
		if s := r.URL.Query().Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > flowdata.MaxTopLimit {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("limit must be between 1 and %d", flowdata.MaxTopLimit)})
				return
			}
			q.Limit = n
		}
		switch r.URL.Query().Get("internet") {
		case "":
		case "true":
			q.Internet = true
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "internet must be true"})
			return
		}
		if q.Dimension == flowdata.TopLocalHosts || q.Dimension == flowdata.TopDevices {
			q.HostGroups = hostGroups(r.Context(), opts)
		}
		if q.Dimension == flowdata.TopDevices {
			var err error
			if q.Devices, err = deviceState(r.Context(), opts); queryError(w, r, opts.Logger, "top", err) {
				return
			}
		}
		res, err := opts.Flows.Top(r.Context(), q)
		if errors.Is(err, flowdata.ErrUnknownDimension) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "dimension must be hosts, devices, remotes, protocols, ports, countries or asns"})
			return
		}
		if queryError(w, r, opts.Logger, "top", err) {
			return
		}
		writeJSON(w, http.StatusOK, withIncomplete{Result: res, IncompleteFrom: incompleteFrom(opts)})
	})
	registerGeoIP(rt, opts)
	rt.handle(auth.Read, "/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	public.Handle("/api/", requireSession(rt.mux, opts))
	if opts.OTLP != nil {
		public.Handle("/otlp/", opts.OTLP)
	}
	if opts.Journal != nil {
		public.Handle("/journal/", opts.Journal)
	}
	public.Handle("/", spaHandler(opts.UI, opts.Logger))
	return securityHeaders(http.NewCrossOriginProtection().Handler(public)), rt
}

// securityHeaders keeps other sites from showing Flowmon in a frame, browsers from
// guessing content types, and page addresses from leaving with links to other sites.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// NewServer wraps the handler with timeouts suitable for a small self-hosted dashboard.
func NewServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// withIncomplete adds the "incomplete" boundary to a query result.
type withIncomplete struct {
	Result any `json:"result"`
	// IncompleteFrom is the time after which data may still change (now minus the
	// largest Watermark). The UI shades it.
	IncompleteFrom time.Time `json:"incompleteFrom"`
	// Changes marks when an Exporter's classification changed (charts only).
	Changes []flowstore.ClassificationChange `json:"changes,omitempty"`
	// SharedAddresses are a Device's addresses that other Devices had in the range too. Only
	// Remote IP lists have them: they know no MAC, so they count everything on an address.
	SharedAddresses []flowdata.SharedAddress `json:"sharedAddresses,omitempty"`
}

func incompleteFrom(opts Options) time.Time {
	w := 2 * time.Minute
	if opts.Watermark != nil {
		w = opts.Watermark.MaxWatermark()
	}
	return opts.Now().Add(-w).UTC()
}

// queryError writes the response for a failed query and reports whether there was one.
func queryError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, what string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, flowdata.ErrInvalidRange):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the time range must be positive and at most 2 years"})
	case errors.Is(err, context.Canceled), r.Context().Err() != nil && clickhouseCanceled(err):
		// The client went away (a new keystroke in search, a page left): nothing failed, and no one reads the answer.
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "canceled"})
	default:
		logger.Error(what+" query", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "query failed"})
	}
	return true
}

// clickhouseCanceled reports whether ClickHouse answered that it cancelled the query. A cancel can arrive this way
// instead of as context.Canceled.
func clickhouseCanceled(err error) bool {
	var ex *chproto.Exception
	return errors.As(err, &ex) && ex.Code == chQueryWasCancelled
}

// chQueryWasCancelled is ClickHouse's QUERY_WAS_CANCELLED exception code.
const chQueryWasCancelled = 394

// bandwidthQuery reads from, to (RFC 3339, default the last hour), exporter and points.
func bandwidthQuery(r *http.Request, now time.Time) (flowdata.BandwidthQuery, error) {
	v := r.URL.Query()
	q := flowdata.BandwidthQuery{From: now.Add(-time.Hour), To: now}
	var err error
	if s := v.Get("from"); s != "" {
		if q.From, err = time.Parse(time.RFC3339, s); err != nil {
			return q, errors.New("from must be an RFC 3339 time")
		}
	}
	if s := v.Get("to"); s != "" {
		if q.To, err = time.Parse(time.RFC3339, s); err != nil {
			return q, errors.New("to must be an RFC 3339 time")
		}
	}
	if s := v.Get("exporter"); s != "" {
		if q.Exporter, err = netip.ParseAddr(s); err != nil {
			return q, errors.New("exporter must be an IP address")
		}
	}
	return q, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

const notBuiltPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Flowmon</title></head>
<body style="font-family:system-ui,sans-serif;padding:2rem">
<h1>Flowmon</h1>
<p>The web UI hasn't been built into this binary. Run <code>npm run build</code> in <code>web/</code>, then rebuild.</p>
</body></html>
`

// staticExtensions are file types the UI build can contain. A missing path with one of these
// extensions is a 404 rather than a client-side route.
var staticExtensions = map[string]bool{
	".js": true, ".mjs": true, ".css": true, ".map": true, ".html": true, ".json": true,
	".svg": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true,
	".woff": true, ".woff2": true, ".ttf": true, ".txt": true, ".webmanifest": true,
}

// spaHandler serves files from ui and falls back to index.html for client-side routes.
func spaHandler(ui fs.FS, logger *slog.Logger) http.Handler {
	fileServer := http.FileServerFS(ui)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if info, err := fs.Stat(ui, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					// Vite puts a content hash in every asset file name.
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(name, "assets/") || staticExtensions[path.Ext(name)] {
				// A missing file such as /favicon.png is a 404, not the app. Routes can
				// contain dots (/hosts/10.0.0.1), so only known file types count as files.
				http.NotFound(w, r)
				return
			}
		}

		index, err := fs.ReadFile(ui, "index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if errors.Is(err, fs.ErrNotExist) {
			_, _ = w.Write([]byte(notBuiltPage))
			return
		}
		if err != nil {
			logger.Error("reading index.html", "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(index)
	})
}
