package broadcast

import (
	"time"
)

// Weekdays is a set of days, bit time.Weekday (Sunday is bit 0).
type Weekdays uint8

// AllWeekdays is every day of the week.
const AllWeekdays Weekdays = 1<<7 - 1

// Has reports whether d is in the set.
func (w Weekdays) Has(d time.Weekday) bool { return w&(1<<uint(d)) != 0 }

// WeekdaysOf builds a set from ISO day numbers, Monday 1 to Sunday 7.
func WeekdaysOf(iso []int) (Weekdays, bool) {
	var w Weekdays
	for _, d := range iso {
		if d < 1 || d > 7 {
			return 0, false
		}
		w |= 1 << uint(d%7)
	}
	return w, true
}

// ISO lists the set as ISO day numbers in order, Monday first.
func (w Weekdays) ISO() []int {
	out := []int{}
	for d := 1; d <= 7; d++ {
		if w.Has(time.Weekday(d % 7)) {
			out = append(out, d)
		}
	}
	return out
}

// Schedule is when a broadcast runs. With no Days it runs once.
type Schedule struct {
	// Days of a weekly schedule; empty for a one-off.
	Days Weekdays
	// SendAt is the time of a one-off; nil sends as soon as it is launched.
	SendAt *time.Time
	// TimeOfDay is minutes after local midnight, for a weekly schedule.
	TimeOfDay int
	// EndsAt stops a weekly schedule; nil runs until cancelled.
	EndsAt *time.Time
}

// Recurring reports whether the schedule repeats weekly.
func (s Schedule) Recurring() bool { return s.Days != 0 }

func (s *Schedule) normalize() error {
	s.Days &= AllWeekdays
	if s.Recurring() {
		s.SendAt = nil
		if s.TimeOfDay < 0 || s.TimeOfDay >= 24*60 {
			return invalid("time_of_day", "range")
		}
		return nil
	}
	s.TimeOfDay, s.EndsAt = 0, nil
	return nil
}

// startOfRun is the first run time when the broadcast is launched or resumed at now.
// ok is false when no run is left.
func startOfRun(s Schedule, now time.Time, loc *time.Location) (time.Time, bool) {
	if !s.Recurring() {
		if s.SendAt != nil && s.SendAt.After(now) {
			return *s.SendAt, true
		}
		return now, true
	}
	return NextAfter(s, now.Add(-time.Nanosecond), loc)
}

// NextAfter is the first occurrence of a weekly schedule strictly after t, in loc. ok is
// false for a one-off or when the schedule ends first.
func NextAfter(s Schedule, t time.Time, loc *time.Location) (time.Time, bool) {
	if !s.Recurring() {
		return time.Time{}, false
	}
	local := t.In(loc)
	for i := 0; i <= 7; i++ {
		day := local.AddDate(0, 0, i)
		if !s.Days.Has(day.Weekday()) {
			continue
		}
		at := time.Date(day.Year(), day.Month(), day.Day(), s.TimeOfDay/60, s.TimeOfDay%60, 0, 0, loc)
		if !at.After(t) {
			continue
		}
		if s.EndsAt != nil && at.After(*s.EndsAt) {
			return time.Time{}, false
		}
		return at, true
	}
	return time.Time{}, false
}

// Step is what one run of a due broadcast does.
type Step struct {
	// Send is false when the run is skipped for being late.
	Send bool
	// Missed is how many later occurrences also passed before now.
	Missed int
	// Next is the following run; nil finishes the broadcast.
	Next *time.Time
}

// maxMissed bounds the count of missed occurrences after a long outage.
const maxMissed = 1000

// Decide is the run of b, due at *b.NextRunAt, when the scheduler reaches it at now.
// Occurrences that passed during an outage collapse into this one run, so a weekly
// broadcast never sends twice in a row to catch up.
func Decide(b Broadcast, now time.Time, loc *time.Location) Step {
	due := now
	if b.NextRunAt != nil {
		due = *b.NextRunAt
	}
	step := Step{Send: b.SendLate || now.Sub(due) <= LateLimit}
	if !b.Schedule.Recurring() {
		return step
	}
	at := due
	for {
		next, ok := NextAfter(b.Schedule, at, loc)
		if !ok {
			return step
		}
		if next.After(now) {
			step.Next = &next
			return step
		}
		if step.Missed++; step.Missed >= maxMissed {
			// Jump straight to the future after a very long outage.
			if n, ok := NextAfter(b.Schedule, now, loc); ok {
				step.Next = &n
			}
			return step
		}
		at = next
	}
}
