package auth

import (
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
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	for range m.UserLimiter.MaxFailures + 1 {
		if _, err := login(m, "admin", "wrong password!"); !errors.Is(err, ErrBusy) {
			t.Fatalf("with every slot taken: %v, want ErrBusy", err)
		}
	}
	for range cap(hashSlots) {
		<-hashSlots
	}
	if _, err := login(m, "admin", "correct horse battery"); err != nil {
		t.Errorf("checks that never ran must not lock the account: %v", err)
	}
}
