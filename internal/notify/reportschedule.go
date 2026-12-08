package notify

import (
	"fmt"
	"time"
)

// Frequency is how often a Report is sent.
type Frequency string

// The frequencies.
const (
	Daily   Frequency = "daily"
	Weekly  Frequency = "weekly"
	Monthly Frequency = "monthly"
)

// Schedule says when a Report is sent, on the server's clock. A weekly Report is sent on
// Weekday, a monthly one on day 1.
type Schedule struct {
	Frequency Frequency
	Weekday   time.Weekday
	// AtMinute is the time of day, in minutes after midnight.
	AtMinute int
}

// Validate refuses a schedule that can't be met.
func (s Schedule) Validate() error {
	switch s.Frequency {
	case Daily, Weekly, Monthly:
	default:
		return invalid("frequency", "choose daily, weekly or monthly")
	}
	if s.Weekday < time.Sunday || s.Weekday > time.Saturday {
		return invalid("weekday", "that is not a day of the week")
	}
	if s.AtMinute < 0 || s.AtMinute >= 24*60 {
		return invalid("at", "the time is between 00:00 and 23:59")
	}
	return nil
}

// Period is the span of time a Report covers: [From, To), whole local days.
type Period struct {
	From, To time.Time
}

// at is the time of day on the local date of d.
func (s Schedule) at(d time.Time, loc *time.Location) time.Time {
	y, m, day := d.In(loc).Date()
	return time.Date(y, m, day, s.AtMinute/60, s.AtMinute%60, 0, 0, loc)
}

// Latest returns the latest time the schedule fired at or before now. A time that doesn't
// exist on a day the clocks go forward falls just after the gap.
func (s Schedule) Latest(now time.Time, loc *time.Location) time.Time {
	now = now.In(loc)
	y, m, d := now.Date()
	switch s.Frequency {
	case Weekly:
		for back := 0; back < 8; back++ {
			t := s.at(time.Date(y, m, d-back, 12, 0, 0, 0, loc), loc)
			if t.Weekday() == s.Weekday && !t.After(now) {
				return t
			}
		}
	case Monthly:
		for back := 0; back < 3; back++ {
			t := s.at(time.Date(y, m-time.Month(back), 1, 12, 0, 0, 0, loc), loc)
			if !t.After(now) {
				return t
			}
		}
	default:
		for back := 0; back < 3; back++ {
			t := s.at(time.Date(y, m, d-back, 12, 0, 0, 0, loc), loc)
			if !t.After(now) {
				return t
			}
		}
	}
	return now
}

// PeriodOf is the period a Report sent at run covers: the day, the seven days or the
// month before the day of run. Days are calendar days, so one is 23 or 25 hours long
// when the clocks change.
func (s Schedule) PeriodOf(run time.Time, loc *time.Location) Period {
	y, m, d := run.In(loc).Date()
	switch s.Frequency {
	case Weekly:
		return Period{time.Date(y, m, d-7, 0, 0, 0, 0, loc), time.Date(y, m, d, 0, 0, 0, 0, loc)}
	case Monthly:
		return Period{time.Date(y, m-1, 1, 0, 0, 0, 0, loc), time.Date(y, m, 1, 0, 0, 0, 0, loc)}
	}
	return Period{time.Date(y, m, d-1, 0, 0, 0, 0, loc), time.Date(y, m, d, 0, 0, 0, 0, loc)}
}

// Next returns when the schedule fires after now.
func (s Schedule) Next(now time.Time, loc *time.Location) time.Time {
	y, m, d := s.Latest(now, loc).In(loc).Date()
	switch s.Frequency {
	case Weekly:
		return s.at(time.Date(y, m, d+7, 12, 0, 0, 0, loc), loc)
	case Monthly:
		return s.at(time.Date(y, m+1, 1, 12, 0, 0, 0, loc), loc)
	}
	return s.at(time.Date(y, m, d+1, 12, 0, 0, 0, loc), loc)
}

// Describe says the schedule in words, such as "Every Monday at 08:00".
func (s Schedule) Describe() string {
	at := fmt.Sprintf("%02d:%02d", s.AtMinute/60, s.AtMinute%60)
	switch s.Frequency {
	case Weekly:
		return "Every " + s.Weekday.String() + " at " + at
	case Monthly:
		return "On the 1st of every month at " + at
	}
	return "Every day at " + at
}

// describe names a period for a title: "Mon 1 Dec 2026" for a day, "January 2026" for a
// month, "1 Dec – 7 Dec 2026" for a week.
func (p Period) describe(loc *time.Location) string {
	from, to := p.From.In(loc), p.To.In(loc)
	last := to.AddDate(0, 0, -1)
	switch {
	case from.Year() == last.Year() && from.YearDay() == last.YearDay():
		return from.Format("Mon 2 Jan 2006")
	case from.Day() == 1 && to.Day() == 1 && to.AddDate(0, -1, 0).Month() == from.Month():
		return from.Format("January 2006")
	}
	return from.Format("2 Jan") + " – " + last.Format("2 Jan 2006")
}
