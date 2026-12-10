package httpserver

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jkop-xyz/flowmon/internal/notify"
)

// sentReports is a Report store whose Send now always works.
type sentReports struct{ NotificationReports }

func (sentReports) SendNow(context.Context, string) ([]notify.SendResult, error) {
	return []notify.SendResult{{Channel: "c1", ChannelName: "Mail", OK: true}}, nil
}

func TestSendingAReportNowIsAudited(t *testing.T) {
	s := newUsersServer(t, func(o *Options) { o.Reports = sentReports{} })
	op, _ := s.signedIn("olga", "operator")
	if w := op.do("POST", "/api/notifications/reports/r7/send", ""); w.Code != http.StatusOK {
		t.Fatalf("send now: %d %s", w.Code, w.Body.String())
	}
	if e := find(t, auditEntries(t, s.admin, ""), "rules:write send", "r7"); e.Username != "olga" {
		t.Errorf("send now: %+v", e)
	}
}

func TestOnlyAdminsSeeWhereTheAppStoreIs(t *testing.T) {
	s := newUsersServer(t)
	viewer, _ := s.signedIn("vera", "viewer")
	operator, _ := s.signedIn("otto", "operator")
	for name, c := range map[string]*client{"viewer": viewer, "operator": operator} {
		w := c.do("GET", "/api/status", "")
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"location"`) || !strings.Contains(w.Body.String(), `"driver":"sqlite"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	if w := s.admin.do("GET", "/api/status", ""); !strings.Contains(w.Body.String(), `"location"`) {
		t.Errorf("admin: %s", w.Body.String())
	}
}
