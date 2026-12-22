package flowstore

import (
	"fmt"
	"testing"
	"time"
)

// The digest counts every Event since a time, however many: runs of one Rule, kind and subject
// that a gap wider than EventRunGap splits, and each Channel's newest delivery that was sent or failed.
func TestNotificationDigest(t *testing.T) {
	s := open(t)
	now := time.Now().UTC().Truncate(time.Second)
	n := 0
	add := func(at time.Time, rule, kind, subject, body string, deliveries ...NotificationDelivery) {
		t.Helper()
		n++
		id := fmt.Sprintf("e%d", n)
		e := NotificationEvent{ID: id, At: at, Rule: rule, Kind: kind, Subject: subject, Title: fmt.Sprintf("%s %d", kind, n), Body: body, Payload: "{}"}
		for i := range deliveries {
			deliveries[i].Event, deliveries[i].Batch = id, id
		}
		if err := s.AddNotificationEvent(ctx, e, deliveries); err != nil {
			t.Fatal(err)
		}
	}
	// 300 bypasses by one phone in the last 5 hours, to two servers: more than one page of the log.
	for i := range 300 {
		add(now.Add(-time.Duration(i)*time.Minute), "dns", "bypass", "phone", fmt.Sprintf("Phone asked 192.0.2.%d to 9.9.9.%d instead of AdGuard Home", i, i%2))
	}
	// The same phone 12 and 13 hours ago, 7 hours before the oldest of those: a run of its own.
	add(now.Add(-12*time.Hour), "dns", "bypass", "phone", "")
	add(now.Add(-13*time.Hour), "dns", "bypass", "phone", "")
	// A Data Source failing is a problem; a Channel's failure on an older Event comes after a newer success.
	add(now.Add(-time.Hour), "health", "unhealthy", "adguard", "", NotificationDelivery{Channel: "ops", State: DeliverySent})
	add(now.Add(-2*time.Hour), "health", "unhealthy", "adguard", "", NotificationDelivery{Channel: "ops", State: DeliveryFailed, Error: "timeout"},
		NotificationDelivery{Channel: "phone", State: DeliveryFailed, Error: "401"})
	add(now.Add(-30*time.Minute), "health", "unhealthy", "adguard", "", NotificationDelivery{Channel: "phone", State: DeliveryPending})
	// A log Event, and one older than the day.
	add(now.Add(-time.Minute), "logs", "log_match", "syslog", "")
	add(now.Add(-25*time.Hour), "dns", "bypass", "phone", "")

	d, err := s.NotificationDigest(ctx, now.Add(-24*time.Hour), []string{"log_match"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Events != 305 {
		t.Errorf("events %d, want 305", d.Events)
	}
	var runs []string
	for _, r := range d.Runs {
		runs = append(runs, fmt.Sprintf("%s/%s %d× %d addresses problem=%v", r.Kind, r.Subject, r.Count, r.Addresses, r.Problem))
	}
	if want := "[bypass/phone 300× 2 addresses problem=false unhealthy/adguard 3× 0 addresses problem=true bypass/phone 2× 0 addresses problem=false]"; fmt.Sprint(runs) != want {
		t.Errorf("runs\n%v\nwant\n%s", runs, want)
	}
	if d.Runs[0].Title != "bypass 1" || !d.Runs[0].Newest.Equal(now) {
		t.Errorf("the newest run's newest Event: %q %v", d.Runs[0].Title, d.Runs[0].Newest)
	}
	var chans []string
	for _, c := range d.Channels {
		chans = append(chans, fmt.Sprintf("%s failed=%v %q %v", c.Channel, c.Failed, c.Error, now.Sub(c.At)))
	}
	if want := `[ops failed=false "" 1h0m0s phone failed=true "401" 2h0m0s]`; fmt.Sprint(chans) != want {
		t.Errorf("channels\n%v\nwant\n%s", chans, want)
	}
}
