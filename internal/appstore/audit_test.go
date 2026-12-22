package appstore

import (
	"testing"
	"time"
)

func TestAuditAppendFilterAndPage(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		for i, e := range []AuditEntry{
			{Username: "Admin", Action: "exporters:write approve", TargetKind: "exporters", Target: "192.0.2.1"},
			{Username: "admin", TokenID: "t1", TokenName: "ci", Action: "users:admin update", TargetKind: "users", Target: "pat_1", Summary: "role: viewer → operator"},
			{Username: "mallory", Action: "auth login", Outcome: AuditFailed},
		} {
			e.At = base.Add(time.Duration(i) * time.Hour)
			if err := s.AppendAudit(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		all, err := s.ListAudit(ctx, AuditFilter{})
		if err != nil || len(all) != 3 || all[0].Username != "mallory" || all[0].Outcome != AuditFailed || all[2].Outcome != AuditOK {
			t.Fatalf("%+v, %v", all, err)
		}
		if all[1].TokenName != "ci" || all[1].Summary != "role: viewer → operator" || !all[1].At.Equal(base.Add(time.Hour)) {
			t.Errorf("%+v", all[1])
		}
		for name, tc := range map[string]struct {
			f    AuditFilter
			want int
		}{
			"user, any case":      {AuditFilter{Username: "ADMIN"}, 2},
			"action contains":     {AuditFilter{Action: "users:"}, 1},
			"target contains":     {AuditFilter{Target: "192.0.2"}, 1},
			"underscore is plain": {AuditFilter{Target: "pat_1"}, 1},
			"percent is plain":    {AuditFilter{Target: "%"}, 0},
			"from is inclusive":   {AuditFilter{From: base.Add(time.Hour)}, 2},
			"to is exclusive":     {AuditFilter{To: base.Add(time.Hour)}, 1},
			"changes only":        {AuditFilter{Changes: true}, 2},
		} {
			if got, err := s.ListAudit(ctx, tc.f); err != nil || len(got) != tc.want {
				t.Errorf("%s: %d entries, %v; want %d", name, len(got), err, tc.want)
			}
		}
		page, err := s.ListAudit(ctx, AuditFilter{Limit: 1, Offset: 1})
		if err != nil || len(page) != 1 || page[0].Action != "users:admin update" {
			t.Errorf("page %+v, %v", page, err)
		}
	})
}

func TestAuditRetentionDefaultsAndSetting(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		if d, err := s.AuditRetentionDays(ctx); err != nil || d != 365 {
			t.Errorf("default %d, %v", d, err)
		}
		if err := s.SetAuditRetentionDays(ctx, 30, t0); err != nil {
			t.Fatal(err)
		}
		if d, _ := s.AuditRetentionDays(ctx); d != 30 {
			t.Errorf("after set %d", d)
		}
	})
}
