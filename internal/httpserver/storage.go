package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
	"github.com/jkop-xyz/flowmon/internal/storemove"
)

// engineJSON is an engine as the form is built from it. The Ping is not part of it.
type engineJSON struct {
	Name   string              `json:"name"`
	Label  string              `json:"label"`
	Fields []storeengine.Field `json:"fields"`
}

// registerStorage serves Settings, Storage, Stores: the engines a store can use and the
// connections to them. Connections show hosts and users, so Admins only.
func registerStorage(rt *router, opts Options) {
	conns := opts.Storage
	if conns == nil {
		return
	}
	answer := func(w http.ResponseWriter, what string, err error) bool {
		var inv *storeengine.InvalidError
		switch {
		case err == nil:
			return false
		case errors.As(err, &inv):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": inv.Msg, "field": inv.Field})
		case errors.Is(err, storeengine.ErrNotFound):
			errorJSON(w, http.StatusNotFound, err.Error())
		case errors.Is(err, storeengine.ErrLocked), errors.Is(err, storeengine.ErrInUse),
			errors.Is(err, storemove.ErrBusy), errors.Is(err, storemove.ErrOpen), errors.Is(err, storemove.ErrSameEngine), errors.Is(err, storemove.ErrOldCopy),
			errors.Is(err, storemove.ErrNotMoving), errors.Is(err, storemove.ErrNoOldCopy),
			errors.Is(err, storemove.ErrNotPaused), errors.Is(err, storemove.ErrAlreadyPause), errors.Is(err, storemove.ErrSourceDown):
			errorJSON(w, http.StatusBadRequest, err.Error())
		default:
			opts.Logger.Error(what, "err", err)
			errorJSON(w, http.StatusInternalServerError, what+" failed")
		}
		return true
	}
	rt.handle(auth.SettingsWrite, "GET /api/storage", func(w http.ResponseWriter, r *http.Request) {
		list, err := conns.List(r.Context())
		if answer(w, "listing storage connections", err) {
			return
		}
		engines := []engineJSON{}
		for _, e := range conns.Registry().Engines() {
			engines = append(engines, engineJSON{e.Name, e.Label, e.Fields})
		}
		stores := []moveJSON{}
		for _, m := range opts.Moves {
			stores = append(stores, toMoveJSON(m.Status()))
		}
		writeJSON(w, http.StatusOK, map[string]any{"engines": engines, "connections": list, "stores": stores})
	})
	type connectionJSON struct {
		ID     string             `json:"id"`
		Name   string             `json:"name"`
		Engine string             `json:"engine"`
		Values storeengine.Values `json:"values"`
	}
	rt.handle(auth.SettingsWrite, "POST /api/storage/connections", func(w http.ResponseWriter, r *http.Request) {
		var req connectionJSON
		if !readJSON(w, r, &req) {
			return
		}
		c, err := conns.Add(r.Context(), req.Name, req.Engine, req.Values)
		if answer(w, "saving a storage connection", err) {
			return
		}
		opts.Logger.Info("storage connection added", "connection", c.ID, "engine", c.Engine, "name", c.Name, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, c)
	})
	rt.handle(auth.SettingsWrite, "DELETE /api/storage/connections/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if answer(w, "removing a storage connection", conns.Delete(r.Context(), id)) {
			return
		}
		opts.Logger.Info("storage connection removed", "connection", id, "by", currentUser(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
	// Test pings settings before they are saved, or a saved connection by id. The answer
	// is always 200 with the outcome: a server that refuses the login is a result, not a
	// failed request.
	rt.handle(auth.SettingsWrite, "POST /api/storage/test", func(w http.ResponseWriter, r *http.Request) {
		var req connectionJSON
		if !readJSON(w, r, &req) {
			return
		}
		res, err := conns.Test(r.Context(), req.ID, req.Engine, req.Values)
		if answer(w, "testing a storage connection", err) {
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	registerMoves(rt, opts, answer)
}

// moveJSON is a store's engine and move, as the Stores card shows it. Engines are the
// ID of a connection, or "duckdb" for the built-in one.
type moveJSON struct {
	Store         string     `json:"store"`
	Label         string     `json:"label"`
	Phase         string     `json:"phase"`
	Active        string     `json:"active"`
	Target        string     `json:"target,omitempty"`
	Old           string     `json:"old,omitempty"`
	Started       *time.Time `json:"started,omitempty"`
	Switched      *time.Time `json:"switched,omitempty"`
	DaysTotal     int        `json:"daysTotal"`
	DaysCopied    int        `json:"daysCopied"`
	RecordsTotal  int64      `json:"recordsTotal"`
	RecordsCopied int64      `json:"recordsCopied"`
	// ETASeconds is the expected time left; absent until a day has been copied.
	ETASeconds *float64 `json:"etaSeconds,omitempty"`
	Waiting    string   `json:"waiting,omitempty"`
}

func toMoveJSON(s storemove.Status) moveJSON {
	out := moveJSON{Store: s.Store, Label: s.Label, Phase: string(s.Phase), Active: s.Active, Target: s.Target, Old: s.Old,
		Started: optionalTime(s.Started), Switched: optionalTime(s.Switched), DaysTotal: s.DaysTotal, DaysCopied: s.DaysCopied,
		RecordsTotal: s.RecordsTotal, RecordsCopied: s.RecordsCopied, Waiting: s.Waiting}
	if s.ETA != nil {
		e := s.ETA.Seconds()
		out.ETASeconds = &e
	}
	return out
}

// engineNameOf is the short engine name of a connection ID, as /api/status writes it.
func engineNameOf(ctx context.Context, opts Options, id string) string {
	if id == storemove.Builtin || opts.Storage == nil {
		return id
	}
	if list, err := opts.Storage.List(ctx); err == nil {
		for _, c := range list {
			if c.ID == id {
				return c.Engine
			}
		}
	}
	return id
}

func registerMoves(rt *router, opts Options, answer func(http.ResponseWriter, string, error) bool) {
	find := func(w http.ResponseWriter, r *http.Request) *storemove.Mover {
		for _, m := range opts.Moves {
			if m.Name() == r.PathValue("store") {
				return m
			}
		}
		errorJSON(w, http.StatusNotFound, "no such store")
		return nil
	}
	rt.handle(auth.SettingsWrite, "POST /api/storage/moves/{store}", func(w http.ResponseWriter, r *http.Request) {
		m := find(w, r)
		if m == nil {
			return
		}
		var req struct {
			Target string `json:"target"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		from := m.Status().Active
		if err := m.Start(r.Context(), req.Target); answer(w, "starting the move", err) {
			return
		}
		auditSet(r, "storage/moves", m.Name(), "Started moving the "+m.Status().Label+" from "+m.Describe(from)+" to "+m.Describe(req.Target)+".")
		opts.Logger.Info("store move started", "store", m.Name(), "target", req.Target, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, toMoveJSON(m.Status()))
	})
	simple := func(pattern, summary string, do func(*storemove.Mover, *http.Request) error) {
		rt.handle(auth.SettingsWrite, pattern, func(w http.ResponseWriter, r *http.Request) {
			m := find(w, r)
			if m == nil {
				return
			}
			if answer(w, "changing a move", do(m, r)) {
				return
			}
			auditSet(r, "storage/moves", m.Name(), summary)
			writeJSON(w, http.StatusOK, toMoveJSON(m.Status()))
		})
	}
	simple("POST /api/storage/moves/{store}/pause", "Paused the move.", func(m *storemove.Mover, r *http.Request) error { return m.Pause(r.Context()) })
	simple("POST /api/storage/moves/{store}/resume", "Resumed the move.", func(m *storemove.Mover, r *http.Request) error { return m.Continue(r.Context()) })
	simple("POST /api/storage/moves/{store}/cancel", "Cancelled the move.", func(m *storemove.Mover, r *http.Request) error { return m.Cancel(r.Context()) })
	rt.handle(auth.SettingsWrite, "DELETE /api/storage/moves/{store}/old-copy", func(w http.ResponseWriter, r *http.Request) {
		m := find(w, r)
		if m == nil {
			return
		}
		old := m.Status().Old
		n, err := m.DeleteOld(r.Context())
		if answer(w, "deleting the old copy", err) {
			return
		}
		auditSet(r, "storage/moves", m.Name(), "Deleted the old copy of the "+m.Status().Label+" on "+m.Describe(old)+" ("+plural(n, "day")+").")
		opts.Logger.Info("old copy deleted", "store", m.Name(), "engine", old, "days", n, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, toMoveJSON(m.Status()))
	})
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}
