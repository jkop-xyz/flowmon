package httpserver

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/datasource"
	"github.com/jkop-xyz/flowmon/internal/logstore"
	"github.com/jkop-xyz/flowmon/internal/settings"
)

// purgeWait is how long a request waits for lines to be gone, so that the page can usually
// say so. The delete goes on without it.
const purgeWait = 5 * time.Second

// purgedJSON answers a delete of Log Lines.
type purgedJSON struct {
	// Done is false while the delete goes on.
	Done bool `json:"done"`
	// Lines is how many were deleted, once it is done.
	Lines int64 `json:"lines"`
	// ID is what GET /api/logs/deletes/{id} takes while the delete goes on.
	ID string `json:"id,omitempty"`
}

func canPurge(w http.ResponseWriter, opts Options) bool {
	if opts.LogStore == nil || opts.LogStore.Purges == nil {
		errorJSON(w, http.StatusServiceUnavailable, "the log store is not available")
		return false
	}
	return true
}

// purged answers a delete that was asked for as id, or that couldn't be.
func purged(w http.ResponseWriter, r *http.Request, opts Options, id string, err error, failed string) {
	switch {
	case errors.Is(err, logstore.ErrBadFilter):
		errorJSON(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), logstore.ErrBadFilter.Error()+": "))
		return
	case errors.Is(err, logstore.ErrTooManyPurges):
		errorJSON(w, http.StatusConflict, "too many deletes are waiting: try again when they are done")
		return
	case err != nil:
		opts.Logger.Error("asking for log lines to be deleted", "err", err)
		errorJSON(w, http.StatusInternalServerError, failed)
		return
	}
	waitPurged(w, r, opts, id, http.StatusInternalServerError, failed)
}

// waitPurged answers how far the delete id is, after purgeWait at most, or with status and
// message when there is no such delete.
func waitPurged(w http.ResponseWriter, r *http.Request, opts Options, id string, status int, message string) {
	ctx, cancel := context.WithTimeout(r.Context(), purgeWait)
	defer cancel()
	n, done, err := opts.LogStore.Purges.Wait(ctx, id)
	if err != nil {
		errorJSON(w, status, message)
		return
	}
	answer := purgedJSON{Done: done, Lines: n}
	if !done {
		answer.ID = id
	}
	writeJSON(w, http.StatusOK, answer)
}

// purgeSource has the lines of a Data Source that no longer exists deleted, and its counts
// forgotten: nothing is left to tell about it.
func purgeSource(w http.ResponseWriter, r *http.Request, opts Options, source string) {
	id, err := opts.LogStore.Purges.AddSource(r.Context(), source, opts.Now())
	if err == nil {
		if opts.LogStore.Queue != nil {
			opts.LogStore.Queue.Forget(source)
		}
		if opts.Settings != nil {
			if _, err := opts.Settings.Update(r.Context(), settings.Update{SourceLogs: map[string]*time.Duration{source: nil}}); err != nil {
				opts.Logger.Error("forgetting how long a deleted data source's log lines are kept", "err", err)
			}
		}
		opts.Logger.Info("deleting a deleted data source's log lines", "source", source, "by", currentUser(r.Context()))
	}
	purged(w, r, opts, id, err, "the log lines are not deleted: try it on the Logs page")
}

// everyLineOf says that f, which names source, asks for nothing else.
func everyLineOf(source string, f logstore.Filter) bool {
	f.ExcludeSources, f.Limit = nil, 0
	return reflect.DeepEqual(f, logstore.Filter{Sources: []string{source}})
}

// registerLogPurge adds the delete of the lines a search finds, of the Data Sources it names.
// It takes the filters of the search, but no limit on the range of a regex: it doesn't answer with
// lines, and goes on after the request.
func registerLogPurge(rt *router, opts Options) {
	rt.handle(auth.SourcesWrite, "DELETE /api/logs", func(w http.ResponseWriter, r *http.Request) {
		if !canPurge(w, opts) {
			return
		}
		if p, _ := auth.PrincipalFrom(r.Context()); !p.Can(auth.LogsRead) {
			errorJSON(w, http.StatusForbidden, "forbidden")
			return
		}
		q, ok := logQueryOf(w, r, opts.links)
		if !ok {
			return
		}
		switch {
		case len(q.f.Sources) == 0:
			errorJSON(w, http.StatusBadRequest, "name the data source whose lines to delete")
			return
		case slices.Contains(q.f.Sources, logstore.FlowmonSource):
			errorJSON(w, http.StatusBadRequest, "Flowmon's own lines can't be deleted")
			return
		case slices.ContainsFunc(q.f.Sources, func(s string) bool { return slices.Contains(q.f.ExcludeSources, s) }):
			errorJSON(w, http.StatusBadRequest, "excludeSource excludes a data source whose lines to delete")
			return
		case len(q.cut) > 0:
			// The filter would match other lines than the user means.
			errorJSON(w, http.StatusBadRequest, "this device has had too many addresses to delete its lines: filter by host instead")
			return
		}
		source := q.f.Sources[0]
		if everyLineOf(source, q.f) && opts.Sources != nil && !slices.ContainsFunc(opts.Sources.List(), func(s datasource.Status) bool { return s.ID == source }) {
			purgeSource(w, r, opts, source)
			return
		}
		id, err := opts.LogStore.Purges.Add(r.Context(), q.f, opts.Now())
		if err == nil {
			opts.Logger.Info("deleting log lines", "sources", q.f.Sources, "filter", r.URL.RawQuery, "by", currentUser(r.Context()))
		}
		purged(w, r, opts, id, err, "deleting log lines failed")
	})
	// A page that was told "not done yet" asks here until it is, and then reads its lines again.
	rt.handle(auth.SourcesWrite, "GET /api/logs/deletes/{id}", func(w http.ResponseWriter, r *http.Request) {
		if canPurge(w, opts) {
			waitPurged(w, r, opts, r.PathValue("id"), http.StatusNotFound, "no such delete, or it ended long ago")
		}
	})
}
