package flowstore

import (
	"context"
	"time"
)

// NotificationReport is a stored Report: a schedule, the sections it holds and its
// Recipients. Sections and Recipients are JSON lists; the notify package reads and
// writes them. Title and Intro are the user's Message Templates, empty for the built-in
// wording.
type NotificationReport struct {
	ID         string
	Name       string
	Enabled    bool
	Frequency  string
	Weekday    int
	AtMinute   int
	Sections   string
	Recipients string
	Title      string
	Intro      string
	Created    time.Time
	Updated    time.Time
}

// NotificationReports returns every Report, oldest first.
func (s *Store) NotificationReports(ctx context.Context) ([]NotificationReport, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, enabled, frequency, weekday, at_minute, sections, recipients, title, intro, created, updated
		FROM notification_reports ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotificationReport
	for rows.Next() {
		var r NotificationReport
		if err := rows.Scan(&r.ID, &r.Name, &r.Enabled, &r.Frequency, &r.Weekday, &r.AtMinute, &r.Sections, &r.Recipients, &r.Title, &r.Intro, &r.Created, &r.Updated); err != nil {
			return nil, err
		}
		r.Created, r.Updated = r.Created.UTC(), r.Updated.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutNotificationReport creates or replaces a Report.
func (s *Store) PutNotificationReport(ctx context.Context, r NotificationReport) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO notification_reports VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Name, r.Enabled, r.Frequency, r.Weekday, r.AtMinute, r.Sections, r.Recipients, r.Title, r.Intro, r.Created.UTC(), r.Updated.UTC())
	return err
}

// DeleteNotificationReport removes a Report and the state kept for it under statePrefix.
// It says whether a Report was removed.
func (s *Store) DeleteNotificationReport(ctx context.Context, id, statePrefix string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM notification_reports WHERE id = ?`, id)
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
