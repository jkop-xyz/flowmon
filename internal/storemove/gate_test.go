package storemove

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

var day1 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
var day2 = day1.AddDate(0, 0, 1)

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

func TestHoldWaitsForWritesAndHoldsOnlyItsDay(t *testing.T) {
	g := NewGate()
	done := g.Write([]time.Time{day1.Add(3 * time.Hour)}) // any time in the day counts as the day
	var got atomic.Bool
	go func() {
		release, err := g.Hold(context.Background(), day1)
		if err == nil {
			got.Store(true)
			release()
		}
	}()
	time.Sleep(60 * time.Millisecond)
	if got.Load() {
		t.Fatal("the hold started while a write to the day was under way")
	}
	done()
	for i := 0; i < 100 && !got.Load(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !got.Load() {
		t.Fatal("the hold never started")
	}
	release, err := g.Hold(context.Background(), day1)
	if err != nil {
		t.Fatal(err)
	}
	if blocked(func() { g.Write([]time.Time{day2})() }) {
		t.Error("a write to another day waited for the hold")
	}
	if !blocked(func() { g.Write([]time.Time{day2, day1})() }) {
		t.Error("a write that touches the held day went through")
	}
	release()
	if blocked(func() { g.Write([]time.Time{day1})() }) {
		t.Error("a write still waits after the release")
	}
}

func TestHoldAllStopsEveryWrite(t *testing.T) {
	g := NewGate()
	release, err := g.HoldAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !blocked(func() { g.Write([]time.Time{day2})() }) {
		t.Error("a write went through a hold on everything")
	}
	release()
	if blocked(func() { g.Write([]time.Time{day2})() }) {
		t.Error("a write still waits")
	}
}

func TestHoldGivesUpWhenItsContextEnds(t *testing.T) {
	g := NewGate()
	done := g.Write([]time.Time{day1})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := g.Hold(ctx, day1); err == nil {
		t.Fatal("hold succeeded with a write under way")
	}
	done()
	// The failed hold left nothing held.
	if blocked(func() { g.Write([]time.Time{day1})() }) {
		t.Error("a failed hold still blocks writes")
	}
}
