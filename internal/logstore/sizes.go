package logstore

import (
	"context"
	"math"
	"slices"
	"time"

	"golang.org/x/sync/semaphore"
)

// SourceUse is what the lines of a Data Source amount to.
type SourceUse struct {
	Lines int64
	// Bytes is the length of their messages and fields as text.
	Bytes int64
}

// lineOverhead is about what a line takes besides its text, counted as text: its times, IDs
// and names.
const lineOverhead = 24

// Sizes tells what each Data Source takes of the Log Store. No engine knows that, so it is an
// estimate: the store's size, shared out by the text of the lines. The text of a day is
// measured again only when the day holds another number of lines.
type Sizes struct {
	engine Engine
	one    *semaphore.Weighted // guards days
	days   map[time.Time]map[string]SourceUse
}

func NewSizes(e Engine) *Sizes {
	return &Sizes{engine: e, one: semaphore.NewWeighted(1), days: map[time.Time]map[string]SourceUse{}}
}

// BySource returns the lines of each Data Source that has any, and about how many bytes they
// take on disk. What it measured before ctx ended is kept for the next call.
func (s *Sizes) BySource(ctx context.Context) (map[string]SourceUse, error) {
	if err := s.one.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer s.one.Release(1)
	days, err := s.engine.Days(ctx)
	if err != nil {
		return nil, err
	}
	for d := range s.days {
		if !slices.ContainsFunc(days, d.Equal) {
			delete(s.days, d)
		}
	}
	total, sum := map[string]SourceUse{}, 0.0
	for _, d := range days {
		n, err := s.engine.CountDay(ctx, d)
		if err != nil {
			return nil, err
		}
		use, ok := s.days[d]
		if !ok || linesOf(use) != n {
			if use, err = s.engine.DaySources(ctx, d); err != nil {
				return nil, err
			}
			s.days[d] = use
		}
		for source, u := range use {
			t := total[source]
			total[source] = SourceUse{t.Lines + u.Lines, t.Bytes + u.Bytes + lineOverhead*u.Lines}
			sum += float64(u.Bytes + lineOverhead*u.Lines)
		}
	}
	disk, err := s.engine.Disk(ctx)
	if err != nil {
		return nil, err
	}
	for source, t := range total {
		t.Bytes = int64(math.Round(float64(disk.Used) * float64(t.Bytes) / sum))
		total[source] = t
	}
	return total, nil
}

func linesOf(use map[string]SourceUse) int64 {
	var n int64
	for _, u := range use {
		n += u.Lines
	}
	return n
}
