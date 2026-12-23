package flowdata

import (
	"errors"
	"testing"
	"time"
)

// Between a copy's failure and its end, writes still find it. It no longer answers for them,
// so the days they go to are copied again.
func TestAWriteAfterTheCopyFailedMarksItsDays(t *testing.T) {
	r := &Router{}
	r.copy.Store(&dayCopy{failed: errors.New("no room")})
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	r.toTarget(nil, op{}, []time.Time{day.Add(9 * time.Hour)})
	if !r.stale[day] {
		t.Errorf("the days to copy again are %v, want %v", r.stale, day)
	}
}
