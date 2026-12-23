package flowstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// NotificationRule is a stored Rule. Params and Recipients are JSON; the notify package
// reads and writes both.
type NotificationRule struct {
	ID         string
	Template   string
	Params     string
	Recipients string
	// Messages is JSON: the user's title and body for each Event kind, by kind name.
	// The notify package reads and writes it.
	Messages string
	Cooldown time.Duration
	Enabled  bool
	Builtin  bool
	Created  time.Time
	Updated  time.Time
}

// NotificationEvent is one Event in the log. Counted says the Event started a message or
// was one (a recovery), which is what a cooldown counts from.
type NotificationEvent struct {
	ID      string
	At      time.Time
	Rule    string
	Kind    string
	Subject string
	Title   string
	Body    string
	Link    string
	Payload string
	Counted bool
	// Note says something about how the message was written, such as that the user's
	// Message Template failed and the built-in one was used. Empty for nothing to say.
	Note string
	// Diagnosis is the error the Event reports, classified when it was born, as JSON
	// {code, params, raw}; empty for an Event that reports none, or one stored before.
	Diagnosis string
}

// Delivery states.
const (
	DeliveryPending    = "pending"
	DeliverySent       = "sent"
	DeliveryFailed     = "failed"
	DeliverySuppressed = "suppressed"
)

// NotificationDelivery is what happens to an Event for one Channel. Batch is the id of
// the Event whose message carries this one: its own id unless it joined a batch.
type NotificationDelivery struct {
	Event   string
	Channel string
	// User is the id of the user the delivery is for, when a Rule or Report named a
	// user rather than the Channel; empty for a Channel named directly. A user with
	// nowhere to be reached has a suppressed delivery with an empty Channel.
	User     string
	State    string
	Attempts int
	// Next is when a pending delivery is due.
	Next time.Time
	// SentAt is when a sent delivery was sent.
	SentAt time.Time
	Error  string
	// Diagnosis is Error classified when it happened, as JSON {code, params}; empty
	// without an error, and for a delivery stored before diagnoses were.
	Diagnosis string
	// Reason says why a delivery was suppressed.
	Reason string
	Batch  string
}

// NotificationMute silences a subject, such as a Device. A zero Until lasts until it is
// removed.
type NotificationMute struct {
	Subject string
	Until   time.Time
	Created time.Time
	By      string
}

func messagesOrEmpty(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}

// NotificationRules returns every Rule, oldest first.
func (s *Store) NotificationRules(ctx context.Context) ([]NotificationRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, template, params, recipients, messages, cooldown_seconds, enabled, builtin, created, updated
		FROM notification_rules ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotificationRule
	for rows.Next() {
		var r NotificationRule
		var secs int64
		if err := rows.Scan(&r.ID, &r.Template, &r.Params, &r.Recipients, &r.Messages, &secs, &r.Enabled, &r.Builtin, &r.Created, &r.Updated); err != nil {
			return nil, err
		}
		r.Cooldown = time.Duration(secs) * time.Second
		r.Created, r.Updated = r.Created.UTC(), r.Updated.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddNotificationRule stores r unless a Rule with its id exists, and says whether it did.
func (s *Store) AddNotificationRule(ctx context.Context, r NotificationRule) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO notification_rules (id, template, params, recipients, messages, cooldown_seconds, enabled, builtin, created, updated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		r.ID, r.Template, r.Params, r.Recipients, messagesOrEmpty(r.Messages), int64(r.Cooldown/time.Second), r.Enabled, r.Builtin, r.Created.UTC(), r.Updated.UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// UpdateNotificationRule changes what a user can change of a Rule.
func (s *Store) UpdateNotificationRule(ctx context.Context, r NotificationRule) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notification_rules SET params = ?, recipients = ?, messages = ?, cooldown_seconds = ?, enabled = ?, updated = ? WHERE id = ?`,
		r.Params, r.Recipients, messagesOrEmpty(r.Messages), int64(r.Cooldown/time.Second), r.Enabled, r.Updated.UTC(), r.ID)
	return err
}

// DeleteNotificationRule removes a Rule that isn't built in, and the state detectors kept
// for it under statePrefix. Events it recorded stay in the log. It says whether a Rule
// was removed.
func (s *Store) DeleteNotificationRule(ctx context.Context, id, statePrefix string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM notification_rules WHERE id = ? AND NOT builtin`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM notification_state WHERE starts_with(key, ?)`, statePrefix); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// LastMessage is a Rule's latest message: when it started, and whether a delivery of it failed.
type LastMessage struct {
	At     time.Time
	Failed bool
}

// LastNotificationMessages returns each Rule's latest message: its latest counted Event,
// and whether one of that Event's deliveries failed.
func (s *Store) LastNotificationMessages(ctx context.Context) (map[string]LastMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.rule, e.occurred, coalesce(bool_or(d.state = ?), false)
		FROM notification_events e
		JOIN (SELECT rule, max(occurred) AS at FROM notification_events WHERE counted GROUP BY rule) m ON e.rule = m.rule AND e.occurred = m.at
		LEFT JOIN notification_deliveries d ON d.event = e.id
		WHERE e.counted GROUP BY e.rule, e.occurred`, DeliveryFailed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]LastMessage{}
	for rows.Next() {
		var id string
		var m LastMessage
		if err := rows.Scan(&id, &m.At, &m.Failed); err != nil {
			return nil, err
		}
		m.At = m.At.UTC()
		out[id] = m
	}
	return out, rows.Err()
}

// AddNotificationEvent records an Event and its deliveries together. An Event whose id
// is recorded already is left as it is, so a detector can try again after a crash.
func (s *Store) AddNotificationEvent(ctx context.Context, e NotificationEvent, ds []NotificationDelivery) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO notification_events (id, occurred, rule, kind, subject, title, body, link, payload, counted, note, diagnosis)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		e.ID, e.At.UTC(), e.Rule, e.Kind, e.Subject, e.Title, e.Body, e.Link, e.Payload, e.Counted, e.Note, e.Diagnosis)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	for _, d := range ds {
		var next, sent any
		if !d.Next.IsZero() {
			next = d.Next.UTC()
		}
		if !d.SentAt.IsZero() {
			sent = d.SentAt.UTC()
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_deliveries (event, channel, user_id, state, attempts, next_attempt, sent_at, error, diagnosis, reason, batch)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.Event, d.Channel, d.User, d.State, d.Attempts, next, sent, d.Error, d.Diagnosis, d.Reason, d.Batch); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NotificationEventExists says whether an Event id is in the log.
func (s *Store) NotificationEventExists(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM notification_events WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

// LastCountedNotificationEvent returns when, and of which kind, the latest counted Event of
// a Rule about a subject was.
func (s *Store) LastCountedNotificationEvent(ctx context.Context, rule, subject string) (at time.Time, kind string, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT occurred, kind FROM notification_events WHERE rule = ? AND subject = ? AND counted ORDER BY occurred DESC, rowid DESC LIMIT 1`,
		rule, subject).Scan(&at, &kind)
	if err == sql.ErrNoRows {
		return time.Time{}, "", false, nil
	}
	return at.UTC(), kind, err == nil, err
}

// CountedNotificationSubjects returns the subjects that a Rule has a counted Event about
// after a time.
func (s *Store) CountedNotificationSubjects(ctx context.Context, rule string, after time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT subject FROM notification_events WHERE rule = ? AND counted AND occurred > ?`, rule, after.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var subject string
		if err := rows.Scan(&subject); err != nil {
			return nil, err
		}
		out = append(out, subject)
	}
	return out, rows.Err()
}

// BatchKey says where a batched message goes: a Channel, and the user it is for if any.
type BatchKey struct{ Channel, User string }

// OpenBatch is a message still waiting for others of its kind: its lead Event, and when
// it goes out.
type OpenBatch struct {
	Lead string
	Due  time.Time
}

// OpenNotificationBatches returns, by destination, the messages of a Rule about a subject that
// haven't been tried and are due after now, so another Event can join them.
func (s *Store) OpenNotificationBatches(ctx context.Context, rule, subject string, now time.Time) (map[BatchKey]OpenBatch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.channel, d.user_id, d.event, d.next_attempt FROM notification_deliveries d
		JOIN notification_events e ON e.id = d.event
		WHERE e.rule = ? AND e.subject = ? AND d.state = 'pending' AND d.attempts = 0 AND d.next_attempt > ? AND d.batch = d.event`,
		rule, subject, now.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[BatchKey]OpenBatch{}
	for rows.Next() {
		var k BatchKey
		var b OpenBatch
		if err := rows.Scan(&k.Channel, &k.User, &b.Lead, &b.Due); err != nil {
			return nil, err
		}
		b.Due = b.Due.UTC()
		out[k] = b
	}
	return out, rows.Err()
}

// DueDelivery is a pending delivery with its Event.
type DueDelivery struct {
	NotificationDelivery
	Event NotificationEvent
}

// DueNotificationDeliveries returns the pending deliveries due at or before now, oldest
// first.
func (s *Store) DueNotificationDeliveries(ctx context.Context, now time.Time) ([]DueDelivery, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.channel, d.user_id, d.attempts, d.next_attempt, d.batch,
			e.id, e.occurred, e.rule, e.kind, e.subject, e.title, e.body, e.link, e.payload
		FROM notification_deliveries d JOIN notification_events e ON e.id = d.event
		WHERE d.state = 'pending' AND d.next_attempt <= ? ORDER BY d.next_attempt, e.occurred, e.id, d.channel, d.user_id`, now.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueDelivery
	for rows.Next() {
		var d DueDelivery
		if err := rows.Scan(&d.Channel, &d.User, &d.Attempts, &d.Next, &d.Batch,
			&d.Event.ID, &d.Event.At, &d.Event.Rule, &d.Event.Kind, &d.Event.Subject, &d.Event.Title, &d.Event.Body, &d.Event.Link, &d.Event.Payload); err != nil {
			return nil, err
		}
		d.NotificationDelivery.Event = d.Event.ID
		d.State = DeliveryPending
		d.Next, d.Event.At = d.Next.UTC(), d.Event.At.UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}

// NextNotificationDelivery returns when the next pending delivery is due, if any.
func (s *Store) NextNotificationDelivery(ctx context.Context) (time.Time, bool, error) {
	var t sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT min(next_attempt) FROM notification_deliveries WHERE state = 'pending'`).Scan(&t)
	return t.Time.UTC(), t.Valid, err
}

// UpdateNotificationDeliveries saves the outcome of sending, all or none.
func (s *Store) UpdateNotificationDeliveries(ctx context.Context, ds []NotificationDelivery) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, d := range ds {
		var next, sent any
		if !d.Next.IsZero() {
			next = d.Next.UTC()
		}
		if !d.SentAt.IsZero() {
			sent = d.SentAt.UTC()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notification_deliveries SET state = ?, attempts = ?, next_attempt = ?, sent_at = ?, error = ?, diagnosis = ?, reason = ?
			WHERE event = ? AND channel = ? AND user_id = ?`, d.State, d.Attempts, next, sent, d.Error, d.Diagnosis, d.Reason, d.Event, d.Channel, d.User); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NotificationEventQuery filters the log. Zero fields don't filter.
type NotificationEventQuery struct {
	// IDs keeps only the Events with these ids; empty keeps all.
	IDs     []string
	Kind    string
	Rule    string
	Subject string
	// ExcludeKinds leaves out Events of these kinds.
	ExcludeKinds []string
	// Problems keeps only Events that are a problem by themselves: Flows stopped, a Data Source
	// unhealthy, or a message a Channel failed to deliver.
	Problems bool
	From     time.Time
	To       time.Time
	Limit    int
	Offset   int
}

// LoggedEvent is an Event with what became of it for each Channel.
type LoggedEvent struct {
	NotificationEvent
	Deliveries []NotificationDelivery
}

// NotificationEvents returns the log newest first, and how many Events match.
func (s *Store) NotificationEvents(ctx context.Context, q NotificationEventQuery) ([]LoggedEvent, int, error) {
	var where []string
	var args []any
	add := func(cond string, v any) {
		where = append(where, cond)
		args = append(args, v)
	}
	if len(q.IDs) > 0 {
		where = append(where, "id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(q.IDs)), ",")+")")
		for _, id := range q.IDs {
			args = append(args, id)
		}
	}
	if q.Kind != "" {
		add("kind = ?", q.Kind)
	}
	if q.Rule != "" {
		add("rule = ?", q.Rule)
	}
	for _, k := range q.ExcludeKinds {
		add("kind <> ?", k)
	}
	if q.Subject != "" {
		add("subject = ?", q.Subject)
	}
	if q.Problems {
		where = append(where, `(kind IN ('stopped', 'unhealthy') OR id IN (SELECT event FROM notification_deliveries WHERE state = 'failed'))`)
	}
	if !q.From.IsZero() {
		add("occurred >= ?", q.From.UTC())
	}
	if !q.To.IsZero() {
		add("occurred < ?", q.To.UTC())
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM notification_events`+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, occurred, rule, kind, subject, title, body, link, payload, counted, note, diagnosis FROM notification_events`+cond+
		fmt.Sprintf(` ORDER BY occurred DESC, rowid DESC LIMIT %d OFFSET %d`, limit, max(q.Offset, 0)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []LoggedEvent{}
	index := map[string]int{}
	var ids []any
	for rows.Next() {
		var e LoggedEvent
		if err := rows.Scan(&e.ID, &e.At, &e.Rule, &e.Kind, &e.Subject, &e.Title, &e.Body, &e.Link, &e.Payload, &e.Counted, &e.Note, &e.Diagnosis); err != nil {
			return nil, 0, err
		}
		e.At = e.At.UTC()
		e.Deliveries = []NotificationDelivery{}
		index[e.ID] = len(out)
		ids = append(ids, e.ID)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 {
		return out, total, nil
	}
	drows, err := s.db.QueryContext(ctx, `SELECT event, channel, user_id, state, attempts, next_attempt, sent_at, error, diagnosis, reason, batch FROM notification_deliveries
		WHERE event IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) ORDER BY channel, user_id`, ids...)
	if err != nil {
		return nil, 0, err
	}
	defer drows.Close()
	for drows.Next() {
		var d NotificationDelivery
		var next, sent sql.NullTime
		if err := drows.Scan(&d.Event, &d.Channel, &d.User, &d.State, &d.Attempts, &next, &sent, &d.Error, &d.Diagnosis, &d.Reason, &d.Batch); err != nil {
			return nil, 0, err
		}
		d.Next, d.SentAt = next.Time.UTC(), sent.Time.UTC()
		if !next.Valid {
			d.Next = time.Time{}
		}
		if !sent.Valid {
			d.SentAt = time.Time{}
		}
		out[index[d.Event]].Deliveries = append(out[index[d.Event]].Deliveries, d)
	}
	return out, total, drows.Err()
}

// PruneNotificationEvents deletes Events older than before whose deliveries are settled.
func (s *Store) PruneNotificationEvents(ctx context.Context, before time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	const old = `SELECT id FROM notification_events WHERE occurred < ? AND id NOT IN (SELECT event FROM notification_deliveries WHERE state = 'pending')`
	if _, err := tx.ExecContext(ctx, `DELETE FROM notification_deliveries WHERE event IN (`+old+`)`, before.UTC()); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM notification_events WHERE occurred < ? AND id NOT IN (SELECT event FROM notification_deliveries)`, before.UTC())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, tx.Commit()
}

// NotificationMutes returns every mute, expired ones too.
func (s *Store) NotificationMutes(ctx context.Context) ([]NotificationMute, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT subject, expires, created, muted_by FROM notification_mutes ORDER BY created, subject`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotificationMute
	for rows.Next() {
		var m NotificationMute
		var until sql.NullTime
		if err := rows.Scan(&m.Subject, &until, &m.Created, &m.By); err != nil {
			return nil, err
		}
		if until.Valid {
			m.Until = until.Time.UTC()
		}
		m.Created = m.Created.UTC()
		out = append(out, m)
	}
	return out, rows.Err()
}

// PutNotificationMute mutes a subject, replacing an earlier mute of it.
func (s *Store) PutNotificationMute(ctx context.Context, m NotificationMute) error {
	var until any
	if !m.Until.IsZero() {
		until = m.Until.UTC()
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO notification_mutes VALUES (?, ?, ?, ?)`, m.Subject, until, m.Created.UTC(), m.By)
	return err
}

// DeleteNotificationMute unmutes a subject. One that isn't muted is not an error.
func (s *Store) DeleteNotificationMute(ctx context.Context, subject string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM notification_mutes WHERE subject = ?`, subject)
	return err
}

// NotificationState returns what detectors saved under keys that start with prefix.
func (s *Store) NotificationState(ctx context.Context, prefix string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM notification_state WHERE starts_with(key, ?)`, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetNotificationState saves detector state together; an empty value deletes its key.
func (s *Store) SetNotificationState(ctx context.Context, values map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for k, v := range values {
		if v == "" {
			_, err = tx.ExecContext(ctx, `DELETE FROM notification_state WHERE key = ?`, k)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO notification_state VALUES (?, ?)`, k, v)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
