package appstore

import (
	"errors"
	"testing"
)

func TestTwoFactorStore(t *testing.T) {
	forEachDriver(t, func(t *testing.T, s *Store) {
		u, _ := s.CreateUser(ctx, "ann", "h", "viewer", t0)
		other, _ := s.CreateUser(ctx, "bob", "h", "viewer", t0)

		if err := s.EnableTOTP(ctx, u.ID, 7, []string{"a"}, t0); err == nil {
			t.Fatal("enabled without a pending secret")
		}
		if err := s.SetPendingTOTP(ctx, u.ID, "sealed-1"); err != nil {
			t.Fatal(err)
		}
		if err := s.SetPendingTOTP(ctx, u.ID, "sealed-2"); err != nil {
			t.Fatalf("a second setup replaces the first: %v", err)
		}
		if got, _ := s.UserByID(ctx, u.ID); got.TwoFactor {
			t.Error("a pending secret turned 2FA on")
		}
		if err := s.EnableTOTP(ctx, u.ID, 7, []string{"h1", "h2", "h3"}, t0); err != nil {
			t.Fatal(err)
		}
		if err := s.SetPendingTOTP(ctx, u.ID, "sealed-3"); !errors.Is(err, ErrTwoFactorOn) {
			t.Errorf("setup while on: %v", err)
		}
		st, _ := s.TOTP(ctx, u.ID)
		if st != (TOTPState{Sealed: "sealed-2", Enabled: true, LastStep: 7}) {
			t.Errorf("state %+v", st)
		}

		// A step is accepted once, and never an earlier one afterwards.
		if ok, _ := s.AcceptTOTPStep(ctx, u.ID, 7); ok {
			t.Error("the enabling step was accepted again")
		}
		if ok, _ := s.AcceptTOTPStep(ctx, u.ID, 9); !ok {
			t.Error("a newer step was refused")
		}
		if ok, _ := s.AcceptTOTPStep(ctx, u.ID, 8); ok {
			t.Error("an older step was accepted after a newer one")
		}
		if ok, _ := s.AcceptTOTPStep(ctx, other.ID, 9); ok {
			t.Error("a user without 2FA accepted a step")
		}

		// A recovery code works once, for its user only.
		if ok, _ := s.UseRecoveryCode(ctx, other.ID, "h1"); ok {
			t.Error("another user's code worked")
		}
		if ok, _ := s.UseRecoveryCode(ctx, u.ID, "h1"); !ok {
			t.Error("a code was refused")
		}
		if ok, _ := s.UseRecoveryCode(ctx, u.ID, "h1"); ok {
			t.Error("a code worked twice")
		}
		if n, _ := s.RecoveryCodesLeft(ctx, u.ID); n != 2 {
			t.Errorf("%d left", n)
		}
		if err := s.ReplaceRecoveryCodes(ctx, u.ID, []string{"n1"}, t0); err != nil {
			t.Fatal(err)
		}
		if ok, _ := s.UseRecoveryCode(ctx, u.ID, "h2"); ok {
			t.Error("a replaced code worked")
		}

		// Disabling keeps sessions; an admin's reset ends them and removes everything.
		if err := s.CreateSession(ctx, Session{TokenHash: "tok", UserID: u.ID, CreatedAt: t0, ExpiresAt: t0.Add(1e12), LastSeenAt: t0}, u.PasswordHash); err != nil {
			t.Fatal(err)
		}
		if err := s.DisableTOTP(ctx, u.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SessionByTokenHash(ctx, "tok", t0); err != nil {
			t.Errorf("disabling ended the session: %v", err)
		}
		if err := s.SetPendingTOTP(ctx, u.ID, "x"); err != nil {
			t.Fatal(err)
		}
		if err := s.EnableTOTP(ctx, u.ID, 1, []string{"z"}, t0); err != nil {
			t.Fatal(err)
		}
		if err := s.ClearTwoFactor(ctx, u.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SessionByTokenHash(ctx, "tok", t0); !errors.Is(err, ErrNotFound) {
			t.Errorf("reset kept the session: %v", err)
		}
		st, _ = s.TOTP(ctx, u.ID)
		if st != (TOTPState{}) {
			t.Errorf("state after reset %+v", st)
		}
		if n, _ := s.RecoveryCodesLeft(ctx, u.ID); n != 0 {
			t.Errorf("%d codes after reset", n)
		}
		if err := s.ClearTwoFactor(ctx, "missing"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown user: %v", err)
		}
	})
}
