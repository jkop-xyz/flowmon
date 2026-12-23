package flowstore

import (
	"context"
	"database/sql"
	"time"
)

// EventRunGap is the widest gap between two Events of one Rule, kind and subject that
// keeps them in one run.
const EventRunGap = 6 * time.Hour

// EventRun is a run of Events of one Rule, kind and subject: each within EventRunGap of
// the one before it. DNS bypass Events about one subject are one run whatever the gap.
type EventRun struct {
	Rule, Kind, Subject string
	// Title is the newest Event's.
	Title  string
	Count  int
	Newest time.Time
	// Addresses is how many distinct servers the run's DNS bypass Events name.
	Addresses int
	// Problem is set when an Event of the run is a problem: Flows stopped, a Data Source
	// unhealthy, or a message a Channel failed to deliver.
	Problem bool
}

// ChannelDelivery is the newest delivery of a Channel that was sent or failed.
type ChannelDelivery struct {
	Channel   string
	Failed    bool
	At        time.Time // when its Event happened
	Error     string
	Diagnosis string
}

// NotificationDigest is what Needs attention reads of the Events since a time.
type NotificationDigest struct {
	// Events is how many Events there are.
	Events int
	// Runs are newest first, by their newest Event.
	Runs []EventRun
	// Channels has each Channel's newest delivery that was sent or failed.
	Channels []ChannelDelivery
}

// The parts of a DNS bypass Event's payload the digest reads (notify.DNSBypassData). A quote
// inside a value is escaped, so a name can't be taken for one of them.
const (
	// bypassServers is the list of the servers it names, and bypassServer the only one an
	// Event of Flowmon 2.8.0 or before names.
	bypassServers = `"Servers":\[([^\]]*)\]`
	bypassServer  = `"Server":"([^"]+)"`
	// bypassOngoing marks the daily Event of a bypass that was reported before.
	bypassOngoing = `"Ongoing":true`
)

// NotificationDigest sums the Events since from, leaving out those of the kinds in exclude.
// Runs leave out the daily Events of a DNS bypass that goes on: they tell nothing new.
func (s *Store) NotificationDigest(ctx context.Context, from time.Time, exclude []string) (NotificationDigest, error) {
	cond, args := `occurred >= ?`, []any{from.UTC()}
	for _, k := range exclude {
		cond += ` AND kind <> ?`
		args = append(args, k)
	}
	var d NotificationDigest
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM notification_events WHERE `+cond, args...).Scan(&d.Events); err != nil {
		return d, err
	}
	// A run starts at each Event more than EventRunGap older than the next newer one of its key.
	rows, err := s.db.QueryContext(ctx, `WITH e AS (
			SELECT occurred, rowid AS r, rule, kind, subject, title,
				CASE WHEN kind <> 'bypass' THEN []::VARCHAR[]
					WHEN regexp_matches(payload, '`+bypassServers+`') THEN regexp_extract_all(regexp_extract(payload, '`+bypassServers+`', 1), '"([^"]+)"', 1)
					ELSE regexp_extract_all(payload, '`+bypassServer+`', 1) END AS servers,
				kind IN ('stopped', 'unhealthy') OR id IN (SELECT event FROM notification_deliveries WHERE state = 'failed') AS problem,
				coalesce(kind <> 'bypass' AND lag(occurred) OVER k - occurred > to_microseconds(?), true) AS starts
			FROM notification_events WHERE `+cond+` AND NOT (kind = 'bypass' AND contains(payload, '`+bypassOngoing+`'))
			WINDOW k AS (PARTITION BY rule, kind, subject ORDER BY occurred DESC, rowid DESC)
		), runs AS (
			SELECT *, sum(starts::INTEGER) OVER (PARTITION BY rule, kind, subject ORDER BY occurred DESC, r DESC) AS run FROM e
		)
		SELECT rule, kind, subject, first(title ORDER BY occurred DESC, r DESC), count(*), max(occurred), len(list_distinct(flatten(list(servers)))), bool_or(problem)
		FROM runs GROUP BY rule, kind, subject, run ORDER BY max(occurred) DESC, max(r) DESC`,
		append([]any{EventRunGap.Microseconds()}, args...)...)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var r EventRun
		if err := rows.Scan(&r.Rule, &r.Kind, &r.Subject, &r.Title, &r.Count, &r.Newest, &r.Addresses, &r.Problem); err != nil {
			return d, err
		}
		r.Newest = r.Newest.UTC()
		d.Runs = append(d.Runs, r)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	crows, err := s.db.QueryContext(ctx, `SELECT d.channel,
			first(d.state ORDER BY e.occurred DESC, e.rowid DESC, d.user_id), max(e.occurred),
			first(d.error ORDER BY e.occurred DESC, e.rowid DESC, d.user_id), first(d.diagnosis ORDER BY e.occurred DESC, e.rowid DESC, d.user_id)
		FROM notification_deliveries d JOIN (SELECT id, rowid, occurred FROM notification_events WHERE `+cond+`) e ON e.id = d.event
		WHERE d.state IN ('sent', 'failed') GROUP BY d.channel ORDER BY d.channel`, args...)
	if err != nil {
		return d, err
	}
	defer crows.Close()
	for crows.Next() {
		var c ChannelDelivery
		var state string
		var diag sql.NullString
		if err := crows.Scan(&c.Channel, &state, &c.At, &c.Error, &diag); err != nil {
			return d, err
		}
		c.Failed, c.At, c.Diagnosis = state == DeliveryFailed, c.At.UTC(), diag.String
		d.Channels = append(d.Channels, c)
	}
	return d, crows.Err()
}
