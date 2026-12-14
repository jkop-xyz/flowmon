package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/notify"
)

// NotificationLog answers about Events, Rules and mutes. *notify.Engine implements it.
type NotificationLog interface {
	Events(ctx context.Context, q notify.EventQuery) (notify.EventPage, error)
	Rules(ctx context.Context) ([]notify.RuleView, error)
	UpdateRule(ctx context.Context, id string, u notify.RuleUpdate) (notify.RuleView, error)
	CreateRule(ctx context.Context, c notify.RuleCreate) (notify.RuleView, error)
	DeleteRule(ctx context.Context, id string) error
	PreviewRule(ctx context.Context, in notify.PreviewInput) (notify.Preview, error)
	PreviewMessage(ctx context.Context, rule string, in notify.MessagePreviewInput) (notify.MessagePreview, error)
	Mutes(ctx context.Context) ([]notify.MuteView, error)
	Mute(ctx context.Context, subject string, d notify.MuteFor, by string) (notify.MuteView, error)
	Unmute(ctx context.Context, subject string) error
}

// maxEventPage is the most Events one request returns.
const maxEventPage = 200

// registerNotificationLog adds the Activity, Rules and mute endpoints.
func registerNotificationLog(rt *router, opts Options) {
	available := func(w http.ResponseWriter) bool {
		if opts.NotificationLog == nil {
			errorJSON(w, http.StatusServiceUnavailable, "notifications are not available")
			return false
		}
		return true
	}
	fail := func(w http.ResponseWriter, what string, err error) bool {
		var inv *notify.InvalidError
		switch {
		case err == nil:
			return false
		case errors.As(err, &inv):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": inv.Msg, "field": inv.Field})
		case errors.Is(err, notify.ErrNoRule):
			errorJSON(w, http.StatusNotFound, err.Error())
		case errors.Is(err, notify.ErrNoPreview):
			errorJSON(w, http.StatusServiceUnavailable, err.Error())
		default:
			opts.Logger.Error(what, "err", err)
			errorJSON(w, http.StatusInternalServerError, what+" failed")
		}
		return true
	}

	rt.handle(auth.Read, "GET /api/notifications/events", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		v := r.URL.Query()
		q := notify.EventQuery{Kind: v.Get("kind"), Rule: v.Get("rule"), Subject: v.Get("subject"), Limit: 50}
		var err error
		for _, p := range []struct {
			name string
			into *time.Time
		}{{"from", &q.From}, {"to", &q.To}} {
			if s := v.Get(p.name); s != "" {
				if *p.into, err = time.Parse(time.RFC3339, s); err != nil {
					errorJSON(w, http.StatusBadRequest, p.name+" must be an RFC 3339 time")
					return
				}
			}
		}
		for _, p := range []struct {
			name string
			into *int
		}{{"limit", &q.Limit}, {"offset", &q.Offset}} {
			if s := v.Get(p.name); s != "" {
				if *p.into, err = strconv.Atoi(s); err != nil || *p.into < 0 {
					errorJSON(w, http.StatusBadRequest, p.name+" must be a number of 0 or more")
					return
				}
			}
		}
		q.Limit = min(max(q.Limit, 1), maxEventPage)
		page, err := opts.NotificationLog.Events(r.Context(), q)
		if fail(w, "reading notification events", err) {
			return
		}
		if !seesChannelDetails(r) {
			for i := range page.Events {
				for j := range page.Events[i].Deliveries {
					page.Events[i].Deliveries[j].Error = ""
				}
			}
		}
		writeJSON(w, http.StatusOK, page)
	})
	rt.handle(auth.Read, "GET /api/notifications/rules", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		rules, err := opts.NotificationLog.Rules(r.Context())
		if fail(w, "reading notification rules", err) {
			return
		}
		writeJSON(w, http.StatusOK, rules)
	})
	rt.handle(auth.RulesWrite, "PUT /api/notifications/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req notify.RuleUpdate
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		rule, err := opts.NotificationLog.UpdateRule(r.Context(), r.PathValue("id"), req)
		if fail(w, "saving a notification rule", err) {
			return
		}
		opts.Logger.Info("notification rule saved", "rule", rule.ID, "enabled", rule.Enabled, "recipients", len(rule.Recipients), "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, rule)
	})
	rt.handle(auth.Read, "GET /api/notifications/templates", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, notify.UserTemplates())
	})
	rt.handle(auth.RulesWrite, "POST /api/notifications/rules", func(w http.ResponseWriter, r *http.Request) {
		var req notify.RuleCreate
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		rule, err := opts.NotificationLog.CreateRule(r.Context(), req)
		if fail(w, "creating a notification rule", err) {
			return
		}
		opts.Logger.Info("notification rule created", "rule", rule.ID, "template", rule.Template, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusCreated, rule)
	})
	rt.handleQuery(auth.RulesWrite, "POST /api/notifications/rules/preview", func(w http.ResponseWriter, r *http.Request) {
		var req notify.PreviewInput
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		p, err := opts.NotificationLog.PreviewRule(r.Context(), req)
		if fail(w, "previewing a notification rule", err) {
			return
		}
		writeJSON(w, http.StatusOK, p)
	})
	rt.handleQuery(auth.RulesWrite, "POST /api/notifications/rules/{id}/message/preview", func(w http.ResponseWriter, r *http.Request) {
		var req notify.MessagePreviewInput
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		p, err := opts.NotificationLog.PreviewMessage(r.Context(), r.PathValue("id"), req)
		if fail(w, "previewing a message", err) {
			return
		}
		writeJSON(w, http.StatusOK, p)
	})
	rt.handle(auth.RulesWrite, "DELETE /api/notifications/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		id := r.PathValue("id")
		if fail(w, "deleting a notification rule", opts.NotificationLog.DeleteRule(r.Context(), id)) {
			return
		}
		opts.Logger.Info("notification rule deleted", "rule", id, "by", currentUser(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
	rt.handle(auth.Read, "GET /api/notifications/mutes", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		mutes, err := opts.NotificationLog.Mutes(r.Context())
		if fail(w, "reading notification mutes", err) {
			return
		}
		writeJSON(w, http.StatusOK, mutes)
	})
	rt.handle(auth.NotificationsMute, "POST /api/notifications/mutes", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Subject  string         `json:"subject"`
			Duration notify.MuteFor `json:"duration"`
		}
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		m, err := opts.NotificationLog.Mute(r.Context(), req.Subject, req.Duration, currentUser(r.Context()))
		if fail(w, "muting a subject", err) {
			return
		}
		opts.Logger.Info("notifications muted", "subject", m.Subject, "until", m.Until, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, m)
	})
	rt.handle(auth.NotificationsMute, "DELETE /api/notifications/mutes/{subject}", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		subject := r.PathValue("subject")
		if fail(w, "unmuting a subject", opts.NotificationLog.Unmute(r.Context(), subject)) {
			return
		}
		opts.Logger.Info("notifications unmuted", "subject", subject, "by", currentUser(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
}
