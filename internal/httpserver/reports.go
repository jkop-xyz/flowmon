package httpserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/jkop-xyz/flowmon/internal/auth"
	"github.com/jkop-xyz/flowmon/internal/notify"
)

// NotificationReports manages scheduled Reports. *notify.Reports implements it.
type NotificationReports interface {
	List(ctx context.Context) ([]notify.ReportView, error)
	Create(ctx context.Context, in notify.ReportInput) (notify.ReportView, error)
	Update(ctx context.Context, id string, in notify.ReportInput) (notify.ReportView, error)
	Delete(ctx context.Context, id string) error
	SendNow(ctx context.Context, id string) ([]notify.SendResult, error)
	Preview(ctx context.Context, in notify.ReportInput) (notify.ReportPreview, error)
}

// registerReports adds the Report endpoints; all but the reads need rules:write. The
// preview changes nothing, so it is a query and not audited. Send now sends mail, so it
// is audited.
func registerReports(rt *router, opts Options) {
	available := func(w http.ResponseWriter) bool {
		if opts.Reports == nil {
			errorJSON(w, http.StatusServiceUnavailable, "reports are not available")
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
		case errors.Is(err, notify.ErrNoReport):
			errorJSON(w, http.StatusNotFound, err.Error())
		default:
			opts.Logger.Error(what, "err", err)
			errorJSON(w, http.StatusInternalServerError, what+" failed")
		}
		return true
	}

	rt.handle(auth.Read, "GET /api/notifications/report-sections", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, notify.Sections())
	})
	rt.handle(auth.Read, "GET /api/notifications/reports", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		list, err := opts.Reports.List(r.Context())
		if fail(w, "reading reports", err) {
			return
		}
		if !seesChannelDetails(r) {
			for _, rep := range list {
				if rep.LastRun != nil {
					for i := range rep.LastRun.Items {
						rep.LastRun.Items[i].Error, rep.LastRun.Items[i].Diagnosis = "", nil
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, list)
	})
	rt.handle(auth.RulesWrite, "POST /api/notifications/reports", func(w http.ResponseWriter, r *http.Request) {
		var req notify.ReportInput
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		v, err := opts.Reports.Create(r.Context(), req)
		if fail(w, "creating a report", err) {
			return
		}
		opts.Logger.Info("report created", "report", v.ID, "name", v.Name, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusCreated, v)
	})
	rt.handle(auth.RulesWrite, "PUT /api/notifications/reports/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req notify.ReportInput
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		v, err := opts.Reports.Update(r.Context(), r.PathValue("id"), req)
		if fail(w, "saving a report", err) {
			return
		}
		opts.Logger.Info("report saved", "report", v.ID, "name", v.Name, "enabled", v.Enabled, "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, v)
	})
	rt.handle(auth.RulesWrite, "DELETE /api/notifications/reports/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		id := r.PathValue("id")
		if fail(w, "deleting a report", opts.Reports.Delete(r.Context(), id)) {
			return
		}
		opts.Logger.Info("report deleted", "report", id, "by", currentUser(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
	rt.handleQuery(auth.RulesWrite, "POST /api/notifications/reports/preview", func(w http.ResponseWriter, r *http.Request) {
		var req notify.ReportInput
		if !available(w) || !readJSON(w, r, &req) {
			return
		}
		p, err := opts.Reports.Preview(r.Context(), req)
		if fail(w, "previewing a report", err) {
			return
		}
		writeJSON(w, http.StatusOK, p)
	})
	rt.handle(auth.RulesWrite, "POST /api/notifications/reports/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		if !available(w) {
			return
		}
		res, err := opts.Reports.SendNow(r.Context(), r.PathValue("id"))
		if fail(w, "sending a report", err) {
			return
		}
		opts.Logger.Info("report sent now", "report", r.PathValue("id"), "by", currentUser(r.Context()))
		writeJSON(w, http.StatusOK, res)
	})
}
