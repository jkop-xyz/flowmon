package storemove

import (
	"context"
	"testing"
	"time"
)

func blocked(f func()) bool {
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
		return false
	case <-time.After(60 * time.Millisecond):
		return true
	}
}

func TestHoldAllWaitsForWritesAndStopsNewOnes(t *testing.T) {
	g := NewGate()
	done := g.Write()
	got := make(chan func(), 1)
	go func() {
		release, err := g.HoldAll(context.Background())
		if err == nil {
			got <- release
		}
	}()
	select {
	case <-got:
		t.Fatal("the hold started while a write was under way")
	case <-time.After(60 * time.Millisecond):
	}
	// The hold is waiting, so a new write waits behind it.
	if !blocked(func() { g.Write()() }) {
		t.Error("a write went through a hold that was waiting")
	}
	done()
	var release func()
	select {
	case release = <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("the hold never started")
	}
	if !blocked(func() { g.Write()() }) {
		t.Error("a write went through a hold on everything")
	}
	release()
	if blocked(func() { g.Write()() }) {
		t.Error("a write still waits after the release")
	}
}

func TestHoldAllGivesUpWhenItsContextEnds(t *testing.T) {
	g := NewGate()
	done := g.Write()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := g.HoldAll(ctx); err == nil {
		t.Fatal("hold succeeded with a write under way")
	}
	done()
	if blocked(func() { g.Write()() }) {
		t.Error("a failed hold still blocks writes")
	}
}
