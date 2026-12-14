package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPasswordChecksWaitForAFreeSlotThenGiveUp(t *testing.T) {
	defer func(w time.Duration) { hashWait = w }(hashWait)
	hashWait = 50 * time.Millisecond
	// Other checks hold every slot.
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	if ok, err := VerifyPassword(dummyHash, "not-a-real-password-for-timing"); ok || !errors.Is(err, ErrBusy) {
		t.Errorf("with every slot taken: %v %v, want ErrBusy", ok, err)
	}
	// One frees up while this one waits.
	go func() {
		time.Sleep(10 * time.Millisecond)
		<-hashSlots
	}()
	hashWait = 5 * time.Second
	if ok, err := VerifyPassword(dummyHash, "not-a-real-password-for-timing"); !ok || err != nil {
		t.Errorf("after a slot frees up: %v %v", ok, err)
	}
	for range cap(hashSlots) - 1 {
		<-hashSlots
	}
}

func TestBusyPasswordChecksDoNotCount(t *testing.T) {
	defer func(w time.Duration) { hashWait = w }(hashWait)
	hashWait = time.Millisecond
	m, _, _ := setup(t)
	whileBusy(func() {
		for range m.AccountSourceLimiter.MaxFailures + 1 {
			if _, err := login(m, "admin", "wrong password!"); !errors.Is(err, ErrBusy) {
				t.Fatalf("with every slot taken: %v, want ErrBusy", err)
			}
		}
	})
	if _, err := login(m, "admin", "correct horse battery"); err != nil {
		t.Errorf("checks that never ran must not lock the account: %v", err)
	}
}

func TestBusyPasswordChecksBeforeAChangeDoNotCount(t *testing.T) {
	defer func(w time.Duration) { hashWait = w }(hashWait)
	hashWait = time.Millisecond
	m, s, _ := setup(t)
	admin, err := s.UserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	whileBusy(func() {
		for range m.AccountSourceLimiter.MaxFailures + 1 {
			if err := m.CheckPassword(req("192.0.2.1:5000", nil), admin, "wrong password!"); !errors.Is(err, ErrBusy) {
				t.Fatalf("with every slot taken: %v, want ErrBusy", err)
			}
		}
	})
	if err := m.CheckPassword(req("192.0.2.1:5000", nil), admin, "correct horse battery"); err != nil {
		t.Errorf("checks that never ran must not count: %v", err)
	}
}

// whileBusy runs f with every hash slot taken, and frees them however f ends, so a
// failing test doesn't leave the rest of the package waiting for a slot.
func whileBusy(f func()) {
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	defer func() {
		for range cap(hashSlots) {
			<-hashSlots
		}
	}()
	f()
}
