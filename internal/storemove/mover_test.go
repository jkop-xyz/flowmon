package storemove

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

type fakeLedger struct{}

func (fakeLedger) Move(context.Context, string) (State, error) { return State{Active: "old"}, nil }
func (fakeLedger) SaveMove(context.Context, State) error       { return nil }
func (fakeLedger) SaveCopied(context.Context, string, time.Time, int64) error {
	return nil
}

// fakeSide holds days; compare is what Differ does.
type fakeSide struct {
	days    []time.Time
	compare func(ctx context.Context, days []time.Time) ([]time.Time, error)
}

func (s *fakeSide) Days(context.Context) ([]time.Time, error)          { return s.days, nil }
func (s *fakeSide) CountDay(context.Context, time.Time) (int64, error) { return 1, nil }
func (s *fakeSide) DropDay(context.Context, time.Time) error           { return nil }
func (s *fakeSide) Close() error                                       { return nil }
func (s *fakeSide) Differ(ctx context.Context, _ Side, days []time.Time) ([]time.Time, error) {
	return s.compare(ctx, days)
}

type fakeSubject struct {
	from, to *fakeSide

	mu      sync.Mutex
	gate    *Gate
	touched []time.Time
	copies  int
}

func (s *fakeSubject) Open(context.Context, string) (Side, error) { return s.to, nil }
func (s *fakeSubject) Active() Side                               { return s.from }
func (s *fakeSubject) CopyDay(context.Context, Side, Side, time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.copies++
	return 1, nil
}
func (s *fakeSubject) BeginDual(_ context.Context, _ Side, g *Gate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate = g
	return nil
}
func (s *fakeSubject) CancelDual()   {}
func (s *fakeSubject) Promote() Side { return s.from }
func (s *fakeSubject) TakeTouched() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { s.touched = nil }()
	return s.touched
}

func (s *fakeSubject) write(d time.Time) {
	s.mu.Lock()
	g := s.gate
	s.mu.Unlock()
	done := g.Write()
	defer done()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touched = append(s.touched, d)
}

func (s *fakeSubject) held() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate.mu.Lock()
	defer s.gate.mu.Unlock()
	return s.gate.all
}

// The final check compares, with writes held, only the days written to since all of them
// were compared. When even that takes longer than HoldLimit the writes go on, and the move
// tries again until it fits.
func TestWritesAreHeldForChangedDaysOnlyAndNotForLong(t *testing.T) {
	old := HoldLimit
	HoldLimit = 200 * time.Millisecond
	t.Cleanup(func() { HoldLimit = old })
	today := Day(time.Now())
	days := []time.Time{today.AddDate(0, 0, -2), today.AddDate(0, 0, -1), today}
	sub := &fakeSubject{to: &fakeSide{days: days}}
	inCheck := make(chan struct{}, 10)
	var mu sync.Mutex
	var held [][]time.Time
	settling := 0
	sub.from = &fakeSide{days: days, compare: func(ctx context.Context, ds []time.Time) ([]time.Time, error) {
		if !sub.held() {
			mu.Lock()
			settling++
			mu.Unlock()
			sub.write(today) // goes on meanwhile
			return []time.Time{today}, nil
		}
		mu.Lock()
		held = append(held, slices.Clone(ds))
		first := len(held) == 1
		mu.Unlock()
		if first {
			inCheck <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil, nil
	}}
	m := New("test", Options{Subject: sub, Ledger: fakeLedger{}, Label: "Test", Retry: 10 * time.Millisecond, CloseDelay: time.Millisecond})
	if err := m.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if err := m.Start(context.Background(), "new"); err != nil {
		t.Fatal(err)
	}
	<-inCheck
	began := time.Now()
	sub.write(today)
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("a write waited %s", took)
	}
	for end := time.Now().Add(5 * time.Second); m.Status().Phase != Switched; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not switched: %+v", m.Status())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(held) != 2 || settling != 2 {
		t.Errorf("%d checks with writes held and %d without, want 2 and 2", len(held), settling)
	}
	for _, ds := range held {
		if len(ds) != 1 || !ds[0].Equal(today) {
			t.Errorf("compared %v with writes held, want only %v", ds, today)
		}
	}
	if sub.copies != len(days) {
		t.Errorf("%d copies, want each day once", sub.copies)
	}
}
