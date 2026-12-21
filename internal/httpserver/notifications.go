package httpserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/notify"
)

// Notifications configures and tests Notification Channels. *notify.Manager implements it.
type Notifications interface {
	Kinds() []notify.KindInfo
	// List returns every Channel, personal ones too; Users and ListFor answer for people.
	List() []notify.Status
	ListFor(owner string) []notify.Status
	CreateFor(ctx context.Context, owner string, in notify.Input) (notify.Status, error)
	UpdateFor(ctx context.Context, owner, id string, in notify.Input) (notify.Status, error)
	DeleteFor(ctx context.Context, owner, id string) error
	TestFor(ctx context.Context, owner, id string) error
	TestInputFor(ctx context.Context, owner, id string, in notify.Input) error
	Create(ctx context.Context, in notify.Input) (notify.Status, error)
	Update(ctx context.Context, id string, in notify.Input) (notify.Status, error)
	Delete(ctx context.Context, id string) error
	Test(ctx context.Context, id string) error
	TestInput(ctx context.Context, id string, in notify.Input) error
}

// channelJSON is a Channel as the UI sends it. A secret that is absent keeps its stored
// value; an empty one clears it.
type channelJSON struct {
	Kind     notify.Kind       `json:"kind"`
	Name     string            `json:"name"`
	Enabled  bool              `json:"enabled"`
	Settings map[string]string `json:"settings"`
	Secrets  map[string]string `json:"secrets"`
}

// channelSummary is a shared Channel as someone who can change neither Rules nor
// Channels sees it: which Channel it is, not where it sends.
type channelSummary struct {
	ID       string      `json:"id"`
	Kind     notify.Kind `json:"kind"`
	KindName string      `json:"kindName"`
	Name     string      `json:"name"`
	Enabled  bool        `json:"enabled"`
	// Failing says the Channel can't be used or its last test failed, without the reason.
	// TestedAt is when it was last tested, so a later delivery can outrank that test.
	Failing  bool       `json:"failing"`
	TestedAt *time.Time `json:"testedAt,omitempty"`
}

func (c channelJSON) input() notify.Input {
	return notify.Input{Kind: c.Kind, Name: c.Name, Enabled: c.Enabled, Settings: c.Settings, Secrets: c.Secrets}
}

// channelError answers a Manager error: what the user can fix is a 400 naming the field.
func channelError(w http.ResponseWriter, opts Options, what string, err error) bool {
	var inv *notify.InvalidError
	switch {
	case err == nil:
		return false
	case errors.As(err, &inv):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": inv.Msg, "field": inv.Field})
	case errors.Is(err, notify.ErrNotFound), errors.Is(err, notify.ErrNoUser):
		errorJSON(w, http.StatusNotFound, err.Error())
	default:
		opts.Logger.Error(what, "err", err)
		errorJSON(w, http.StatusInternalServerError, what+" failed")
	}
	return true
}

// testOutcome answers a test of a Channel. A test that fails is an answer, not a server
// error: ok is false and message is the far end's reply.
func testOutcome(w http.ResponseWriter, opts Options, what string, err error) {
	var inv *notify.InvalidError
	switch {
	case errors.As(err, &inv), errors.Is(err, notify.ErrNotFound), errors.Is(err, notify.ErrNoUser):
		channelError(w, opts, what, err)
	case err != nil:
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error(), "diagnosis": diagnosis.Of(err)})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Sent."})
	}
}

// registerNotifications adds the Notification Channel endpoints.
func registerNotifications(rt *router, opts Options) {
	available := func(w http.ResponseWriter) bool {
		if opts.Notifications == nil {
			errorJSON(w, http.StatusServiceUnavailable, "notifications are not available")
			return false
		}
		return true
	}
	rt.handle(auth.Read, "GET /api/notifications/kinds", func(w http.ResponseWriter, _ *http.Request) {
		if !available(w) {
			return
		}
		writeJSON(w, http.StatusOK, opts.Notifications.Kinds())
	})
	rt.handle(auth.Read, "GET /api/notifications/channels", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		list := opts.Notifications.ListFor("")
		if !seesChannelDetails(r) {
			out := make([]channelSummary, len(list))
			for i, c := range list {
				out[i] = channelSummary{ID: c.ID, Kind: c.Kind, KindName: c.KindName, Name: c.Name, Enabled: c.Enabled,
					Failing: c.Problem != "" || (c.LastTest != nil && !c.LastTest.OK)}
				if c.LastTest != nil {
					out[i].TestedAt = &c.LastTest.At
				}
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
		writeJSON(w, http.StatusOK, list)
	})
	rt.handle(auth.ChannelsWrite, "POST /api/notifications/channels", func(w http.ResponseWriter, r *http.Request) {
		var req channelJSON
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		st, err := opts.Notifications.Create(r.Context(), req.input())
		if channelError(w, opts, "adding a notification channel", err) {
			return
		}
		opts.Logger.Info("notification channel added", "channel", st.ID, "kind", st.Kind, "name", st.Name, "enabled", st.Enabled, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, st)
	})
	rt.handle(auth.ChannelsWrite, "PUT /api/notifications/channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req channelJSON
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		st, err := opts.Notifications.Update(r.Context(), r.PathValue("id"), req.input())
		if channelError(w, opts, "saving a notification channel", err) {
			return
		}
		opts.Logger.Info("notification channel saved", "channel", st.ID, "kind", st.Kind, "name", st.Name, "enabled", st.Enabled, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, st)
	})
	rt.handle(auth.ChannelsWrite, "DELETE /api/notifications/channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		id := r.PathValue("id")
		if channelError(w, opts, "deleting a notification channel", opts.Notifications.Delete(r.Context(), id)) {
			return
		}
		opts.Logger.Info("notification channel deleted", "channel", id, "by", currentUser(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
	// Testing unsaved settings; with an id, secrets that are absent come from that Channel.
	rt.handle(auth.ChannelsWrite, "POST /api/notifications/channels/test", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
			channelJSON
		}
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		testOutcome(w, opts, "testing a notification channel", opts.Notifications.TestInput(r.Context(), req.ID, req.input()))
	})
	rt.handle(auth.ChannelsWrite, "POST /api/notifications/channels/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		testOutcome(w, opts, "testing a notification channel", opts.Notifications.Test(r.Context(), r.PathValue("id")))
	})
}

// seesChannelDetails says whether the request may see where shared Channels send and
// what their far ends answered: it can change Channels or Rules.
func seesChannelDetails(r *http.Request) bool {
	p, _ := auth.PrincipalFrom(r.Context())
	return p.Can(auth.ChannelsWrite) || p.Can(auth.RulesWrite)
}
