// Command flowmon is the Flowmon collector, API and web UI in one binary.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	// The image has no tzdata, and a Syslog Data Source names the zone of its senders.
	_ "time/tzdata"

	"github.com/jkop-xyz/flowmon/internal/adguard"
	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/capture"
	"github.com/jkop-xyz/flowmon/internal/classify"
	"github.com/jkop-xyz/flowmon/internal/collector"
	"github.com/jkop-xyz/flowmon/internal/config"
	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/devices"
	"github.com/jkop-xyz/flowmon/internal/domains"
	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/enrichment"
	"github.com/jkop-xyz/flowmon/internal/exporters"
	"github.com/jkop-xyz/flowmon/internal/flow"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/flowdata/duckdb"
	"github.com/jkop-xyz/flowmon/internal/flowjoin"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
	"github.com/jkop-xyz/flowmon/internal/geoip"
	"github.com/jkop-xyz/flowmon/internal/healthcheck"
	"github.com/jkop-xyz/flowmon/internal/hosts"
	"github.com/jkop-xyz/flowmon/internal/httpserver"
	"github.com/jkop-xyz/flowmon/internal/ingest"
	"github.com/jkop-xyz/flowmon/internal/interfaces"
	"github.com/jkop-xyz/flowmon/internal/journalupload"
	"github.com/jkop-xyz/flowmon/internal/logreceive"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	logclickhouse "github.com/jkop-xyz/flowmon/internal/logstore/clickhouse"
	logduckdb "github.com/jkop-xyz/flowmon/internal/logstore/duckdb"
	"github.com/jkop-xyz/flowmon/internal/notify"
	"github.com/jkop-xyz/flowmon/internal/otlplogs"
	"github.com/jkop-xyz/flowmon/internal/oui"
	"github.com/jkop-xyz/flowmon/internal/ownlog"
	"github.com/jkop-xyz/flowmon/internal/reprocess"
	"github.com/jkop-xyz/flowmon/internal/routeros"
	"github.com/jkop-xyz/flowmon/internal/secret"
	"github.com/jkop-xyz/flowmon/internal/services"
	"github.com/jkop-xyz/flowmon/internal/settings"
	"github.com/jkop-xyz/flowmon/internal/setup"
	"github.com/jkop-xyz/flowmon/internal/snmp"
	"github.com/jkop-xyz/flowmon/internal/sso"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storeengine/clickhouse"
	"github.com/jkop-xyz/flowmon/internal/storemove"
	"github.com/jkop-xyz/flowmon/internal/syslogrecv"
	"github.com/jkop-xyz/flowmon/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `Usage: flowmon <command>

Commands:
  serve                          Run the collector, API and web UI (default)
  healthcheck                    Exit 0 if the local server is healthy, 1 otherwise
  admin reset-password <user>    Set a new password for an account
  admin reset-2fa <user>         Turn off two-factor sign-in for an account
  version                        Print the version

Configuration is read from FLOWMON_* environment variables.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}

	switch cmd {
	case "serve":
		return serve(stderr)
	case "healthcheck":
		return check(stderr)
	case "admin":
		return admin(args[1:], stdin, stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, version)
		return 0
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
		return 2
	}
}

// newLogger builds Flowmon's logger: stdout, the ring buffer and, once Attach is called,
// the Log Store, all at the level the switch holds and with secrets masked (#219).
func newLogger(cfg config.Config, w io.Writer, levels *ownlog.LevelSwitch, ring *ownlog.Ring) (*slog.Logger, *ownlog.Handler) {
	opts := &slog.HandlerOptions{Level: levels.Var}
	var out slog.Handler = slog.NewTextHandler(w, opts)
	if cfg.LogFormat == "json" {
		out = slog.NewJSONHandler(w, opts)
	}
	h := ownlog.NewHandler(out, levels.Var, ring, "")
	return slog.New(h), h
}

func serve(stderr io.Writer) int {
	cfg, err := config.FromEnv()
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 2
	}
	levels := ownlog.NewLevelSwitch(cfg.LogLevel, nil, nil)
	ring := ownlog.NewRing(ownlog.DefaultRingSize)
	baseLogger, logHandler := newLogger(cfg, stderr, levels, ring)
	slog.SetDefault(baseLogger)
	// Each subsystem gets a logger of its own, so a record says where it came from and
	// System logs can filter by it.
	component := func(name string) *slog.Logger { return baseLogger.With("component", name) }
	logger := component("flowmon")
	logsLogger := component(ownlog.LogsComponent)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var debugCapture *capture.Writer
	if cfg.DebugCapture != "" {
		debugCapture, err = capture.Open(capture.Options{
			Path:         cfg.DebugCapture,
			MaxFileBytes: cfg.DebugCaptureMaxBytes,
			MaxFiles:     cfg.DebugCaptureFiles,
			MaxDuration:  cfg.DebugCaptureMaxDuration,
		}, time.Now())
		if err != nil {
			logger.Error("debug capture", "err", err)
			return 1
		}
		defer debugCapture.Close()
		logger.Warn("debug capture is on: received datagrams are written to disk and contain private traffic metadata",
			"path", cfg.DebugCapture, "max_duration", cfg.DebugCaptureMaxDuration)
	}

	settingsEnv, err := settings.FromConfig(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 2
	}

	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		logger.Error("data directory", "err", err)
		return 1
	}
	flowStorePath := filepath.Join(cfg.DataDir, "flows.duckdb")
	file, err := duckfile.Open(ctx, flowStorePath, duckfile.Options{
		MemoryLimit: cfg.FlowStoreMemoryLimit,
		Threads:     cfg.FlowStoreThreads,
		Logger:      component("migrations"),
	})
	if err != nil {
		logger.Error("flow store", "err", err)
		return 1
	}
	defer file.Close()
	// Settings and state, and the bulk Flow Data: the Flow Data engine is the DuckDB one in
	// the same file.
	store, err := flowstore.New(ctx, file)
	if err != nil {
		logger.Error("flow store", "err", err)
		return 1
	}
	box, err := secret.LoadOrCreate(filepath.Join(cfg.DataDir, "secret.key"))
	if err != nil {
		logger.Error("secret key", "err", err)
		return 1
	}
	// External storage engines the Stores card can connect to, and move a store to (ADR 0010).
	storage, err := storeengine.NewConnections(storeengine.NewRegistry(clickhouse.Engine()), store, box, os.LookupEnv)
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 2
	}
	// Flow Data is in the built-in DuckDB, in the file above, until it is moved to an
	// external engine (#235). Which engine serves it is kept in state; the Router is the
	// Store everything else holds, so a move switches it all at once.
	builtinData, err := duckdb.New(ctx, file)
	if err != nil {
		logger.Error("flow store", "err", err)
		return 1
	}
	openFlowData := flowDataOpener(builtinData, storage)
	flowActiveID, err := storemove.ActiveID(ctx, store, "flows")
	if err != nil {
		logger.Error("flow store placement", "err", err)
		return 1
	}
	flowSide, err := openFlowData(ctx, flowActiveID)
	flowDataOK := err == nil
	if !flowDataOK {
		// Flowmon keeps running, so the pages say why they are empty and the Log Store says
		// what went wrong. The engine is opened again every 30 seconds.
		logger.Error("the Flow Store's engine can't be opened; Flows are not stored and its pages fail until it is back", "engine", flowActiveID, "err", err)
		flowSide = &flowdata.Side{Store: flowdata.NewUnavailable(err)}
	}
	data := flowdata.NewRouter(flowSide, component("storemove"))
	defer data.Close()
	diskCap := &flowdata.Cap{}
	both := flowjoin.Joined{Store: data, State: store}
	// The SNMP pages read Flow Data and state together.
	counters := httpserver.Counters{InterfaceData: data, InterfaceState: store}

	// Local Networks and retention: environment variables win, then what was set in
	// Settings, then the defaults.
	collectionSettings, err := settings.Load(ctx, store, settingsEnv)
	if err != nil {
		logger.Error("settings", "err", err)
		return 1
	}
	classifier := classify.New(collectionSettings.Current().LocalNetworks)

	// The Log Store has its own file and its own writer, so a burst of logs never waits
	// on, or slows, flow ingest (ADR 0008). Which engine serves it is kept in state: the
	// built-in DuckDB until it is moved (#225).
	logStorePath := filepath.Join(cfg.DataDir, "logs.duckdb")
	openLogEngine := func(ctx context.Context, id string) (logstore.Engine, error) {
		if id == storemove.Builtin {
			e, err := logduckdb.Open(ctx, logStorePath, logduckdb.Options{
				MemoryLimit: cfg.LogStoreMemoryLimit,
				Threads:     cfg.LogStoreThreads,
				Logger:      component("migrations"),
			})
			if err != nil {
				return nil, err
			}
			return e, nil
		}
		name, v, err := storage.Values(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("connection %q: %w", id, err)
		}
		if name != "clickhouse" {
			return nil, fmt.Errorf("connection %q: engine %q can't hold the Log Store", id, name)
		}
		e, err := logclickhouse.Open(ctx, v)
		if err != nil {
			return nil, err
		}
		return e, nil
	}
	logActiveID, err := storemove.ActiveID(ctx, store, "logs")
	if err != nil {
		logger.Error("log store placement", "err", err)
		return 1
	}
	var logEngine logstore.Engine
	logStoreOK := true
	logEngine, err = openLogEngine(ctx, logActiveID)
	if err != nil {
		// Flowmon keeps running without the Log Store, so System logs can still say why
		// from the ring buffer. Flows and everything else don't depend on it (ADR 0008).
		logsLogger.Error("the Log Store can't be opened; Data Sources are told to retry later and System logs shows memory only", "engine", logActiveID, "err", err)
		logEngine, logStoreOK = logstore.Unavailable(err), false
	}
	logRouter := logstore.NewRouter(logEngine, logsLogger)
	logEngine = logRouter
	defer logEngine.Close()
	// Receivers write through the queue. It drains before the engine closes.
	wholeDays := func(d time.Duration) int { return int(math.Ceil(d.Hours() / 24)) }
	logRetentionDays := func() int { return wholeDays(collectionSettings.Current().LogRetention) }
	logQueue := logstore.NewQueue(logEngine, logstore.QueueOptions{Logger: logsLogger, RetentionDays: func(source string) int {
		return wholeDays(collectionSettings.Current().LogRetentionOf(source))
	}})
	closeLogs := sync.OnceFunc(func() {
		logHandler.Detach()
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := logQueue.Close(closeCtx); err != nil {
			logger.Warn("writing the last logs", "err", err)
		}
	})
	defer closeLogs()
	// Flowmon's own records go to the Log Store too, from the ones logged on the way up.
	if logStoreOK {
		logHandler.Attach(logQueue)
	} else {
		// An external engine that was down at start is opened again when it is back, and
		// Flowmon's own logs then go to it too.
		go retryLogEngine(ctx, logsLogger, logRouter, func(c context.Context) (logstore.Engine, error) { return openLogEngine(c, logActiveID) },
			func() { logHandler.Attach(logQueue) })
	}
	logPurges, err := logstore.LoadPurges(ctx, store)
	if err != nil {
		logger.Error("deleted Data Sources whose log lines are to be deleted", "err", err)
		return 1
	}
	logKeeper := &logstore.Keeper{Engine: logEngine, Purges: logPurges, MaxBytes: cfg.LogStoreMaxBytes, Logger: logsLogger,
		SourceRetention: func() map[string]time.Duration {
			v := collectionSettings.Current()
			own := map[string]time.Duration{}
			maps.Copy(own, v.SourceLogRetention)
			own[logstore.FlowmonSource] = min(v.SystemLogRetention, v.LogRetention)
			return own
		}, RetentionDays: logRetentionDays}
	go logKeeper.Run(ctx, 10*time.Minute)

	ifaceRegistry, err := interfaces.Load(ctx, store)
	if err != nil {
		logger.Error("interfaces", "err", err)
		return 1
	}
	resolver := &geoip.Resolver{}
	geo := geoip.NewManager(geoip.Options{
		Dir: cfg.GeoIPDir, DownloadDir: filepath.Join(cfg.DataDir, "geoip-downloads"), Download: cfg.GeoIPDownload,
		MaxMindAccountID: cfg.MaxMindAccountID, MaxMindLicenseKey: cfg.MaxMindLicenseKey,
		Locks:     geoip.Locks{Download: cfg.GeoIPDownloadFromEnv, MaxMind: cfg.MaxMindAccountID != ""},
		UserAgent: "flowmon/" + version, Logger: component("geoip"),
	}, resolver)
	geoSettings, err := geoip.LoadSettings(ctx, store, box, geo)
	if err != nil {
		logger.Error("GeoIP settings", "err", err)
		return 1
	}
	geo.Load() // what is already on disk, so the first Flows are enriched

	allowlist, err := classify.ParseLocalNetworks(cfg.ExporterAllowlist)
	if err != nil {
		fmt.Fprintln(stderr, "configuration error: FLOWMON_EXPORTER_ALLOWLIST:", err)
		return 2
	}
	registry, err := exporters.Load(ctx, exporters.Options{Persister: store, AutoAccept: cfg.ExporterAutoAccept, Allowlist: allowlist})
	if err != nil {
		logger.Error("exporters", "err", err)
		return 1
	}

	knownRouters, err := store.RouterMACs(ctx)
	if err != nil {
		logger.Error("router MACs", "err", err)
		return 1
	}
	recent, err := store.DeviceAddresses(ctx)
	if err != nil {
		logger.Error("device addresses", "err", err)
		return 1
	}
	var sightings []devices.Sighting
	for _, d := range recent {
		if time.Since(d.LastSeen) < devices.AddressTTL {
			sightings = append(sightings, devices.Sighting{Address: d.Address, MAC: d.MAC, At: d.LastSeen})
		}
	}
	assigner := devices.New(devices.Options{
		Known:  routerMACsFrom(knownRouters),
		Recent: sightings,
		Learned: func(r devices.Router) {
			if err := store.AddRouterMAC(context.Background(), flowstore.RouterMAC(r)); err != nil {
				logger.Error("saving a router MAC", "mac", r.MAC.String(), "err", err)
			}
		},
		Logger: component("devices"),
	})
	// Domain Attribution: the lookups stored before, then each one AdGuard Home sources
	// store as they come.
	attributor := domains.NewAttributor()
	loadLookups(ctx, logger, data, attributor, time.Now())
	attribute := func(f *flow.Flow) {
		if f.Domain == "" && (f.Direction == flow.DirectionInbound || f.Direction == flow.DirectionOutbound) {
			f.Domain = attributor.Name(f.Local, f.Peer, f.Start)
		}
	}
	enrich := func(f *flow.Flow) {
		resolver.Enrich(f)
		assigner.Assign(f)
		attribute(f)
	}
	pipeline := ingest.New(ingest.Options{Writer: data, Observe: store.SaveDeviceAddresses, Classifier: classifier, Enrich: enrich, Logger: component("ingest"), WatermarkOverride: cfg.WatermarkOverride,
		SamplingRate:   registry.SamplingRate,
		MultiplePoints: registry.MultiplePoints,
		OnInterfaceName: func(exp netip.Addr, idx uint32, name string, at time.Time) {
			if _, err := ifaceRegistry.SetName(context.Background(), exp, idx, name, interfaces.SourceOptions, at); err != nil {
				logger.Warn("saving an interface name from an Options Template", "exporter", exp.String(), "err", err)
			}
		}})
	pipelineCtx, stopPipeline := context.WithCancel(ctx)
	var pipelineDone sync.WaitGroup
	pipelineDone.Add(1)
	go func() {
		defer pipelineDone.Done()
		pipeline.Run(pipelineCtx)
	}()
	// Runs before store.Close (defers are LIFO), on every exit path: the pipeline stops
	// and writes its last batch before the store closes.
	defer func() {
		stopPipeline()
		pipelineDone.Wait()
	}()

	go geo.Run(pipelineCtx)

	classifier.SetInterfaces(interfaceClassification{registry, ifaceRegistry})
	classifier.SetRoles(registry)
	collectionSettings.OnChange(func(v settings.Values) {
		before := classifier.LocalNetworks()
		classifier.SetLocalNetworks(v.LocalNetworks)
		if slices.Equal(before, v.LocalNetworks) {
			return
		}
		// Flows from now on are classified with the new Local Networks; charts mark when.
		now := time.Now()
		for _, c := range registry.Configs() {
			if c.Status != exporters.StatusApproved {
				continue
			}
			if err := store.AddClassificationChange(context.Background(), c.Address, now, "Local Networks changed"); err != nil {
				logger.Warn("recording a classification change", "exporter", c.Address.String(), "err", err)
			}
		}
		logger.Info("local networks changed", "networks", v.LocalNetworks)
	})
	reprocessor := reprocess.New(data, store.SaveDeviceAddresses, func(f *flow.Flow) {
		peer := f.Peer
		classifier.Classify(f, f.End)
		// A Flow keeps the enrichment it was stored with, unless its Peer changed; then
		// the new Peer is looked up in today's databases, the best there is.
		if f.Peer != peer {
			resolver.Enrich(f)
		}
		// Devices come from the stored fields, so reprocessing fills them in for Flows
		// stored before Flowmon knew Devices.
		assigner.Assign(f)
		attribute(f)
	}, component("reprocess"))
	diskCap.Hold = func() bool { return reprocessor.Status().Running }
	pruner := flowdata.NewPruner(pipelineCtx, data, pipeline.LateFor)
	pruner.Hold, reprocessor.Hold = diskCap.Hold, pruner.Running
	go maintain(pipelineCtx, component("retention"), component("rollup"), store, data, diskCap, pipeline, func() flowdata.Retention { return collectionSettings.Current().Retention }, cfg.FlowStoreMaxBytes)

	sourceEnv, err := datasource.FromEnviron(os.Environ())
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 2
	}
	dnsServers := adguard.NewServers(component("datasource.adguard"))
	adguardKind := adguard.New(adguard.Options{
		Store:      data,
		IsExporter: func(a netip.Addr) bool { _, ok := registry.Config(a); return ok },
		Retention:  func() time.Duration { return collectionSettings.Current().Retention.DNS },
		Stored:     func(qs []flowdata.DNSQuery) { attributor.Add(lookupsFrom(qs)) },
		Listening:  dnsServers.Listening,
		Unresolved: dnsServers.Unresolved,
		Logger:     component("datasource.adguard"),
	})
	// Shutdown waits for it, so a FillDomains cut short ends its mutation before the store closes.
	pipelineDone.Add(1)
	go func() {
		defer pipelineDone.Done()
		fillDomains(pipelineCtx, component("domains"), data, attributor, pipeline.OldestWaiting)
	}()
	// SNMP Data Sources feed an Exporter's interface names, as its own polling did.
	snmpKind := snmp.NewSourceKind(snmp.SourceOptions{Writer: data, Interfaces: store, Health: data, HealthState: store, Logger: component("datasource.snmp"),
		Names: func(src datasource.Source, names map[uint32]string, at time.Time) {
			a, ok := snmp.ExporterOf(src.Settings)
			if !ok || registry.Status(a) != exporters.StatusApproved {
				return
			}
			for idx, name := range names {
				if _, err := ifaceRegistry.SetName(context.Background(), a, idx, name, interfaces.SourceSNMP, at); err != nil {
					logger.Warn("saving an interface name from SNMP", "exporter", a.String(), "err", err)
				}
			}
		},
		Neighbors: func(ctx context.Context, src datasource.Source, at time.Time, ns []snmp.Neighbor) error {
			return store.SaveNeighbors(ctx, src.ID, at, deviceNeighbors(ns, classifier.LocalNetworks(), assigner, at))
		}})
	// Every log Data Source writes through one sink that redacts Data Source keys from the
	// lines, so a key a sender logs never sits in the logs it unlocks.
	logSink := logreceive.RedactingSink(logQueue)
	otlpKind := otlplogs.New(otlplogs.Options{Sink: logSink, Logger: component("datasource.otlp")})
	journalKind := journalupload.New(journalupload.Options{Sink: logSink, Store: logEngine, Logger: component("datasource.journal")})
	syslogKind := syslogrecv.New(syslogrecv.Options{Sink: logSink, DataDir: cfg.DataDir, Logger: component("datasource.syslog")})
	sources, err := datasource.New(datasource.Options{Store: store, Box: box, Kinds: []datasource.Kind{adguardKind, snmpKind, otlpKind, journalKind, syslogKind}, Env: sourceEnv, Logger: baseLogger})
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 2
	}
	if err := sources.Load(ctx); err != nil {
		// Data Sources are optional; Flow collection starts regardless.
		logger.Error("stored data sources unavailable", "err", err)
	}
	moveExporterSNMP(ctx, logger, store, snmp.NewSettings(store, box), sources, registry)
	sources.Start(pipelineCtx)
	go dnsServers.Run(pipelineCtx, sources.List)
	// Where DNS is meant to go: the detector and the Device page tell a bypass from it.
	dnsServerAddrs := func() (map[netip.Addr]bool, bool) { return dnsServers.Addrs(sources.List()) }

	notifications := notify.New(notify.Options{Store: store, Box: box, Version: version, Logger: component("notify"),
		PublicURL: func() string { return collectionSettings.Current().PublicURL }})
	if err := notifications.Load(ctx); err != nil {
		// Notifications are optional; Flow collection starts regardless.
		logger.Error("stored notification channels unavailable", "err", err)
	}

	// The SNMP Data Source that polls an Exporter: an enabled one first.
	snmpSourceFor := func(a netip.Addr) (datasource.Status, bool) {
		var found datasource.Status
		ok := false
		for _, src := range sources.List() {
			if e, is := snmp.ExporterOf(src.Settings); src.Kind == "snmp" && is && e == a && (!ok || src.Enabled && !found.Enabled) {
				found, ok = src, true
			}
		}
		return found, ok
	}

	gate := collector.GateFunc(func(a netip.Addr) collector.Admission {
		switch registry.Status(a) {
		case exporters.StatusApproved:
			return collector.AdmitAccept
		case exporters.StatusIgnored:
			return collector.AdmitIgnore
		}
		return collector.AdmitPending
	})

	coll := collector.New(collector.Options{
		MaxExporters:  cfg.MaxExporters,
		ReceiveBuffer: cfg.UDPReceiveBuffer,
		Capture:       debugCapture,
		Logger:        component("collector"),
		Sink:          pipeline,
		Gate:          gate,
	})
	registry.OnChange(coll.Decided)
	for _, addr := range cfg.FlowUDPAddrs {
		if err := coll.ListenUDP(ctx, addr); err != nil {
			logger.Error("collector", "err", err)
			return 1
		}
	}

	proxies, err := classify.ParseLocalNetworks(cfg.TrustedProxies)
	if err != nil {
		fmt.Fprintln(stderr, "configuration error: FLOWMON_TRUSTED_PROXIES:", err)
		return 2
	}
	holder := &appstore.Holder{}
	logMover := newLogMover(store, logRouter, openLogEngine, storage, holder, component("storemove"))
	if err := logMover.Resume(ctx); err != nil {
		logger.Error("resuming the Log Store move", "err", err)
		return 1
	}
	defer logMover.Close()
	flowMover := newFlowMover(store, data, openFlowData, storage, holder, component("storemove"), cfg.DataDir, func() error {
		if reprocessor.Status().Running {
			return errors.New("a reprocess is running; start the move when it is done")
		}
		return nil
	})
	// Resumed even when its engine is down at start: the move waits for it, and the engines it
	// uses can't be removed meanwhile.
	if err := flowMover.Resume(ctx); err != nil {
		logger.Error("resuming the Flow Store move", "err", err)
		return 1
	}
	if !flowDataOK {
		go retryFlowEngine(ctx, component("storemove"), data, func(c context.Context) (*flowdata.Side, error) { return openFlowData(c, flowActiveID) })
	}
	defer flowMover.Close()
	storage.Guard(func(id string) bool { return logMover.Uses(id) || flowMover.Uses(id) })
	defer func() {
		if s := holder.Get(); s != nil {
			s.Close()
		}
	}()
	levels.SetAudit(levelAuditor(holder, logger))
	authManager := auth.NewManager(holder.Get, auth.Options{
		Proxies:       auth.Proxies{Trusted: proxies},
		SecureCookies: auth.SecureCookies(cfg.SecureCookies),
		Available:     func() bool { return holder.Health().Available },
		Box:           box,
	})
	go authManager.Watch(ctx, auth.WatchInterval)
	var ssoEnv *sso.Config
	if cfg.OIDC.Issuer != "" {
		c := sso.FromEnv(cfg.OIDC)
		ssoEnv = &c
	}
	ssoManager := sso.New(sso.Options{Env: ssoEnv, Store: holder.Usable, Box: box, Logger: component("auth"),
		PublicURL: func() string { return collectionSettings.Current().PublicURL }, Secure: authManager.SecureCookie})
	// Watch the App Store, so an outage is noticed once, shown in the UI, and skipped
	// by everything that can do without it. Collection never touches it.
	go holder.Monitor(ctx, 15*time.Second, func(h appstore.Health) {
		if h.Available {
			logger.Info("app store available again")
		} else {
			logger.Error("app store unavailable; collection continues, logins and changes to accounts, labels and names wait", "err", h.Error)
		}
	})
	storeCfg, locked, storeErr := appStoreConfig(cfg)
	storeCfg.Logger = component("migrations")
	setupCtl := setup.New(setup.Options{
		Holder: holder, Auth: authManager, BootstrapPath: bootstrapPath(cfg), DefaultSQLitePath: defaultSQLite(cfg),
		Locked: locked, Logger: component("setup"),
		OnConfigured: func(s *appstore.Store) { go expireSessions(ctx, logger, s) },
	})
	announceSetup := func() {
		if st, err := setupCtl.Status(ctx); err == nil && st.Step != setup.StepDone {
			// The token goes to the container's output only. It is a secret, so it never goes
			// through the logger, which would keep it in System logs and the Log Store.
			printSetupToken(stderr, cfg.LogFormat, setupCtl.Token(), time.Now())
			logger.Warn("first-run setup: open the web UI and enter the setup token printed in the container's output", "step", st.Step)
		}
	}
	switch {
	case storeErr == nil:
		openAppStore(ctx, logger, storeCfg, holder, func(s *appstore.Store) {
			if ok, err := setup.SeedAdmin(ctx, s, cfg.AdminUsername, cfg.AdminPassword, time.Now()); err != nil {
				logger.Error("creating the admin account from FLOWMON_ADMIN_USERNAME", "err", err)
			} else if ok {
				logger.Info("admin account created from FLOWMON_ADMIN_USERNAME", "username", cfg.AdminUsername)
				if err := s.AppendAudit(ctx, appstore.AuditEntry{Username: appstore.AuditSystem, Action: "system create user",
					TargetKind: "users", Target: strings.ToLower(strings.TrimSpace(cfg.AdminUsername)), Summary: "admin created from FLOWMON_ADMIN_USERNAME"}); err != nil {
					logger.Error("writing the audit log", "err", err)
				}
			}
			auditLevelOnRestart(ctx, s, levels.State().Base, logger)
			announceSetup()
			go expireSessions(ctx, logger, s)
		})
		if holder.Get() == nil {
			announceSetup()
		}
	case errors.Is(storeErr, errNotConfigured):
		announceSetup()
	default:
		logger.Error("app store configuration", "err", storeErr)
		announceSetup()
	}

	// Reverse DNS and RDAP are cached in the App Store when it is reachable.
	ipCache := func() enrichment.Persister {
		if s := holder.Usable(); s != nil {
			return s
		}
		return nil
	}
	reverseDNS := enrichment.NewReverseDNS(enrichment.ReverseDNSOptions{Store: ipCache, Logger: component("enrichment")})
	go reverseDNS.Run(pipelineCtx)
	rdap := enrichment.NewRDAP(enrichment.RDAPOptions{Store: ipCache, UserAgent: "flowmon/" + version})
	// Local Hosts are named by the resolver that knows them (the router, a Pi-hole), so
	// their names are cached apart from Remote IPs' and kept for less time: DHCP moves them.
	localDNS := enrichment.NewReverseDNS(enrichment.ReverseDNSOptions{
		Resolver: localResolver(cfg.LocalDNSServer), Store: ipCache, Kind: "local-rdns", TTL: time.Hour,
		Allow: func(a netip.Addr) bool {
			return a.IsValid() && !a.IsUnspecified() && !a.IsLoopback() && !a.IsMulticast()
		},
		Logger: component("enrichment"),
	})
	go localDNS.Run(pipelineCtx)
	hostDirectory := hosts.NewDirectory(func() hosts.LabelStore {
		if s := holder.Usable(); s != nil {
			return s
		}
		return nil
	}, localDNS)
	go autoMergeDevices(pipelineCtx, component("devices"), store, hostDirectory)

	// Events become messages: detectors report what changed, the engine records, holds
	// back and sends them (ADR 0006). Both keep their state in the Flow Store.
	nameDevice := deviceNamer(holder)
	// Rules about the WAN read it as the Overview's WAN load chart does.
	wanReader := httpserver.NewWANReader(httpserver.Options{Now: time.Now, Sources: sources, Settings: collectionSettings, InterfaceCounters: counters,
		SNMP: &httpserver.SNMPOptions{SourceFor: snmpSourceFor, Store: counters, WAN: ifaceRegistry.WAN}})
	// Log Rules write a Data Source by its name, and by its ID once it is gone.
	sourceName := func(id string) string {
		for _, src := range sources.List() {
			if src.ID == id {
				return src.Name
			}
		}
		return id
	}
	engine := notify.NewEngine(notify.EngineOptions{Store: store, Channels: notifications, Logger: component("notify"),
		PublicURL: func() string { return collectionSettings.Current().PublicURL },
		Traffic:   both, Logs: logEngine, SourceName: sourceName, DeviceName: nameDevice, Watermark: pipeline.MaxWatermark, WAN: wanReader,
		BypassHeldBy: func() []string {
			var names []string
			for _, src := range sources.List() {
				if dnsServers.Unresolved(src.ID) {
					names = append(names, src.Name)
				}
			}
			return names
		}})
	if err := engine.Seed(ctx); err != nil {
		logger.Error("creating the built-in notification rules", "err", err)
	}
	notifications.OnCreate(engine.ChannelAdded)
	go engine.Run(pipelineCtx)
	notifyUsers := notify.NewUsers(notify.UsersOptions{Store: store, Channels: notifications, Logger: component("notify"),
		Accounts: func(ctx context.Context) ([]notify.Account, error) {
			st := holder.Usable()
			if st == nil {
				return nil, errors.New("the App Store is unavailable")
			}
			users, err := st.ListUsers(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]notify.Account, len(users))
			for i, u := range users {
				out[i] = notify.Account{ID: u.ID, Username: u.Username, Email: u.Email, Disabled: u.Disabled, ReadsLogs: auth.Role(u.Role).Can(auth.LogsRead)}
			}
			return out, nil
		}})
	go notify.RunDetectors(pipelineCtx, component("notify"), time.Minute, time.Now, notifyUsers)
	go notify.RunDetectors(pipelineCtx, component("notify"), notify.DetectInterval, time.Now,
		&notify.FlowsDetector{State: store, Emit: engine, WarnAfter: cfg.NoFlowsWarning,
			Status: func() collector.Status { return httpserver.CollectionSummary(coll, registry) }},
		&notify.DevicesDetector{State: store, Emit: engine, Devices: store, Name: nameDevice},
		&notify.SourcesDetector{State: store, Emit: engine, Sources: sources.List, KindTitle: func(kind string) string {
			for _, k := range sources.Kinds() {
				if k.Name == kind {
					return k.Title
				}
			}
			return kind
		}},
		&notify.ThresholdDetector{State: store, Emit: engine, Rules: store, Traffic: both, WAN: wanReader, Name: nameDevice, Watermark: pipeline.MaxWatermark, Logger: component("notify")},
		&notify.LogsDetector{State: store, Emit: engine, Rules: store, Logs: logEngine, SourceName: sourceName, Logger: component("notify")},
		&notify.DNSBypassDetector{State: store, Emit: engine, Uses: both.DNSUses, Name: nameDevice,
			Enabled: func(ctx context.Context) (bool, error) {
				return engine.RuleOn(ctx, notify.TemplateDNSBypass)
			},
			Sources:    dnsServerAddrs,
			IsExporter: func(a netip.Addr) bool { _, ok := registry.Config(a); return ok }},
		&notify.FirstSeenDetector{State: store, Emit: engine, Seen: both, Name: nameDevice, ASNOwner: data.ASNName,
			Watermark:    pipeline.MaxWatermark,
			LearningDays: func() int { return collectionSettings.Current().LearningDays }})

	reports := notify.NewReports(notify.ReportOptions{Store: store, Channels: notifications, Name: nameDevice, Logger: component("notify"),
		PublicURL: func() string { return collectionSettings.Current().PublicURL }, Watermark: pipeline.MaxWatermark,
		Sources: notify.ReportSources{
			WAN: httpserver.NewWANUsageReader(httpserver.Options{Now: time.Now, Sources: sources, Settings: collectionSettings, InterfaceCounters: counters,
				SNMP: &httpserver.SNMPOptions{SourceFor: snmpSourceFor, Store: counters, WAN: ifaceRegistry.WAN}}),
			Network: func(ctx context.Context, from, to time.Time) ([]flowdata.TrafficRow, error) {
				return both.MinuteTraffic(ctx, flowdata.TrafficNetwork, from, to, false, "")
			},
			Top:     both.Top,
			Domains: data.TopDomains,
			HasDNS: func() bool {
				for _, src := range sources.List() {
					if src.Kind == "adguard" {
						return true
					}
				}
				return false
			},
		}})
	go notify.RunDetectors(pipelineCtx, component("notify"), notify.DetectInterval, time.Now, reports)

	srv := httpserver.NewServer(cfg.HTTPAddr, httpserver.New(httpserver.Options{
		Version:   version,
		UI:        web.Dist(),
		Logger:    component("http"),
		Stopping:  ctx,
		Collector: coll,
		Timing:    pipeline,
		Flows:     both,
		Watermark: pipeline,
		Auth:      authManager,
		SSO:       ssoManager,
		Setup:     setupCtl,
		Exporters: registry,
		Interfaces: &httpserver.InterfaceOptions{
			Registry: ifaceRegistry, Stats: pipeline, Changes: store, Reprocess: reprocessor, RawRetention: func() time.Duration { return collectionSettings.Current().Retention.Raw },
		},
		SNMP:   &httpserver.SNMPOptions{SourceFor: snmpSourceFor, Store: counters, WAN: ifaceRegistry.WAN},
		GeoIP:  geoSettings,
		Remote: &httpserver.RemoteOptions{Store: data, Lookup: resolver, Names: reverseDNS, RDAP: rdap},
		Hosts:  &httpserver.HostOptions{Store: data, Directory: hostDirectory},
		Domains: &httpserver.DomainOptions{Store: data, DNSServerAddrs: dnsServerAddrs, IsExporter: func(a netip.Addr) bool { _, ok := registry.Config(a); return ok }, DNSSources: func() int {
			n := 0
			for _, src := range sources.List() {
				if src.Kind == "adguard" {
					n++
				}
			}
			return n
		}},
		Explorer:          data,
		Settings:          collectionSettings,
		Sources:           sources,
		Notifications:     notifications,
		NotificationUsers: notifyUsers,
		NotificationLog:   engine,
		Reports:           reports,
		Devices:           store,
		DeviceData:        data,
		Search:            store,
		SearchData:        data,
		InterfaceCounters: counters,
		Usage:             data,
		RouterOS:          routeros.NewClient(routeros.Options{UserAgent: "flowmon/" + version}),
		NoFlowsWarning:    cfg.NoFlowsWarning,
		Metrics:           &httpserver.MetricsOptions{Token: cfg.MetricsToken, Pipeline: pipeline, Sources: sources},
		FlowStore: &httpserver.FlowStoreOptions{Store: file, Cap: diskCap, Data: data, Pruner: pruner, Engine: "duckdb", Mover: flowMover, Path: flowStorePath,
			MaxBytes: cfg.FlowStoreMaxBytes, BackupToken: cfg.BackupToken},
		OTLP:    otlpKind.Handler(),
		Journal: journalKind.Handler(),
		LogStore: &httpserver.LogStoreOptions{Engine: logEngine, Keeper: logKeeper, Purges: logPurges, Queue: logQueue, Sizes: logstore.NewSizes(logEngine), Path: logStorePath,
			RetentionDays: logRetentionDays, Mover: logMover},
		SystemLogs: &httpserver.SystemLogsOptions{Ring: ring, Levels: levels, Settings: collectionSettings, Dropped: logHandler.Dropped},
		AppStore:   holder,
		Storage:    storage,
		Moves:      []*storemove.Mover{flowMover, logMover},
		Services: services.NewDirectory(func() services.Store {
			if s := holder.Usable(); s != nil {
				return s
			}
			return nil
		}),
	}))

	errCh := make(chan error, 1)
	go func() {
		logger.Info("flowmon starting", "version", version, "http_addr", cfg.HTTPAddr, "data_dir", cfg.DataDir)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		logger.Error("http server stopped", "err", err)
		return 1
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	err = stopServer(srv, 10*time.Second, logger)
	// The senders have stopped: ctx ended the syslog receivers, and the queue refuses whatever
	// still comes. It closes while the last Flows are written, because with both stores on a
	// server that is down that takes longer than some service managers wait, and the log
	// would not say how many lines were lost. Flowmon's own last records go to stdout only.
	go closeLogs()
	if err != nil {
		logger.Error("shutdown", "err", err)
		return 1
	}
	return 0
}

// stopServer takes no more requests and waits for the open ones, at most for wait. A Live
// tail and a backup end by themselves (httpserver.Options.Stopping). What is still open
// then, such as a long journal upload, is cut off: its client sees that and sends it again,
// so it is no failure of the stop.
func stopServer(srv *http.Server, wait time.Duration, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	err := srv.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		logger.Warn("requests were still open and are cut off", "waited", wait)
		return srv.Close()
	}
	return err
}

// localResolver asks server (host:port) for Local Hosts' names, or the system resolver
// when it is empty.
func localResolver(server string) *net.Resolver {
	if server == "" {
		return net.DefaultResolver
	}
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, server)
	}}
}

// interfaceClassification tells the classifier which Exporters classify by interface
// and what their interfaces' roles were.
type interfaceClassification struct {
	exporters  *exporters.Registry
	interfaces *interfaces.Registry
}

func (i interfaceClassification) ByInterface(a netip.Addr) bool { return i.exporters.ByInterface(a) }

func (i interfaceClassification) Role(a netip.Addr, idx uint32, at time.Time) classify.InterfaceRole {
	return i.interfaces.RoleAt(a, idx, at)
}

// expireSessions deletes expired sessions, old audit log entries and cached IP
// Enrichment every hour.
func expireSessions(ctx context.Context, logger *slog.Logger, s *appstore.Store) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if _, err := s.DeleteExpiredSessions(ctx, time.Now()); err != nil && ctx.Err() == nil {
			logger.Warn("deleting expired sessions", "err", err)
		}
		if _, err := s.ExpireAudit(ctx, time.Now()); err != nil && ctx.Err() == nil {
			logger.Warn("deleting old audit log entries", "err", err)
		}
		if _, err := s.DeleteExpiredIPInfo(ctx, time.Now()); err != nil && ctx.Err() == nil {
			logger.Warn("deleting expired reverse DNS and RDAP results", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// maintain compacts Rollups, builds Top Remote IPs, applies retention and keeps the Flow
// Store under maxBytes (0: no cap) every ten minutes.
func maintain(ctx context.Context, logger, rollupLog *slog.Logger, store *flowstore.Store, data flowdata.Store, diskCap *flowdata.Cap, pipeline *ingest.Pipeline, retention func() flowdata.Retention, maxBytes int64) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		start := time.Now()
		if err := data.Compact(ctx); err != nil && ctx.Err() == nil {
			rollupLog.Error("compacting rollups", "err", err)
		} else {
			rollupLog.Debug("rollups compacted", "took", time.Since(start).String())
		}
		if n, err := data.BuildTopRemote(ctx, time.Now(), pipeline.MaxWatermark()); err != nil && ctx.Err() == nil {
			rollupLog.Error("building Top Remote IPs", "err", err)
		} else {
			rollupLog.Debug("Top Remote IPs built", "periods", n)
		}
		start = time.Now()
		r := retention()
		if diskCap.Hold() {
			r.Raw = 0 // a Reprocess writes the Rollups of a day whose raw Flows go anew from none
		}
		dropped, err := flowdata.ApplyRetention(ctx, data, r, time.Now(), pipeline.LateFor())
		if err != nil && ctx.Err() == nil {
			logger.Error("applying retention", "err", err)
		}
		logger.Debug("retention applied", "dropped_tables", len(dropped), "took", time.Since(start).String())
		if err := store.PruneState(ctx, time.Now(), r.Hour); err != nil && ctx.Err() == nil {
			logger.Error("applying retention to state", "err", err)
		}
		if len(dropped) > 0 {
			logger.Info("retention dropped old data", "tables", dropped)
		}
		if maxBytes > 0 {
			wasOver := diskCap.Status().Over
			dropped, err := diskCap.Enforce(ctx, data, maxBytes, time.Now(), pipeline.LateFor())
			if err != nil && ctx.Err() == nil {
				logger.Error("applying the Flow Store size cap", "err", err)
			}
			if len(dropped) > 0 {
				logger.Warn("the Flow Store size cap dropped data before its retention ended", "tables", dropped, "max_bytes", maxBytes)
			}
			if over := diskCap.Status().Over; over && !wasOver {
				logger.Warn("the Flow Store is over its size cap and nothing more may be dropped yet: a raw day is kept for about 3 hours after it ends, for late Flows. If this lasts, raise FLOWMON_FLOW_STORE_MAX_GB or shorten minute and hour Rollup retention", "max_bytes", maxBytes)
			} else if !over && wasOver {
				logger.Info("the Flow Store is back under its size cap")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func check(stderr io.Writer) int {
	cfg, err := config.FromEnv()
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 1
	}
	url, err := healthcheck.URL(cfg.HTTPAddr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := healthcheck.Check(context.Background(), url); err != nil {
		fmt.Fprintln(stderr, "unhealthy:", err)
		return 1
	}
	return 0
}

// loadLookups gives a the stored lookups that can still name a Flow exported at now or later.
func loadLookups(ctx context.Context, logger *slog.Logger, store flowdata.Store, a *domains.Attributor, now time.Time) {
	qs, err := store.DNSQueries(ctx, now.Add(-domains.Reach), now.Add(time.Minute), 10_000_000)
	if err != nil {
		logger.Error("loading DNS Queries for Domain Attribution", "err", err)
		return
	}
	a.Add(lookupsFrom(qs))
}

// lookupsFrom turns stored DNS Queries into what Domain Attribution needs. Blocked
// lookups name nothing a Flow could have gone to.
func lookupsFrom(qs []flowdata.DNSQuery) []domains.Lookup {
	out := make([]domains.Lookup, 0, len(qs))
	for _, q := range qs {
		if !q.Blocked && len(q.Answers) > 0 {
			out = append(out, domains.Lookup{Time: q.Time, Client: q.Client, Name: q.Name, Answers: q.Answers})
		}
	}
	return out
}

// lateDNS is how far back the late pass looks for Flows stored before their lookup was
// collected: AdGuard Home is polled every 15 s, and a poll can fail for a while. For Flows
// that waited to be written, it counts from when the oldest of them was received.
const lateDNS = 10 * time.Minute

// fillDomains gives domains to Flows stored before their lookup arrived, forgets
// lookups too old to matter, then counts the Flows received DomainRollupDelay ago in
// Domain Rollups, every minute.
func fillDomains(ctx context.Context, logger *slog.Logger, store flowdata.Store, a *domains.Attributor, oldestWaiting func() time.Time) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	// waited is when the oldest Flow was received that waited to be written when the late
	// pass last ran; zero when none did. It may have been written since.
	var waited time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now, waiting := time.Now(), oldestWaiting()
		since := now
		if !waited.IsZero() && waited.Before(now) {
			since = waited
		}
		n, err := store.FillDomains(ctx, since.Add(-lateDNS), a.Name)
		if err != nil && ctx.Err() == nil {
			logger.Error("filling in domains", "err", err)
		} else if n > 0 {
			logger.Debug("domains filled in from late DNS", "flows", n)
		}
		if err == nil || waited.IsZero() {
			waited = waiting
		}
		a.Prune(now)
		// Domain Rollups count a Flow by when it was received, so they don't go past Flows
		// that still wait to be written.
		if !waiting.IsZero() && waiting.Before(now) {
			now = waiting
		}
		if _, err := store.BuildDomainRollups(ctx, now); err != nil && ctx.Err() == nil {
			logger.Error("building Domain Rollups", "err", err)
		}
	}
}

// autoMergeDevices merges Private Addresses that are an earlier Device under a new
// randomized MAC (devices.AutoMerges), every ten minutes. Names come from Host Labels and
// reverse DNS, which may take a round to resolve.
func autoMergeDevices(ctx context.Context, logger *slog.Logger, store *flowstore.Store, dir *hosts.Directory) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		spans, err := store.MACSpans(ctx)
		if err != nil {
			logger.Error("device spans", "err", err)
			continue
		}
		merges, err := store.DeviceMerges(ctx)
		if err != nil {
			logger.Error("device merges", "err", err)
			continue
		}
		merged := map[flow.MAC]flow.MAC{}
		for _, m := range merges {
			merged[m.MAC] = m.Into
		}
		var seen []devices.Seen
		var keys []netip.Prefix
		for _, s := range spans {
			if s.MAC[0]&0x02 == 0 || !s.Latest.IsValid() {
				continue
			}
			seen = append(seen, devices.Seen{MAC: s.MAC, FirstSeen: s.FirstSeen, LastSeen: s.LastSeen, Latest: s.Latest})
			keys = append(keys, netip.PrefixFrom(s.Latest, s.Latest.BitLen()))
		}
		names := map[netip.Addr]string{}
		for k, n := range dir.Names(ctx, keys) {
			names[k.Addr()] = n.Name
		}
		for _, m := range devices.AutoMerges(seen, names, merged) {
			if err := store.MergeDevice(ctx, m.MAC, m.Into, "auto", time.Now()); err != nil {
				logger.Error("merging a Private Address", "mac", m.MAC.String(), "err", err)
				continue
			}
			logger.Info("Private Address merged into the Device it came after, by its name", "mac", m.MAC.String(), "into", m.Into.String())
		}
	}
}

// moveExporterSNMP turns each Exporter's own SNMP settings into an SNMP Data Source,
// once: SNMP moved onto Data Sources (ADR 0005). A setting records that it happened, so a
// source deleted later isn't brought back.
func moveExporterSNMP(ctx context.Context, logger *slog.Logger, store *flowstore.Store, old *snmp.Settings, sources *datasource.Manager, registry *exporters.Registry) {
	const key = "snmp_moved_to_sources"
	if _, done, err := store.Setting(ctx, key); err != nil || done {
		return
	}
	configs, unreadable, err := old.All(ctx)
	if err != nil {
		logger.Error("reading Exporters' SNMP settings to move them", "err", err)
		return
	}
	for _, a := range unreadable {
		logger.Warn("an Exporter's SNMP credentials can't be decrypted, so its settings weren't moved: add it on the Sources page", "exporter", a.String())
	}
	for a, c := range configs {
		name := "SNMP on " + a.String()
		if cfg, ok := registry.Config(a); ok && cfg.Name != "" {
			name = cfg.Name
		}
		st, err := sources.Create(ctx, datasource.Source{Kind: "snmp", Name: name, Enabled: c.Enabled, Settings: snmp.SettingsOf(c, a)})
		if err != nil {
			logger.Warn("an Exporter's SNMP settings couldn't be moved: add it on the Sources page", "exporter", a.String(), "err", err)
			continue
		}
		logger.Info("an Exporter's SNMP settings moved to a Data Source", "exporter", a.String(), "source", st.ID, "enabled", st.Enabled)
	}
	if err := store.SetSettings(ctx, map[string]string{key: "1"}); err != nil {
		logger.Error("recording that SNMP settings moved", "err", err)
	}
}

func routerMACsFrom(rs []flowstore.RouterMAC) []devices.Router {
	out := make([]devices.Router, len(rs))
	for i, r := range rs {
		out[i] = devices.Router(r)
	}
	return out
}

// deviceNeighbors keeps the neighbor-table mappings that are Devices: addresses in the
// Local Networks (not IPv6 link-local ones, which every device has besides its real
// address), and MACs that aren't router hops. Each teaches the Assigner the address's
// MAC, for Flows the address receives.
func deviceNeighbors(ns []snmp.Neighbor, local []netip.Prefix, a *devices.Assigner, at time.Time) []flowstore.NeighborEntry {
	out := make([]flowstore.NeighborEntry, 0, len(ns))
	for _, n := range ns {
		addr := n.Address.Unmap()
		if addr.IsLinkLocalUnicast() || !slices.ContainsFunc(local, func(p netip.Prefix) bool { return p.Contains(addr) }) {
			continue
		}
		if a.Observe(addr, n.MAC, at) {
			out = append(out, flowstore.NeighborEntry{MAC: n.MAC, Address: addr, IfIndex: n.IfIndex})
		}
	}
	return out
}

// deviceNamer names a Device in a message by its label, else its vendor, and always its MAC.
func deviceNamer(holder *appstore.Holder) notify.DeviceNamer {
	return func(ctx context.Context, mac flow.MAC) notify.DeviceRef {
		ref := notify.DeviceRef{MAC: mac.String(), Vendor: oui.Vendor(net.HardwareAddr(mac[:]))}
		if s := holder.Usable(); s != nil {
			if labels, err := s.DeviceLabels(ctx); err == nil {
				ref.Name = labels[ref.MAC]
			}
		}
		return ref
	}
}

// printSetupToken writes the first-run setup token to the container's output, as a JSON
// line when the logs are JSON so a log shipper still parses every line.
func printSetupToken(w io.Writer, format, token string, now time.Time) {
	if format == "json" {
		line, _ := json.Marshal(map[string]string{"time": now.Format(time.RFC3339Nano), "level": "WARN",
			"msg": "first-run setup: open the web UI and enter the setup token", "setup_token": token})
		fmt.Fprintf(w, "%s\n", line)
		return
	}
	fmt.Fprintf(w, "first-run setup: open the web UI and enter this setup token: %s\n", token)
}
