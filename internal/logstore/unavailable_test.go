package logstore

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestUnavailableEngineFailsEveryOperation(t *testing.T) {
	ctx := context.Background()
	e := Unavailable(errors.New("permission denied"))
	if _, err := e.Search(ctx, Filter{}, ""); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Search: %v", err)
	}
	if err := e.Append(ctx, nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Append: %v", err)
	}
	if _, err := e.Days(ctx); err == nil || err.Error() == "" {
		t.Errorf("Days: %v", err)
	}
	for _, err := range e.ExportDay(ctx, Day(time.Now())) {
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("ExportDay: %v", err)
		}
	}
	if e.Close() != nil {
		t.Error("Close failed")
	}
}

func TestQueueOnUnavailableRefusesAndCountsRefused(t *testing.T) {
	q := NewQueue(Unavailable(errors.New("permission denied")), QueueOptions{})
	defer q.Close(context.Background())
	err := q.Append("src", []LogLine{{Time: time.Now(), Severity: Info, Message: "x"}})
	var full *FullError
	if !errors.As(err, &full) || !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrFull) || full.RetryAfter <= 0 {
		t.Fatalf("Append = %v, want a FullError caused by ErrUnavailable with a retry time", err)
	}
	if c := q.Counts()["src"]; c.Accepted != 0 || c.Refused != 1 || c.Failed != 0 {
		t.Errorf("counts %+v", c)
	}
}
