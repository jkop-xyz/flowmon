package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/notify"
)

// NotificationLog answers about Events, Rules and mutes. *notify.Engine implements it.
type NotificationLog interface {
	Events(ctx context.Context, q notify.EventQuery, who notify.LinkAccess) (notify.EventPage, error)
	Digest(ctx context.Context, from time.Time, exclude []string) (notify.EventDigest, error)
	Rules(ctx context.Context) ([]notify.RuleView, error)
	UpdateRule(ctx context.Context, id string, u notify.RuleUpdate) (notify.RuleView, error)
	CreateRule(ctx context.Context, c notify.RuleCreate) (notify.RuleView, error)
	DeleteRule(ctx context.Context, id string) error
	PreviewRule(ctx context.Context, in notify.PreviewInput) (notify.Preview, error)
	RuleTemplate(ctx context.Context, id string) (notify.TemplateID, error)
	PreviewMessage(ctx context.Context, rule string, in notify.MessagePreviewInput) (notify.MessagePreview, error)
	Mutes(ctx context.Context) ([]notify.MuteView, error)
	Mute(ctx context.Context, subject string, d notify.MuteFor, by string) (notify.MuteView, error)
	Unmute(ctx context.Context, subject string) error
}

// maxEventPage is the most Events one request returns.
const maxEventPage = 200

// attentionWindow is how far back Needs attention reads Events.
const attentionWindow = 24 * time.Hour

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

	// Rules and messages that read logs are for users who may read logs: the Rule's filter and
	// the lines in its messages are theirs to see.
	readsLogs := func(r *http.Request) bool {
		p, _ := auth.PrincipalFrom(r.Context())
		return p.Can(auth.LogsRead)
	}
	// logsOnly answers 403 for a Principal who may not read logs and names a log Rule.
	logsOnly := func(w http.ResponseWriter, r *http.Request, tpl notify.TemplateID) bool {
		if notify.IsLogTemplate(tpl) && !readsLogs(r) {
			errorJSON(w, http.StatusForbidden, "forbidden")
			return false
		}
		return true
	}
	// ownRule is logsOnly for the Rule with this id.
	ownRule := func(w http.ResponseWriter, r *http.Request, id string) bool {
		tpl, err := opts.NotificationLog.RuleTemplate(r.Context(), id)
		if errors.Is(err, notify.ErrNoRule) {
			return true // the handler answers 404
		}
		if fail(w, "reading a notification rule", err) {
			return false
		}
		return logsOnly(w, r, tpl)
	}

	rt.handle(auth.Read, "GET /api/notifications/events", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		v := r.URL.Query()
		q := notify.EventQuery{Kind: v.Get("kind"), Rule: v.Get("rule"), Subject: v.Get("subject"), Problems: v.Get("problems") == "1", Limit: 50}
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
		if !readsLogs(r) {
			q.ExcludeKinds = notify.LogKinds
		}
		p, _ := auth.PrincipalFrom(r.Context())
		page, err := opts.NotificationLog.Events(r.Context(), q, notify.LinkAccess{SystemLogs: p.Can(auth.SystemLogs),
			Logs: p.Can(auth.LogsRead) && opts.LogStore != nil && opts.LogStore.Engine != nil})
		if fail(w, "reading notification events", err) {
			return
		}
		if !seesChannelDetails(r) {
			for i := range page.Events {
				for j := range page.Events[i].Deliveries {
					page.Events[i].Deliveries[j].Error, page.Events[i].Deliveries[j].Diagnosis = "", nil
				}
			}
		}
		writeJSON(w, http.StatusOK, page)
	})
	// What Needs attention reads of the last day's Events, counted over all of them: the
	// runs of one Rule, kind and subject, and each Channel's newest delivery.
	rt.handle(auth.Read, "GET /api/notifications/attention", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		var exclude []string
		if !readsLogs(r) {
			exclude = notify.LogKinds
		}
		d, err := opts.NotificationLog.Digest(r.Context(), opts.Now().Add(-attentionWindow), exclude)
		if fail(w, "reading notification events", err) {
			return
		}
		if !seesChannelDetails(r) {
			for i := range d.Channels {
				d.Channels[i].Error, d.Channels[i].Diagnosis = "", nil
			}
		}
		writeJSON(w, http.StatusOK, d)
	})
	rt.handle(auth.Read, "GET /api/notifications/rules", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		rules, err := opts.NotificationLog.Rules(r.Context())
		if fail(w, "reading notification rules", err) {
			return
		}
		if !readsLogs(r) {
			rules = slices.DeleteFunc(rules, func(v notify.RuleView) bool { return notify.IsLogTemplate(v.Template) })
		}
		writeJSON(w, http.StatusOK, rules)
	})
	rt.handle(auth.RulesWrite, "PUT /api/notifications/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req notify.RuleUpdate
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		if !ownRule(w, r, r.PathValue("id")) {
			return
		}
		rule, err := opts.NotificationLog.UpdateRule(r.Context(), r.PathValue("id"), req)
		if fail(w, "saving a notification rule", err) {
			return
		}
		opts.Logger.Info("notification rule saved", "rule", rule.ID, "enabled", rule.Enabled, "recipients", len(rule.Recipients), "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, rule)
	})
	rt.handle(auth.Read, "GET /api/notifications/templates", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, notify.UserTemplates(readsLogs(r)))
	})
	rt.handle(auth.RulesWrite, "POST /api/notifications/rules", func(w http.ResponseWriter, r *http.Request) {
		var req notify.RuleCreate
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		if !logsOnly(w, r, req.Template) {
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
		if !logsOnly(w, r, req.Template) {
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
		if !ownRule(w, r, r.PathValue("id")) {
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
		if !ownRule(w, r, id) {
			return
		}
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
		if !readsLogs(r) {
			mutes = slices.DeleteFunc(mutes, func(m notify.MuteView) bool { return notify.IsLogSubject(m.Subject) })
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
		if notify.IsLogSubject(req.Subject) && !readsLogs(r) {
			errorJSON(w, http.StatusForbidden, "forbidden")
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
		if notify.IsLogSubject(subject) && !readsLogs(r) {
			errorJSON(w, http.StatusForbidden, "forbidden")
			return
		}
		if fail(w, "unmuting a subject", opts.NotificationLog.Unmute(r.Context(), subject)) {
			return
		}
		opts.Logger.Info("notifications unmuted", "subject", subject, "by", currentUser(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
}
