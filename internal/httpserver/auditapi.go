package httpserver

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jkop-xyz/flowmon/internal/appstore"
	"github.com/jkop-xyz/flowmon/internal/auth"
)

const (
	defaultAuditPage = 100
	maxAuditPage     = 500
	// maxAuditExport bounds one CSV download.
	maxAuditExport   = 100000
	maxRetentionDays = 3650
)

type auditEntryJSON struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Username   string    `json:"username"`
	TokenID    string    `json:"tokenId,omitempty"`
	TokenName  string    `json:"tokenName,omitempty"`
	ClientIP   string    `json:"clientIp"`
	Action     string    `json:"action"`
	TargetKind string    `json:"targetKind,omitempty"`
	Target     string    `json:"target,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Outcome    string    `json:"outcome"`
}

func toAuditJSON(e appstore.AuditEntry) auditEntryJSON {
	return auditEntryJSON{ID: e.ID, At: e.At, Username: e.Username, TokenID: e.TokenID, TokenName: e.TokenName, ClientIP: e.ClientIP,
		Action: e.Action, TargetKind: e.TargetKind, Target: e.Target, Summary: e.Summary, Outcome: e.Outcome}
}

// auditFilter reads user, action, target, from and to (RFC 3339), and kind=change for only
// the entries that changed something, from the query.
func auditFilter(r *http.Request) (appstore.AuditFilter, string) {
	v := r.URL.Query()
	f := appstore.AuditFilter{Username: strings.TrimSpace(v.Get("user")), Action: strings.TrimSpace(v.Get("action")), Target: strings.TrimSpace(v.Get("target"))}
	switch v.Get("kind") {
	case "":
	case "change":
		f.Changes = true
	default:
		return f, "kind must be change"
	}
	var err error
	if s := v.Get("from"); s != "" {
		if f.From, err = time.Parse(time.RFC3339, s); err != nil {
			return f, "from must be an RFC 3339 time"
		}
	}
	if s := v.Get("to"); s != "" {
		if f.To, err = time.Parse(time.RFC3339, s); err != nil {
			return f, "to must be an RFC 3339 time"
		}
	}
	return f, ""
}

// registerAudit adds the audit log screens. Everything here needs users:admin.
func registerAudit(rt *router, opts Options) {
	if opts.Auth == nil {
		return
	}
	serverError := func(w http.ResponseWriter, err error) {
		opts.Logger.Error("audit log", "err", err)
		errorJSON(w, http.StatusInternalServerError, "that failed; see Flowmon's logs")
	}

	rt.handle(auth.UsersAdmin, "GET /api/audit", func(w http.ResponseWriter, r *http.Request) {
		st := appStoreFor(w, opts, "reading the audit log")
		if st == nil {
			return
		}
		f, msg := auditFilter(r)
		if msg != "" {
			errorJSON(w, http.StatusBadRequest, msg)
			return
		}
		limit := defaultAuditPage
		if s := r.URL.Query().Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > maxAuditPage {
				errorJSON(w, http.StatusBadRequest, "limit must be between 1 and "+strconv.Itoa(maxAuditPage))
				return
			}
			limit = n
		}
		if s := r.URL.Query().Get("offset"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 {
				errorJSON(w, http.StatusBadRequest, "offset must be 0 or more")
				return
			}
			f.Offset = n
		}
		f.Limit = limit + 1
		list, err := st.ListAudit(r.Context(), f)
		if err != nil {
			serverError(w, err)
			return
		}
		days, err := st.AuditRetentionDays(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		more := len(list) > limit
		if more {
			list = list[:limit]
		}
		out := make([]auditEntryJSON, len(list))
		for i, e := range list {
			out[i] = toAuditJSON(e)
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": out, "hasMore": more, "retentionDays": days})
	})

	rt.handle(auth.UsersAdmin, "GET /api/audit/export", func(w http.ResponseWriter, r *http.Request) {
		st := appStoreFor(w, opts, "exporting the audit log")
		if st == nil {
			return
		}
		f, msg := auditFilter(r)
		if msg != "" {
			errorJSON(w, http.StatusBadRequest, msg)
			return
		}
		f.Limit = maxAuditExport
		list, err := st.ListAudit(r.Context(), f)
		if err != nil {
			serverError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="flowmon-audit-log.csv"`)
		w.Header().Set("Cache-Control", "no-store")
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"time", "user", "api_token", "client_ip", "action", "target_kind", "target", "summary", "outcome"})
		for _, e := range list {
			_ = cw.Write([]string{e.At.Format(time.RFC3339), csvCell(e.Username), csvCell(e.TokenName), e.ClientIP, csvCell(e.Action),
				csvCell(e.TargetKind), csvCell(e.Target), csvCell(e.Summary), e.Outcome})
		}
		cw.Flush()
	})

	rt.handle(auth.UsersAdmin, "PUT /api/audit/retention", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Days int `json:"days"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if req.Days < 1 || req.Days > maxRetentionDays {
			errorJSON(w, http.StatusBadRequest, "days must be between 1 and "+strconv.Itoa(maxRetentionDays))
			return
		}
		st := appStoreFor(w, opts, "saving the retention")
		if st == nil {
			return
		}
		if err := st.SetAuditRetentionDays(r.Context(), req.Days, opts.Now()); err != nil {
			serverError(w, err)
			return
		}
		auditSet(r, "audit", "", "retention: "+strconv.Itoa(req.Days)+" days")
		writeJSON(w, http.StatusOK, map[string]int{"retentionDays": req.Days})
	})
}

// csvCell stops a spreadsheet from running a cell as a formula: anything that starts
// with one of the characters that begin a formula gets a leading apostrophe.
func csvCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
