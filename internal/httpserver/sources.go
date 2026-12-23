package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/logstore"
)

// Sources configures and shows Data Sources. *datasource.Manager implements it.
type Sources interface {
	Kinds() []datasource.KindInfo
	List() []datasource.Status
	Create(ctx context.Context, src datasource.Source) (datasource.Status, error)
	Update(ctx context.Context, id string, src datasource.Source) (datasource.Status, error)
	Rotate(ctx context.Context, id string) (datasource.Status, error)
	Delete(ctx context.Context, id string) error
	Test(ctx context.Context, id string, src datasource.Source) (string, error)
}

// sourceJSON is a Source as the UI sends it.
type sourceJSON struct {
	Kind     string              `json:"kind"`
	Name     string              `json:"name"`
	Enabled  bool                `json:"enabled"`
	Settings datasource.Settings `json:"settings"`
}

func (s sourceJSON) source() datasource.Source {
	return datasource.Source{Kind: s.Kind, Name: s.Name, Enabled: s.Enabled, Settings: s.Settings}
}

// sourceError answers a Manager error: what the user can fix is a 400 naming the field.
func sourceError(w http.ResponseWriter, opts Options, what string, err error) bool {
	var inv *datasource.InvalidError
	switch {
	case err == nil:
		return false
	case errors.As(err, &inv):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": inv.Msg, "field": inv.Field})
	case errors.Is(err, datasource.ErrNotFound):
		errorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, datasource.ErrLocked), errors.Is(err, datasource.ErrUnknownKind):
		errorJSON(w, http.StatusBadRequest, err.Error())
	default:
		opts.Logger.Error(what, "err", err)
		errorJSON(w, http.StatusInternalServerError, what+" failed")
	}
	return true
}

// purgeWait is how long a request waits for the lines to be gone, so that the page can
// usually say so. The delete goes on without it.
const purgeWait = 5 * time.Second

func canPurge(w http.ResponseWriter, opts Options) bool {
	if opts.LogStore == nil || opts.LogStore.Purges == nil {
		errorJSON(w, http.StatusServiceUnavailable, "the log store is not available")
		return false
	}
	return true
}

// purgeLines has the lines of a Source that no longer exists deleted, and answers whether
// they are gone already.
func purgeLines(w http.ResponseWriter, r *http.Request, opts Options, id string) {
	if err := opts.LogStore.Purges.Add(r.Context(), id, opts.Now()); err != nil {
		opts.Logger.Error("deleting a data source's log lines", "source", id, "err", err)
		errorJSON(w, http.StatusInternalServerError, "the data source is deleted, but its log lines are not: delete them on the Logs page")
		return
	}
	opts.Logger.Info("deleting a deleted data source's log lines", "source", id, "by", currentUser(r.Context()))
	ctx, cancel := context.WithTimeout(r.Context(), purgeWait)
	defer cancel()
	writeJSON(w, http.StatusOK, map[string]bool{"linesDeleted": opts.LogStore.Purges.Wait(ctx, id)})
}

func registerSources(rt *router, opts Options) {
	available := func(w http.ResponseWriter) bool {
		if opts.Sources == nil {
			errorJSON(w, http.StatusServiceUnavailable, "data sources are not available")
			return false
		}
		return true
	}
	rt.handle(auth.Read, "GET /api/sources", func(w http.ResponseWriter, _ *http.Request) {
		if !available(w) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"kinds": opts.Sources.Kinds(), "sources": opts.Sources.List()})
	})
	rt.handle(auth.SourcesWrite, "POST /api/sources", func(w http.ResponseWriter, r *http.Request) {
		var req sourceJSON
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		st, err := opts.Sources.Create(r.Context(), req.source())
		if sourceError(w, opts, "adding a data source", err) {
			return
		}
		opts.Logger.Info("data source added", "source", st.ID, "kind", st.Kind, "name", st.Name, "enabled", st.Enabled, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, st)
	})
	rt.handle(auth.SourcesWrite, "PUT /api/sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req sourceJSON
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		st, err := opts.Sources.Update(r.Context(), r.PathValue("id"), req.source())
		if sourceError(w, opts, "saving a data source", err) {
			return
		}
		opts.Logger.Info("data source saved", "source", st.ID, "kind", st.Kind, "name", st.Name, "enabled", st.Enabled, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, st)
	})
	// Rotate makes new keys for a Source and answers with them, the only time they are shown.
	rt.handle(auth.SourcesWrite, "POST /api/sources/{id}/rotate", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		st, err := opts.Sources.Rotate(r.Context(), r.PathValue("id"))
		if sourceError(w, opts, "rotating a data source's key", err) {
			return
		}
		opts.Logger.Info("data source key rotated", "source", st.ID, "kind", st.Kind, "name", st.Name, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, st)
	})
	// Delete with lines=true deletes the Log Lines a Source collected too.
	rt.handle(auth.SourcesWrite, "DELETE /api/sources/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		id, lines := r.PathValue("id"), r.URL.Query().Get("lines") == "true"
		if lines && !canPurge(w, opts) {
			return
		}
		if sourceError(w, opts, "deleting a data source", opts.Sources.Delete(r.Context(), id)) {
			return
		}
		opts.Logger.Info("data source deleted", "source", id, "by", currentUser(r.Context()))
		if !lines {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		purgeLines(w, r, opts, id)
	})
	// The Log Lines of a Source that was deleted before.
	rt.handle(auth.SourcesWrite, "DELETE /api/sources/{id}/lines", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) || !canPurge(w, opts) {
			return
		}
		id := r.PathValue("id")
		if id == logstore.FlowmonSource || len(id) > 64 {
			errorJSON(w, http.StatusBadRequest, "not a data source whose lines can be deleted")
			return
		}
		if slices.ContainsFunc(opts.Sources.List(), func(s datasource.Status) bool { return s.ID == id }) {
			errorJSON(w, http.StatusConflict, "this data source still collects lines: delete it first")
			return
		}
		purgeLines(w, r, opts, id)
	})
	// Test checks settings before they are saved; with an id, empty passwords mean the
	// stored ones.
	rt.handle(auth.SourcesWrite, "POST /api/sources/test", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
			sourceJSON
		}
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		msg, err := opts.Sources.Test(r.Context(), req.ID, req.source())
		var inv *datasource.InvalidError
		switch {
		case errors.As(err, &inv), errors.Is(err, datasource.ErrNotFound), errors.Is(err, datasource.ErrUnknownKind):
			sourceError(w, opts, "testing a data source", err)
		case err != nil:
			// The connection failed: that is the answer, not a server error.
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error(), "diagnosis": diagnosis.Of(err)})
		default:
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
		}
	})
}
