package httpserver

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/metrics"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// LogStoreOptions wires the Log Store card and the footer.
type LogStoreOptions struct {
	Engine logstore.Engine
	// Keeper reports retention and the disk budget; Queue the write queue and the counters.
	Keeper interface{ Status() logstore.Status }
	Queue  interface {
		Stats() logstore.QueueStats
		Counts() map[string]logstore.SourceCounts
		Forget(source string)
	}
	// Purges deletes lines that a user wants gone.
	Purges interface {
		AddSource(ctx context.Context, source string, now time.Time) (string, error)
		Add(ctx context.Context, f logstore.Filter, now time.Time) (string, error)
		Wait(ctx context.Context, id string) (int64, bool, error)
	}
	// Sizes tells what each Data Source takes; nil leaves the route out.
	Sizes interface {
		BySource(ctx context.Context) (map[string]logstore.SourceUse, error)
	}
	// Path is the Log Store's file, for the backup note.
	Path string
	// RetentionDays is how many days of logs are kept now.
	RetentionDays func() int
	// Mover moves the Log Store between engines; the footer says when it does.
	Mover interface {
		Status() storemove.Status
		Describe(id string) string
	}
	// Search sets the limits of the log search routes; the zero value uses the defaults.
	Search LogSearchLimits
}

type logSourceJSON struct {
	Source   string `json:"source"`
	Accepted int64  `json:"accepted"`
	Refused  int64  `json:"refused"`
	Failed   int64  `json:"failed"`
}

// logSizesWait is how long measuring what each Data Source takes may hold a request up.
const logSizesWait = 20 * time.Second

// logSizesJSON is what each Data Source with stored lines takes.
type logSizesJSON struct {
	// Complete is false when measuring takes longer than a request. Ask again: it goes on
	// where it was.
	Complete bool          `json:"complete"`
	Sources  []logSizeJSON `json:"sources"`
}

type logSizeJSON struct {
	Source string `json:"source"`
	Lines  int64  `json:"lines"`
	// Bytes is an estimate, a share of the Log Store's usedBytes.
	Bytes int64 `json:"bytes"`
}

type logStoreJSON struct {
	Engine string `json:"engine"`
	// Path is the DuckDB file, which only the built-in engine has. Location says where the
	// Log Store is otherwise: the connection's name.
	Path          string          `json:"path"`
	Location      string          `json:"location,omitempty"`
	UsedBytes     int64           `json:"usedBytes"`
	FileBytes     int64           `json:"fileBytes"`
	MaxBytes      int64           `json:"maxBytes"`
	Budget        *budgetJSON     `json:"budget,omitempty"`
	RetentionDays int             `json:"retentionDays"`
	Days          int             `json:"days"`
	OldestDay     *time.Time      `json:"oldestDay,omitempty"`
	Queue         queueJSON       `json:"queue"`
	Sources       []logSourceJSON `json:"sources"`
	// Unavailable is why the Log Store can't be read, when it can't; the sizes are then 0.
	Unavailable string `json:"unavailable,omitempty"`
}

type budgetJSON struct {
	Checked  *time.Time  `json:"checked,omitempty"`
	Over     bool        `json:"over"`
	LastDrop *time.Time  `json:"lastDrop,omitempty"`
	Dropped  []time.Time `json:"dropped"`
}

type queueJSON struct {
	Queued   int `json:"queued"`
	Capacity int `json:"capacity"`
	// Retrying is why the Log Store takes no lines right now, while they wait in the queue.
	Retrying string `json:"retrying,omitempty"`
}

func queueOf(st logstore.QueueStats) queueJSON {
	out := queueJSON{Queued: st.Queued, Capacity: st.Capacity}
	if st.Retrying != nil {
		out.Retrying = st.Retrying.Error()
	}
	return out
}

// logStoreStatusJSON is the footer's and the banner's part of /api/status.
type logStoreStatusJSON struct {
	Engine     string `json:"engine"`
	UsedBytes  int64  `json:"usedBytes"`
	MaxBytes   int64  `json:"maxBytes"`
	OverBudget bool   `json:"overBudget"`
	// Retrying is set while the Log Store takes no lines and they wait in the write queue.
	Retrying bool `json:"retrying,omitempty"`
	// MovingTo is the short name of the engine the Log Store is being moved to, while it is.
	MovingTo string `json:"movingTo,omitempty"`
}

// statusDiskLimit is how long /api/status waits for the Log Store's size.
const statusDiskLimit = 2 * time.Second

// diskSoon is e's size, or the zero Disk when it doesn't say within statusDiskLimit. The
// banners wait for /api/status, so a server that hangs must not hold it up, and connecting to
// one goes on for seconds after ctx has ended.
func diskSoon(ctx context.Context, e logstore.Engine) logstore.Disk {
	ctx, cancel := context.WithTimeout(ctx, statusDiskLimit)
	got := make(chan logstore.Disk, 1)
	go func() {
		defer cancel()
		d, _ := e.Disk(ctx)
		got <- d
	}()
	select {
	case d := <-got:
		return d
	case <-ctx.Done():
		return logstore.Disk{}
	}
}

func logStoreStatus(ctx context.Context, opts Options) *logStoreStatusJSON {
	lo := opts.LogStore
	if lo == nil || lo.Engine == nil {
		return nil
	}
	d := diskSoon(ctx, lo.Engine)
	st := lo.Keeper.Status()
	out := &logStoreStatusJSON{Engine: lo.Engine.Name(), UsedBytes: d.Used, MaxBytes: st.MaxBytes, OverBudget: st.Over,
		Retrying: lo.Queue.Stats().Retrying != nil}
	if lo.Mover != nil {
		if m := lo.Mover.Status(); m.Target != "" {
			out.MovingTo = engineNameOf(ctx, opts, m.Target)
		}
	}
	return out
}

func registerLogStore(rt *router, opts Options) {
	lo := opts.LogStore
	if lo == nil || lo.Engine == nil {
		return
	}
	// The card shows sizes and counters, not log content, so it needs only Read; reading
	// Log Lines needs logs:read.
	rt.handle(auth.Read, "GET /api/log-store", func(w http.ResponseWriter, r *http.Request) {
		// A Log Store that can't be read still has a card: it says why, with the queue's counters.
		unavailable := ""
		d, err := lo.Engine.Disk(r.Context())
		if err != nil {
			unavailable = err.Error()
		}
		days, err := lo.Engine.Days(r.Context())
		if err != nil && unavailable == "" {
			unavailable = err.Error()
		}
		st := lo.Keeper.Status()
		path, location := lo.Path, ""
		if lo.Engine.Name() != "duckdb" && lo.Mover != nil {
			path, location = "", lo.Mover.Describe(lo.Mover.Status().Active)
		}
		out := logStoreJSON{Engine: lo.Engine.Name(), Path: path, Location: location, UsedBytes: d.Used, FileBytes: d.File, MaxBytes: st.MaxBytes,
			RetentionDays: lo.RetentionDays(), Days: len(days), Queue: queueOf(lo.Queue.Stats()), Sources: []logSourceJSON{}, Unavailable: unavailable}
		if len(days) > 0 {
			out.OldestDay = &days[0]
		}
		if st.MaxBytes > 0 {
			out.Budget = &budgetJSON{Checked: optionalTime(st.Checked), Over: st.Over, LastDrop: optionalTime(st.LastDrop), Dropped: st.Dropped}
			if out.Budget.Dropped == nil {
				out.Budget.Dropped = []time.Time{}
			}
		}
		p, _ := auth.PrincipalFrom(r.Context())
		for source, c := range lo.Queue.Counts() {
			if source == logstore.FlowmonSource && !p.Can(auth.SystemLogs) {
				continue // Flowmon's own logs are for system:logs only
			}
			out.Sources = append(out.Sources, logSourceJSON{source, c.Accepted, c.Refused, c.Failed})
		}
		sort.Slice(out.Sources, func(i, j int) bool { return out.Sources[i].Source < out.Sources[j].Source })
		writeJSON(w, http.StatusOK, out)
	})
	registerLogSizes(rt, opts)
	registerLogSearch(rt, opts)
}

// registerLogSizes adds what each Data Source takes, apart from the card: it reads lines.
func registerLogSizes(rt *router, opts Options) {
	sizes := opts.LogStore.Sizes
	if sizes == nil {
		return
	}
	rt.handle(auth.Read, "GET /api/log-store/sizes", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), logSizesWait)
		defer cancel()
		out := logSizesJSON{Complete: true, Sources: []logSizeJSON{}}
		use, err := sizes.BySource(ctx)
		switch {
		case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
			out.Complete = false
		case err != nil:
			if r.Context().Err() == nil {
				opts.Logger.Error("measuring what each data source takes of the log store", "err", err)
			}
			errorJSON(w, http.StatusServiceUnavailable, "the log store can't be read")
			return
		}
		p, _ := auth.PrincipalFrom(r.Context())
		for _, source := range slices.Sorted(maps.Keys(use)) {
			if source == logstore.FlowmonSource && !p.Can(auth.SystemLogs) {
				continue // Flowmon's own logs are for system:logs only
			}
			out.Sources = append(out.Sources, logSizeJSON{source, use[source].Lines, use[source].Bytes})
		}
		writeJSON(w, http.StatusOK, out)
	})
}

func writeLogStoreMetrics(ctx context.Context, m *metrics.Writer, opts Options) {
	lo := opts.LogStore
	if lo == nil || lo.Engine == nil {
		return
	}
	if d, err := lo.Engine.Disk(ctx); err == nil {
		m.Gauge("flowmon_logstore_disk_bytes", "Size of the Log Store's files.", float64(d.File))
		m.Gauge("flowmon_logstore_used_bytes", "Space the Log Store's data takes; space of dropped days is reused before the files grow.", float64(d.Used))
	}
	st := lo.Keeper.Status()
	if st.MaxBytes > 0 {
		m.Gauge("flowmon_logstore_max_bytes", "The Log Store's disk budget (FLOWMON_LOG_STORE_MAX_GB).", float64(st.MaxBytes))
		m.Gauge("flowmon_logstore_over_budget", "1 when the Log Store is over its budget with only today's logs left to drop.", boolFloat(st.Over))
	}
	qs := lo.Queue.Stats()
	m.Gauge("flowmon_logstore_queue_length", "Log Lines waiting to be written.", float64(qs.Queued))
	m.Gauge("flowmon_logstore_queue_capacity", "Log Lines the write queue holds before refusing.", float64(qs.Capacity))
	// /metrics has no user, so it never shows Flowmon's own source (system:logs, like the
	// API's per-source counters).
	counts := lo.Queue.Counts()
	delete(counts, logstore.FlowmonSource)
	// A metric's samples stay together, so each one gets its own pass.
	for _, mt := range []struct {
		name, help string
		of         func(logstore.SourceCounts) int64
	}{
		{"flowmon_logstore_lines_accepted_total", "Log Lines queued, by Data Source.", func(c logstore.SourceCounts) int64 { return c.Accepted }},
		{"flowmon_logstore_lines_refused_total", "Log Lines refused because the write queue was full, by Data Source.", func(c logstore.SourceCounts) int64 { return c.Refused }},
		{"flowmon_logstore_lines_failed_total", "Log Lines accepted but not stored because the engine failed, by Data Source.", func(c logstore.SourceCounts) int64 { return c.Failed }},
	} {
		for _, source := range slices.Sorted(maps.Keys(counts)) {
			m.Counter(mt.name, mt.help, float64(mt.of(counts[source])), "source", source)
		}
	}
}
