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
