package httpserver

import (
	"errors"
	"net/http"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/storeengine"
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
		case errors.Is(err, storeengine.ErrLocked):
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
		writeJSON(w, http.StatusOK, map[string]any{"engines": engines, "connections": list})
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
}
