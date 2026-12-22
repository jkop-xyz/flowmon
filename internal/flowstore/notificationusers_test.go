package flowstore

import (
	"testing"
	"time"
)

// Deliveries written before users could be Recipients keep their state, and a delivery
// for a user doesn't collide with one for the Channel it goes through.
func TestDeliveriesKeepTheirRowsWhenTheyGainAUser(t *testing.T) {
	s := open(t)
	for _, q := range []string{
		`DROP TABLE notification_deliveries`,
		`CREATE TABLE notification_deliveries (event VARCHAR NOT NULL, channel VARCHAR NOT NULL, state VARCHAR NOT NULL,
			attempts INTEGER NOT NULL, next_attempt TIMESTAMP, sent_at TIMESTAMP, error VARCHAR NOT NULL, reason VARCHAR NOT NULL,
			batch VARCHAR NOT NULL, PRIMARY KEY (event, channel))`,
		`INSERT INTO notification_events (id, occurred, rule, kind, subject, title, body, link, payload, counted, note) VALUES ('e1', now(), 'r', 'k', 's', 't', 'b', '', '{}', true, '')`,
		`INSERT INTO notification_deliveries VALUES ('e1', 'c1', 'sent', 1, NULL, now(), '', '', 'e1')`,
		`DROP TABLE notification_users`,
		`ALTER TABLE notification_channels DROP COLUMN owner`,
		`DELETE FROM flowmon_migrations WHERE version >= 29`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	path := s.file.Path()
	s.file.Close()

	s2 := openAt(t, path)
	logged, _, err := s2.NotificationEvents(ctx, NotificationEventQuery{})
	if err != nil || len(logged) != 1 || len(logged[0].Deliveries) != 1 || logged[0].Deliveries[0].State != DeliverySent || logged[0].Deliveries[0].User != "" {
		t.Fatalf("after the migration: %+v, %v", logged, err)
	}
	now := time.Now().UTC()
	e := NotificationEvent{ID: "e2", At: now, Rule: "r", Kind: "k", Subject: "s", Payload: "{}"}
	err = s2.AddNotificationEvent(ctx, e, []NotificationDelivery{
		{Event: "e2", Channel: "smtp", User: "alice", State: DeliveryPending, Next: now, Batch: "e2"},
		{Event: "e2", Channel: "smtp", User: "bob", State: DeliveryPending, Next: now, Batch: "e2"},
		{Event: "e2", Channel: "smtp", State: DeliveryPending, Next: now, Batch: "e2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	due, err := s2.DueNotificationDeliveries(ctx, now)
	if err != nil || len(due) != 3 {
		t.Fatalf("due = %d, %v; want one delivery for each of alice, bob and the Channel itself", len(due), err)
	}
}

func TestSyncKeepsAUsersOwnSettingsAndDropsDeletedUsers(t *testing.T) {
	s := open(t)
	gone, err := s.SyncNotificationUsers(ctx, []NotificationUser{{ID: "a", Username: "alice", Email: "a@example.org"}, {ID: "b", Username: "bob"}})
	if err != nil || len(gone) != 0 {
		t.Fatalf("first sync: %v %v", gone, err)
	}
	if err := s.SetNotificationUserSettings(ctx, "a", true, `["new_device"]`); err != nil {
		t.Fatal(err)
	}
	gone, err = s.SyncNotificationUsers(ctx, []NotificationUser{{ID: "a", Username: "alice2", Email: "new@example.org", Disabled: true}})
	if err != nil || len(gone) != 1 || gone[0] != "b" {
		t.Fatalf("second sync: %v %v", gone, err)
	}
	users, _ := s.NotificationUsers(ctx)
	if len(users) != 1 || users[0].Username != "alice2" || users[0].Email != "new@example.org" || !users[0].Disabled || !users[0].UseEmail || users[0].MutedRules != `["new_device"]` {
		t.Errorf("users = %+v", users)
	}
}
