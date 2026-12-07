package appstore

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrTwoFactorOn is returned when a setup step needs 2FA off and it is on.
var ErrTwoFactorOn = errors.New("appstore: two-factor sign-in is already on")

// TOTPState is what is stored about a user's authenticator app.
type TOTPState struct {
	// Sealed is the secret as sealed by the caller; "" when none was started.
	Sealed  string
	Enabled bool
	// LastStep is the newest time step accepted, 0 when none was.
	LastStep int64
}

// TOTP returns a user's authenticator state.
func (s *Store) TOTP(ctx context.Context, userID string) (TOTPState, error) {
	var st TOTPState
	var sealed sql.NullString
	var enabled int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT totp_secret, totp_enabled, totp_last_step FROM users WHERE id = ?`), userID).Scan(&sealed, &enabled, &st.LastStep)
	if errors.Is(err, sql.ErrNoRows) {
		return TOTPState{}, ErrNotFound
	}
	st.Sealed, st.Enabled = sealed.String, enabled != 0
	return st, err
}

// SetPendingTOTP stores a secret the user hasn't confirmed yet, replacing an earlier
// unconfirmed one. It fails with ErrTwoFactorOn when 2FA is already on.
func (s *Store) SetPendingTOTP(ctx context.Context, userID, sealed string) error {
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE users SET totp_secret = ?, totp_last_step = 0 WHERE id = ? AND totp_enabled = 0`), sealed, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.missingOrOn(ctx, userID)
	}
	return nil
}

func (s *Store) missingOrOn(ctx context.Context, userID string) error {
	if _, err := s.UserByID(ctx, userID); err != nil {
		return err
	}
	return ErrTwoFactorOn
}

// EnableTOTP turns 2FA on with the pending secret, remembering step as used, and
// stores the hashes of the recovery codes. It fails with ErrTwoFactorOn when 2FA is
// already on.
func (s *Store) EnableTOTP(ctx context.Context, userID string, step int64, codeHashes []string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, s.q(`UPDATE users SET totp_enabled = 1, totp_last_step = ? WHERE id = ? AND totp_enabled = 0 AND totp_secret IS NOT NULL`), step, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.missingOrOn(ctx, userID)
	}
	if err := replaceCodes(ctx, s, tx, userID, codeHashes, now); err != nil {
		return err
	}
	return tx.Commit()
}

// AcceptTOTPStep records step as used. It reports false when that step or a later one
// was already accepted, so a code can't be used twice.
func (s *Store) AcceptTOTPStep(ctx context.Context, userID string, step int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE users SET totp_last_step = ? WHERE id = ? AND totp_enabled = 1 AND totp_last_step < ?`), step, userID, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// UseRecoveryCode deletes the code with this hash, reporting whether it existed.
func (s *Store) UseRecoveryCode(ctx context.Context, userID, codeHash string) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM recovery_codes WHERE user_id = ? AND code_hash = ?`), userID, codeHash)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RecoveryCodesLeft counts a user's unused recovery codes.
func (s *Store) RecoveryCodesLeft(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM recovery_codes WHERE user_id = ?`), userID).Scan(&n)
	return n, err
}

// ReplaceRecoveryCodes drops the user's recovery codes and stores new ones.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, codeHashes []string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := replaceCodes(ctx, s, tx, userID, codeHashes, now); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceCodes(ctx context.Context, s *Store, tx *sql.Tx, userID string, codeHashes []string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM recovery_codes WHERE user_id = ?`), userID); err != nil {
		return err
	}
	for _, h := range codeHashes {
		if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO recovery_codes (user_id, code_hash, created_at) VALUES (?, ?, ?)`), userID, h, now.UnixMilli()); err != nil {
			return err
		}
	}
	return nil
}

// ClearTwoFactor removes a user's authenticator and recovery codes and ends their
// sessions, for an admin's reset. Clearing a user who has none is not an error.
func (s *Store) ClearTwoFactor(ctx context.Context, userID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := clearTwoFactor(ctx, s, tx, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM sessions WHERE user_id = ?`), userID); err != nil {
		return err
	}
	return tx.Commit()
}

// DisableTOTP turns the user's own 2FA off, keeping their sessions.
func (s *Store) DisableTOTP(ctx context.Context, userID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := clearTwoFactor(ctx, s, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func clearTwoFactor(ctx context.Context, s *Store, tx *sql.Tx, userID string) error {
	res, err := tx.ExecContext(ctx, s.q(`UPDATE users SET totp_secret = NULL, totp_enabled = 0, totp_last_step = 0 WHERE id = ?`), userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, err = tx.ExecContext(ctx, s.q(`DELETE FROM recovery_codes WHERE user_id = ?`), userID)
	return err
}
