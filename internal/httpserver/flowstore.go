package httpserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/duckfile"
	"github.com/jkop-xyz/flowmon/internal/flowdata"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// FlowStoreInfo is what the Flow Store reports about itself, and its snapshots.
type FlowStoreInfo interface {
	Disk(ctx context.Context) (duckfile.Disk, error)
	Memory(ctx context.Context) (duckfile.Memory, error)
	Snapshot(ctx context.Context) (*duckfile.Snapshot, error)
}

// FlowStoreOptions wires the Flow Store card, backups and the disk cap warning.
type FlowStoreOptions struct {
	Store FlowStoreInfo
	// Cap says what the disk cap last did.
	Cap interface{ Status() flowdata.CapStatus }
	// Data lists the days of Flow Data.
	Data interface {
		Days(ctx context.Context, t flowdata.Table) ([]time.Time, error)
	}
	// Engine is the built-in engine's short name, "duckdb". With a Mover, the engine that
	// serves Flow Data now is the Mover's.
	Engine string
	// Mover moves Flow Data between engines; the card and the footer say where it is.
	Mover interface {
		Status() storemove.Status
		Describe(id string) string
	}
	// Path is the Flow Store's file, for the restore instructions.
	Path string
	// MaxBytes is FLOWMON_FLOW_STORE_MAX_GB; 0 means no cap.
	MaxBytes int64
	// Pruner drops old Flow Data on request; nil leaves the routes out.
	Pruner interface {
		Preview(ctx context.Context, r flowdata.Retention, now time.Time) (map[flowdata.Table][]time.Time, error)
		Prune(r flowdata.Retention, now time.Time) (<-chan flowdata.PruneResult, error)
	}
	// BackupToken, when set, lets "Authorization: Bearer <token>" download backups
	// without a session, for scheduled backups.
	BackupToken string
}

type capJSON struct {
	Checked  *time.Time `json:"checked,omitempty"`
	Over     bool       `json:"over"`
	LastDrop *time.Time `json:"lastDrop,omitempty"`
	Dropped  []string   `json:"dropped"`
	// Waiting says the cap is held back by a move of Flow Data.
	Waiting bool `json:"waiting,omitempty"`
}

type flowStoreJSON struct {
	// Engine is the short name of the engine Flow Data is in. Path is the Flow Store's file,
	// which holds the state whatever the engine; Location says where Flow Data is when it
	// is not in that file: the connection's name.
	Engine      string     `json:"engine"`
	Location    string     `json:"location,omitempty"`
	Path        string     `json:"path"`
	UsedBytes   int64      `json:"usedBytes"`
	FileBytes   int64      `json:"fileBytes"`
	MaxBytes    int64      `json:"maxBytes"`
	Cap         *capJSON   `json:"cap,omitempty"`
	MemoryBytes int64      `json:"memoryBytes"`
	MemoryLimit string     `json:"memoryLimit"`
	Threads     int        `json:"threads"`
	RawDays     int        `json:"rawDays"`
	OldestRaw   *time.Time `json:"oldestRawDay,omitempty"`
	BackupToken bool       `json:"backupToken"`
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// flowStoreStatus is the footer's and the banner's part of /api/status: the engine, and
// whether the Flow Store is over its cap.
type flowStoreStatusJSON struct {
	// Engine is the engine's short name, such as "duckdb"; the footer shows it.
	Engine    string `json:"engine"`
	UsedBytes int64  `json:"usedBytes"`
	MaxBytes  int64  `json:"maxBytes"`
	OverCap   bool   `json:"overCap"`
	// MovingTo is the short name of the engine Flow Data is being moved to, while it is.
	MovingTo string `json:"movingTo,omitempty"`
}

// flowDataEngine is the short name of the engine that serves Flow Data, and where it is when
// that is not the built-in DuckDB: the connection's name.
func flowDataEngine(ctx context.Context, opts Options) (engine, location string) {
	fo := opts.FlowStore
	if fo.Mover == nil {
		return fo.Engine, ""
	}
	active := fo.Mover.Status().Active
	if active == storemove.Builtin {
		return fo.Engine, ""
	}
	return engineNameOf(ctx, opts, active), fo.Mover.Describe(active)
}

// flowDataSize is the bytes Flow Data takes, and the bytes of the Flow Store's file, which
// holds the state whatever engine Flow Data is in.
func flowDataSize(ctx context.Context, opts Options) (used, file int64, err error) {
	fo := opts.FlowStore
	d, err := fo.Store.Disk(ctx)
	used, file = d.Used, d.File
	if _, location := flowDataEngine(ctx, opts); location != "" {
		if sz, ok := fo.Data.(interface {
			Size(context.Context) (int64, error)
		}); ok {
			used, err = sz.Size(ctx)
		}
	}
	return used, file, err
}

func flowStoreStatus(ctx context.Context, opts Options) *flowStoreStatusJSON {
	fo := opts.FlowStore
	if fo == nil || fo.Store == nil {
		return nil
	}
	used, _, _ := flowDataSize(ctx, opts)
	engine, _ := flowDataEngine(ctx, opts)
	out := &flowStoreStatusJSON{Engine: engine, UsedBytes: used, MaxBytes: fo.MaxBytes, OverCap: fo.Cap.Status().Over}
	if fo.Mover != nil {
		if m := fo.Mover.Status(); m.Target != "" {
			out.MovingTo = engineNameOf(ctx, opts, m.Target)
		}
	}
	return out
}

func registerFlowStore(public *http.ServeMux, rt *router, opts Options) {
	fo := opts.FlowStore
	if fo == nil || fo.Store == nil {
		return
	}
	rt.handle(auth.Read, "GET /api/flow-store", func(w http.ResponseWriter, r *http.Request) {
		used, file, err := flowDataSize(r.Context(), opts)
		if queryError(w, r, opts.Logger, "flow store disk", err) {
			return
		}
		m, err := fo.Store.Memory(r.Context())
		if queryError(w, r, opts.Logger, "flow store memory", err) {
			return
		}
		engine, location := flowDataEngine(r.Context(), opts)
		out := flowStoreJSON{Engine: engine, Location: location, Path: fo.Path, UsedBytes: used, FileBytes: file, MaxBytes: fo.MaxBytes,
			MemoryBytes: m.Used, MemoryLimit: m.Limit, Threads: m.Threads, BackupToken: fo.BackupToken != ""}
		if fo.MaxBytes > 0 {
			c := fo.Cap.Status()
			out.Cap = &capJSON{Checked: optionalTime(c.Checked), Over: c.Over, Waiting: c.Waiting, LastDrop: optionalTime(c.LastDrop), Dropped: c.Dropped}
			if out.Cap.Dropped == nil {
				out.Cap.Dropped = []string{}
			}
		}
		days, _ := fo.Data.Days(r.Context(), flowdata.TableFlows)
		out.RawDays = len(days)
		if len(days) > 0 {
			out.OldestRaw = &days[0]
		}
		writeJSON(w, http.StatusOK, out)
	})

	registerFlowPrune(rt, opts)
	session := requireSession(requirePermission(auth.Backup, routeGate{}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveBackup(w, r, opts, currentUser(r.Context()))
	})), opts)
	public.Handle("GET /api/flow-store/backup", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if fo.BackupToken == "" || !isBearer || auth.IsTokenBearer(r.Header.Get("Authorization")) {
			session.ServeHTTP(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(fo.BackupToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="flowmon backup"`)
			errorJSON(w, http.StatusUnauthorized, "wrong backup token")
			return
		}
		serveBackup(w, r, opts, "FLOWMON_BACKUP_TOKEN")
	}))
}

// serveBackup takes a snapshot of the Flow Store and sends it as a download; by says
// who asked, for the log.
func serveBackup(w http.ResponseWriter, r *http.Request, opts Options, by string) {
	start := time.Now()
	// A large backup takes longer to take and to send than the server's write timeout allows.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	ctx, done := opts.untilStopping(w, r)
	defer done()
	sn, err := opts.FlowStore.Store.Snapshot(ctx)
	if errors.Is(err, duckfile.ErrSnapshotRunning) {
		errorJSON(w, http.StatusConflict, "a backup is already being taken; try again when it's done")
		return
	}
	if err != nil && opts.stopping() {
		opts.Logger.Warn("Flow Store backup not taken: Flowmon is stopping", "by", by)
		w.Header().Set("Retry-After", "60")
		errorJSON(w, http.StatusServiceUnavailable, "Flowmon is stopping; take the backup again when it is back")
		return
	}
	if err != nil {
		opts.Logger.Error("Flow Store backup", "err", err, "by", by)
		errorJSON(w, http.StatusInternalServerError, "taking the backup failed; the log says why")
		return
	}
	defer sn.Close()
	name := "flowmon-flows-" + opts.Now().UTC().Format("20060102-150405") + ".duckdb"
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(sn.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	n, err := io.Copy(w, sn)
	if err != nil {
		// Less than the Content-Length was sent, so the client knows it isn't whole.
		opts.Logger.Warn("Flow Store backup not fully sent", "err", err, "stopping", opts.stopping(), "bytes", n, "by", by)
		return
	}
	opts.Logger.Info("Flow Store backup sent", "bytes", n, "took", time.Since(start).Round(time.Millisecond), "by", by)
}
