// Package broadcast holds the rules of news broadcasts: push messages that staff write in
// the admin panel and the server sends to a segment of users, once or on a weekly
// schedule. It has no database or HTTP code.
package broadcast

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Status is where a broadcast is in its life.
type Status string

const (
	// StatusDraft is saved but not launched; nothing is sent.
	StatusDraft Status = "draft"
	// StatusScheduled waits for next_run_at.
	StatusScheduled Status = "scheduled"
	// StatusPaused keeps the broadcast but sends nothing until it is resumed.
	StatusPaused Status = "paused"
	// StatusFinished has no run left: a one-off that ran, or a schedule past its end.
	StatusFinished Status = "finished"
	// StatusCancelled was stopped by staff.
	StatusCancelled Status = "cancelled"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusDraft, StatusScheduled, StatusPaused, StatusFinished, StatusCancelled:
		return true
	}
	return false
}

// Editable reports whether the texts, audience and schedule may still change.
func (s Status) Editable() bool {
	return s == StatusDraft || s == StatusScheduled || s == StatusPaused
}

// Segment chooses the recipients.
type Segment string

const (
	SegmentAll Segment = "all"
	// SegmentDrivers is everyone who published at least one trip.
	SegmentDrivers Segment = "drivers"
	// SegmentPassengers is everyone who requested at least one booking.
	SegmentPassengers Segment = "passengers"
	// SegmentNeverTravelled registered but never published a trip or requested a booking.
	SegmentNeverTravelled Segment = "never_travelled"
	// SegmentCity drove a trip that starts or ends in the location (or a place inside it),
	// or booked a segment that does.
	SegmentCity Segment = "city"
	// SegmentInactive has a push token, and none of their devices opened the app within
	// InactiveDays. Tokens are refreshed on every app start, so the newest token time is
	// the last start; tokens older than PUSH_TOKEN_TTL are pruned, which caps the useful range.
	SegmentInactive Segment = "inactive"
)

func (s Segment) valid() bool {
	switch s {
	case SegmentAll, SegmentDrivers, SegmentPassengers, SegmentNeverTravelled, SegmentCity, SegmentInactive:
		return true
	}
	return false
}

// Target is the screen the app opens when the news is tapped.
type Target string

const (
	// TargetInbox opens the notification list.
	TargetInbox Target = "inbox"
	// TargetSearch opens trip search, prefilled with the route when one is set.
	TargetSearch Target = "search"
	// TargetPublish opens the trip publication form.
	TargetPublish Target = "publish"
)

func (t Target) valid() bool { return t == TargetInbox || t == TargetSearch || t == TargetPublish }

// RunStatus is the outcome of one run.
type RunStatus string

const (
	// RunSent wrote the news into every recipient's inbox, from where it is pushed.
	RunSent RunStatus = "sent"
	// RunSkipped was too late and the broadcast does not send late.
	RunSkipped RunStatus = "skipped"
	// RunTest went to one staff-chosen account only, outside the schedule.
	RunTest RunStatus = "test"
)

// Limits.
const (
	TitleMax        = 60
	BodyMax         = 200
	MaxInactiveDays = 365
	// LateLimit is how late a run may start before a broadcast without SendLate skips it.
	LateLimit = time.Hour
	// DefaultCapHours is the frequency cap of a broadcast that does not set one.
	DefaultCapHours = 72
	// MaxCapHours is the longest frequency cap, 30 days.
	MaxCapHours = 720
)

var (
	ErrNotFound = errors.New("broadcast not found")
	// ErrState refuses an action the broadcast's status does not allow.
	ErrState = errors.New("broadcast state does not allow this")
	// ErrUserNotFound is a test send to a number with no live account.
	ErrUserNotFound = errors.New("user not found")
)

// FieldError is a rejected input field. errors.Is(err, ErrValidation) is true.
type FieldError struct {
	Field  string
	Reason string
}

// ErrValidation matches every FieldError.
var ErrValidation = errors.New("validation")

func (e *FieldError) Error() string        { return e.Field + ": " + e.Reason }
func (e *FieldError) Is(target error) bool { return target == ErrValidation }

func invalid(field, reason string) error { return &FieldError{Field: field, Reason: reason} }

// Texts is the news in the app's three languages. Turkmen is required; Russian and
// English are optional and fall back to Turkmen as a pair, so one push never mixes
// languages.
type Texts struct {
	TitleTK, BodyTK string
	TitleRU, BodyRU string
	TitleEN, BodyEN string
}

// For returns the title and body for a user's locale.
func (t Texts) For(locale string) (string, string) {
	switch {
	case locale == "ru" && t.TitleRU != "":
		return t.TitleRU, t.BodyRU
	case locale == "en" && t.TitleEN != "":
		return t.TitleEN, t.BodyEN
	}
	return t.TitleTK, t.BodyTK
}

func (t *Texts) normalize() error {
	fields := []struct {
		name string
		v    *string
		max  int
	}{
		{"title_tk", &t.TitleTK, TitleMax}, {"body_tk", &t.BodyTK, BodyMax},
		{"title_ru", &t.TitleRU, TitleMax}, {"body_ru", &t.BodyRU, BodyMax},
		{"title_en", &t.TitleEN, TitleMax}, {"body_en", &t.BodyEN, BodyMax},
	}
	for _, f := range fields {
		*f.v = strings.TrimSpace(*f.v)
		if utf8.RuneCountInString(*f.v) > f.max {
			return invalid(f.name, "length")
		}
	}
	if t.TitleTK == "" {
		return invalid("title_tk", "required")
	}
	if t.BodyTK == "" {
		return invalid("body_tk", "required")
	}
	pairs := []struct{ title, body, lang string }{{t.TitleRU, t.BodyRU, "ru"}, {t.TitleEN, t.BodyEN, "en"}}
	for _, p := range pairs {
		if p.title == "" && p.body != "" {
			return invalid("title_"+p.lang, "required")
		}
		if p.title != "" && p.body == "" {
			return invalid("body_"+p.lang, "required")
		}
	}
	return nil
}

// Audience chooses who receives a broadcast. Deleted, blocked and opted-out accounts never do.
type Audience struct {
	Segment Segment
	// LocationID is the place of SegmentCity. A welayat includes its cities and etraps.
	LocationID string
	// InactiveDays is the silence of SegmentInactive.
	InactiveDays int
	// CapHours skips people who got any news (real runs, not test sends) within this
	// many hours, whatever broadcast sent it. 0 sends to everyone in the segment.
	CapHours int
}

// Cap is the frequency cap as a duration; zero means none.
func (a Audience) Cap() time.Duration { return time.Duration(a.CapHours) * time.Hour }

// Normalize validates a and clears the fields its segment does not use.
func (a *Audience) Normalize() error {
	if !a.Segment.valid() {
		return invalid("segment", "unknown")
	}
	if a.CapHours < 0 || a.CapHours > MaxCapHours {
		return invalid("cap_hours", "range")
	}
	if a.Segment == SegmentCity {
		if a.LocationID == "" {
			return invalid("location_id", "required")
		}
	} else {
		a.LocationID = ""
	}
	if a.Segment == SegmentInactive {
		if a.InactiveDays < 1 || a.InactiveDays > MaxInactiveDays {
			return invalid("inactive_days", "range")
		}
	} else {
		a.InactiveDays = 0
	}
	return nil
}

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

// Draft is what staff fill in: everything a broadcast says, to whom and when.
type Draft struct {
	Texts    Texts
	Audience Audience
	Target   Target
	// TargetFromID and TargetToID prefill trip search; both are optional.
	TargetFromID string
	TargetToID   string
	Schedule     Schedule
	// SendLate sends a run that starts more than LateLimit late instead of skipping it.
	SendLate bool
}

// Normalize trims and validates d. Times in the past are checked at launch, not here,
// so a draft can be kept and fixed later.
func (d *Draft) Normalize() error {
	if err := d.Texts.normalize(); err != nil {
		return err
	}
	if err := d.Audience.Normalize(); err != nil {
		return err
	}
	if d.Target == "" {
		d.Target = TargetInbox
	}
	if !d.Target.valid() {
		return invalid("target", "unknown")
	}
	if d.Target != TargetSearch {
		d.TargetFromID, d.TargetToID = "", ""
	}
	if d.TargetFromID != "" && d.TargetFromID == d.TargetToID {
		return invalid("target_to_id", "same_as_from")
	}
	return d.Schedule.normalize()
}

// Broadcast is a stored broadcast.
type Broadcast struct {
	ID string
	Draft
	Status Status
	// NextRunAt is the next planned run of a scheduled broadcast, nil otherwise.
	NextRunAt     *time.Time
	CreatedByName string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// LastRun is the newest non-test run, if any (filled by list and get).
	LastRun *Run
}

// Run is one execution of a broadcast. It keeps a copy of the texts it sent, so editing
// the broadcast later does not rewrite history.
type Run struct {
	ID           string
	BroadcastID  string
	Status       RunStatus
	ScheduledFor time.Time
	RanAt        time.Time
	// SkippedRuns counts later occurrences that also passed while the server was not
	// running and were folded into this run.
	SkippedRuns int
	Recipients  int
	// Delivered counts recipients whose push FCM accepted on at least one device.
	Delivered int
	// Viewed counts recipients who opened their inbox after the news arrived.
	Viewed int
	// TestedBy is the staff member of a test run.
	TestedBy string
}

// Size is the audience a broadcast would reach now.
type Size struct {
	// Recipients get the news in their inbox.
	Recipients int
	// WithPush are recipients with at least one device to push to.
	WithPush int
	// Limited match the audience but got other news within the audience's cap.
	Limited int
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

// Launch schedules a draft. A one-off set in the past is refused: staff should see
// the time they typed, not a surprise immediate send.
func (b Broadcast) Launch(now time.Time, loc *time.Location) (Broadcast, error) {
	if b.Status != StatusDraft {
		return b, ErrState
	}
	if !b.Schedule.Recurring() && b.Schedule.SendAt != nil && !b.Schedule.SendAt.After(now) {
		return b, invalid("send_at", "past")
	}
	next, ok := startOfRun(b.Schedule, now, loc)
	if !ok {
		return b, invalid("ends_at", "past")
	}
	b.Status, b.NextRunAt = StatusScheduled, &next
	return b, nil
}

// Pause stops a scheduled broadcast. Runs that pass while paused are not sent later.
func (b Broadcast) Pause() (Broadcast, error) {
	if b.Status != StatusScheduled {
		return b, ErrState
	}
	b.Status, b.NextRunAt = StatusPaused, nil
	return b, nil
}

// Resume schedules a paused broadcast from now. A one-off whose time passed while
// paused is sent at once; a weekly schedule past its end finishes.
func (b Broadcast) Resume(now time.Time, loc *time.Location) (Broadcast, error) {
	if b.Status != StatusPaused {
		return b, ErrState
	}
	next, ok := startOfRun(b.Schedule, now, loc)
	if !ok {
		b.Status = StatusFinished
		return b, nil
	}
	b.Status, b.NextRunAt = StatusScheduled, &next
	return b, nil
}

// Cancel stops a broadcast for good.
func (b Broadcast) Cancel() (Broadcast, error) {
	if !b.Status.Editable() {
		return b, ErrState
	}
	b.Status, b.NextRunAt = StatusCancelled, nil
	return b, nil
}

// Edit replaces what the broadcast says, to whom and when. A scheduled broadcast is
// rescheduled from now under the new schedule, with the same checks as a launch.
func (b Broadcast) Edit(d Draft, now time.Time, loc *time.Location) (Broadcast, error) {
	if !b.Status.Editable() {
		return b, ErrState
	}
	b.Draft = d
	if b.Status != StatusScheduled {
		return b, nil
	}
	b.Status = StatusDraft
	return b.Launch(now, loc)
}
