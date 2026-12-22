package appstore

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Audit outcomes.
const (
	AuditOK     = "ok"
	AuditFailed = "failed"
)

// AuditSystem is the actor of changes Flowmon makes itself or takes from the environment.
const AuditSystem = "system"

// AuditEntry is one line of the audit log: who did what, from where. Summaries never
// hold secret values; callers write "password changed", not the password.
type AuditEntry struct {
	ID string
	At time.Time
	// UserID is empty for a failed sign-in and for the system.
	UserID string
	// Username is the actor; for a failed sign-in it is the name that was tried.
	Username string
	// TokenID and TokenName say which personal API token made the request, if one did.
	TokenID, TokenName string
	ClientIP           string
	// Action is what was done, such as "exporters:write approve" or "auth login".
	Action string
	// TargetKind and Target say what it was done to, such as "exporters" and an address.
	TargetKind, Target string
	Summary            string
	Outcome            string
}

// AuditFilter selects entries. Empty fields match everything.
type AuditFilter struct {
	// Username matches the actor exactly, ignoring case.
	Username string
	// Action and Target match when they contain the text, ignoring case.
	Action, Target string
	// From is inclusive, To exclusive; zero means unbounded.
	From, To time.Time
	// Changes keeps only entries that changed something: no sign-in or sign-out, and no
	// request that failed.
	Changes bool
	Limit   int
	Offset  int
}

// SessionActions are the entries about signing in and out, which change nothing.
var SessionActions = []string{"auth login", "auth logout", "auth 2fa required", "auth 2fa failed"}

const auditColumns = `id, occurred_at, user_id, username, token_id, token_name, client_ip, action, target_kind, target, summary, outcome`

// AppendAudit adds an entry, filling its ID and, when zero, its time.
func (s *Store) AppendAudit(ctx context.Context, e AuditEntry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if e.Outcome == "" {
		e.Outcome = AuditOK
	}
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO audit_log (`+auditColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		newID(), e.At.UnixMilli(), e.UserID, e.Username, e.TokenID, e.TokenName, e.ClientIP, e.Action, e.TargetKind, e.Target, e.Summary, e.Outcome)
	return err
}

// likeEscaper makes text safe inside a LIKE pattern that uses \ as its escape.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (f AuditFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.Username != "" {
		conds = append(conds, `LOWER(username) = ?`)
		args = append(args, strings.ToLower(f.Username))
	}
	if f.Action != "" {
		conds = append(conds, `LOWER(action) LIKE ? ESCAPE '\'`)
		args = append(args, "%"+likeEscaper.Replace(strings.ToLower(f.Action))+"%")
	}
	if f.Target != "" {
		conds = append(conds, `LOWER(target) LIKE ? ESCAPE '\'`)
		args = append(args, "%"+likeEscaper.Replace(strings.ToLower(f.Target))+"%")
	}
	if !f.From.IsZero() {
		conds = append(conds, `occurred_at >= ?`)
		args = append(args, f.From.UnixMilli())
	}
	if !f.To.IsZero() {
		conds = append(conds, `occurred_at < ?`)
		args = append(args, f.To.UnixMilli())
	}
	if f.Changes {
		conds = append(conds, `outcome = ? AND action NOT IN (`+strings.TrimSuffix(strings.Repeat("?, ", len(SessionActions)), ", ")+`)`)
		args = append(args, AuditOK)
		for _, a := range SessionActions {
			args = append(args, a)
		}
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListAudit returns matching entries, newest first. A Limit of 0 returns all of them.
func (s *Store) ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	where, args := f.where()
	query := `SELECT ` + auditColumns + ` FROM audit_log` + where + ` ORDER BY occurred_at DESC, id DESC`
	if f.Limit > 0 {
		query += ` LIMIT ` + strconv.Itoa(f.Limit)
		if f.Offset > 0 {
			query += ` OFFSET ` + strconv.Itoa(f.Offset)
		}
	}
	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.UserID, &e.Username, &e.TokenID, &e.TokenName, &e.ClientIP, &e.Action, &e.TargetKind, &e.Target, &e.Summary, &e.Outcome); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteAuditBefore deletes entries older than t and returns how many.
func (s *Store) DeleteAuditBefore(ctx context.Context, t time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM audit_log WHERE occurred_at < ?`), t.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DefaultAuditRetentionDays is how long entries are kept unless the setting says otherwise.
const DefaultAuditRetentionDays = 365

const auditRetentionKey = "audit_retention_days"

// AuditRetentionDays returns how many days entries are kept.
func (s *Store) AuditRetentionDays(ctx context.Context) (int, error) {
	v, err := s.Setting(ctx, auditRetentionKey)
	if errors.Is(err, ErrNotFound) {
		return DefaultAuditRetentionDays, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return DefaultAuditRetentionDays, nil
	}
	return n, nil
}

// SetAuditRetentionDays stores how many days entries are kept.
func (s *Store) SetAuditRetentionDays(ctx context.Context, days int, now time.Time) error {
	return s.SetSetting(ctx, auditRetentionKey, strconv.Itoa(days), now)
}

// ExpireAudit deletes entries older than the retention, counted in whole UTC days: an
// entry goes once its day is more than the retention behind today.
func (s *Store) ExpireAudit(ctx context.Context, now time.Time) (int64, error) {
	days, err := s.AuditRetentionDays(ctx)
	if err != nil {
		return 0, err
	}
	today := now.UTC().Truncate(24 * time.Hour)
	return s.DeleteAuditBefore(ctx, today.AddDate(0, 0, -days))
}
