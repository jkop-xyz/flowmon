package flowdata

import (
	"time"
)

// Granularity is a Rollup bucket size.
type Granularity string

// Rollup granularities. Minute Rollups live in one table per UTC day, hour Rollups in
// one table per UTC month, so retention drops whole tables.
const (
	Minute Granularity = "minute"
	Hour   Granularity = "hour"
)

// Bucket is the width of one bucket.
func (g Granularity) Bucket() time.Duration {
	if g == Hour {
		return time.Hour
	}
	return time.Minute
}

// Period returns the start of the table period that holds bucket t.
func (g Granularity) Period(t time.Time) time.Time {
	t = t.UTC()
	if g == Hour {
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return t.Truncate(24 * time.Hour)
}

// PeriodEnd returns the end of the period that starts at p.
func (g Granularity) PeriodEnd(p time.Time) time.Time {
	if g == Hour {
		return p.AddDate(0, 1, 0)
	}
	return p.Add(24 * time.Hour)
}
