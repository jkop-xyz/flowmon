package flowstore

import (
	"fmt"
	"testing"
	"time"
)

// The problems filter keeps stopped and unhealthy Events and Events with a failed delivery, counts
// only those, and pages through them.
func TestNotificationEventsProblemsFilterAndPaging(t *testing.T) {
	s := open(t)
	base := time.Now().UTC().Truncate(time.Second)
	add := func(id, kind string, age int, deliveries ...string) {
		t.Helper()
		e := NotificationEvent{ID: id, At: base.Add(-time.Duration(age) * time.Minute), Rule: "r", Kind: kind, Subject: id, Payload: "{}"}
		var ds []NotificationDelivery
		for i, state := range deliveries {
			ds = append(ds, NotificationDelivery{Event: id, Channel: fmt.Sprintf("c%d", i), State: state, Batch: id})
		}
		if err := s.AddNotificationEvent(ctx, e, ds); err != nil {
			t.Fatal(err)
		}
	}
	add("notice-ok", "bypass", 0, DeliverySent)
	add("stopped", "stopped", 1)
	add("notice-failed", "bypass", 2, DeliverySent, DeliveryFailed)
	add("unhealthy", "unhealthy", 3)
	add("notice-old", "bypass", 4, DeliverySent)
	add("stopped-old", "stopped", 5)

	ids := func(q NotificationEventQuery) (out []string, total int) {
		t.Helper()
		logged, total, err := s.NotificationEvents(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range logged {
			out = append(out, e.ID)
		}
		return out, total
	}
	if got, total := ids(NotificationEventQuery{}); len(got) != 6 || total != 6 {
		t.Fatalf("unfiltered: %v of %d", got, total)
	}
	got, total := ids(NotificationEventQuery{Problems: true})
	if fmt.Sprint(got) != "[stopped notice-failed unhealthy stopped-old]" || total != 4 {
		t.Fatalf("problems: %v of %d", got, total)
	}
	got, total = ids(NotificationEventQuery{Problems: true, Limit: 2, Offset: 2})
	if fmt.Sprint(got) != "[unhealthy stopped-old]" || total != 4 {
		t.Fatalf("second page of problems: %v of %d", got, total)
	}
}
