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
	add := func(at time.Time, rule, kind, subject, payload string, deliveries ...NotificationDelivery) {
		t.Helper()
		n++
		id := fmt.Sprintf("e%d", n)
		e := NotificationEvent{ID: id, At: at, Rule: rule, Kind: kind, Subject: subject, Title: fmt.Sprintf("%s %d", kind, n), Payload: payload}
		for i := range deliveries {
			deliveries[i].Event, deliveries[i].Batch = id, id
		}
		if err := s.AddNotificationEvent(ctx, e, deliveries); err != nil {
			t.Fatal(err)
		}
	}
	// 300 bypasses by one phone in the last 5 hours, to three servers: more than one page of the log.
	for i := range 300 {
		add(now.Add(-time.Duration(i)*time.Minute), "dns", "bypass", "phone", fmt.Sprintf(`{"Server":"198.51.100.1","Servers":["198.51.100.1","198.51.100.%d"]}`, 2+i%2))
	}
	// The same phone 12 and 13 hours ago, the second logged by 2.8.0, which named one server: a
	// Device's bypasses are one run. The day's Event of a bypass that goes on is nothing new.
	add(now.Add(-12*time.Hour), "dns", "bypass", "phone", `{"Servers":["198.51.100.1"]}`)
	add(now.Add(-13*time.Hour), "dns", "bypass", "phone", `{"Device":{"Name":"a \"Server\":\"x\""},"Server":"198.51.100.4"}`)
	add(now.Add(-14*time.Hour), "dns", "bypass", "phone", `{"Servers":["198.51.100.9"],"Ongoing":true}`)
	add(now.Add(-14*time.Hour), "dns", "bypass", "tv", `{"Servers":["198.51.100.9"],"Ongoing":true}`)
	// A gap of 7 hours starts a new run of any other kind.
	add(now.Add(-12*time.Hour), "dev", "new_device", "net", "{}")
	add(now.Add(-20*time.Hour), "dev", "new_device", "net", "{}")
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
	if d.Events != 309 {
		t.Errorf("events %d, want 309", d.Events)
	}
	var runs []string
	for _, r := range d.Runs {
		runs = append(runs, fmt.Sprintf("%s/%s %d× %d addresses problem=%v", r.Kind, r.Subject, r.Count, r.Addresses, r.Problem))
	}
	if want := "[bypass/phone 302× 4 addresses problem=false unhealthy/adguard 3× 0 addresses problem=true new_device/net 1× 0 addresses problem=false new_device/net 1× 0 addresses problem=false]"; fmt.Sprint(runs) != want {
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
