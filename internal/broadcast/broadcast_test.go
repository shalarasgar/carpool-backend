package broadcast

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var ashgabat = time.FixedZone("Asia/Ashgabat", 5*3600)

func local(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, ashgabat)
}

func weekdays(t *testing.T, iso ...int) Weekdays {
	t.Helper()
	w, ok := WeekdaysOf(iso)
	if !ok {
		t.Fatalf("bad days %v", iso)
	}
	return w
}

func validDraft() Draft {
	return Draft{
		Texts:    Texts{TitleTK: " Salam ", BodyTK: "Täze syýahatlar"},
		Audience: Audience{Segment: SegmentAll},
	}
}

func TestWeekdaysRoundTrip(t *testing.T) {
	w := weekdays(t, 1, 3, 7)
	if !w.Has(time.Monday) || !w.Has(time.Wednesday) || !w.Has(time.Sunday) || w.Has(time.Tuesday) {
		t.Fatalf("set %07b", w)
	}
	if got := w.ISO(); len(got) != 3 || got[0] != 1 || got[1] != 3 || got[2] != 7 {
		t.Fatalf("ISO = %v", got)
	}
	if _, ok := WeekdaysOf([]int{0}); ok {
		t.Fatal("day 0 accepted")
	}
	if _, ok := WeekdaysOf([]int{8}); ok {
		t.Fatal("day 8 accepted")
	}
}

func TestDraftNormalize(t *testing.T) {
	d := validDraft()
	d.Target = ""
	d.TargetFromID = "x"
	d.Audience.InactiveDays = 5
	if err := d.Normalize(); err != nil {
		t.Fatal(err)
	}
	if d.Texts.TitleTK != "Salam" || d.Target != TargetInbox || d.TargetFromID != "" || d.Audience.InactiveDays != 0 {
		t.Fatalf("not normalized: %+v", d)
	}

	cases := []struct {
		name  string
		edit  func(*Draft)
		field string
	}{
		{"no tk title", func(d *Draft) { d.Texts.TitleTK = "  " }, "title_tk"},
		{"no tk body", func(d *Draft) { d.Texts.BodyTK = "" }, "body_tk"},
		{"long title", func(d *Draft) { d.Texts.TitleTK = strings.Repeat("ý", TitleMax+1) }, "title_tk"},
		{"long body", func(d *Draft) { d.Texts.BodyRU = strings.Repeat("я", BodyMax+1) }, "body_ru"},
		{"ru body without title", func(d *Draft) { d.Texts.BodyRU = "Текст" }, "title_ru"},
		{"en title without body", func(d *Draft) { d.Texts.TitleEN = "Hi" }, "body_en"},
		{"segment", func(d *Draft) { d.Audience.Segment = "vip" }, "segment"},
		{"cap too long", func(d *Draft) { d.Audience.CapHours = MaxCapHours + 1 }, "cap_hours"},
		{"negative cap", func(d *Draft) { d.Audience.CapHours = -1 }, "cap_hours"},
		{"city without place", func(d *Draft) { d.Audience.Segment = SegmentCity }, "location_id"},
		{"inactive range", func(d *Draft) { d.Audience = Audience{Segment: SegmentInactive} }, "inactive_days"},
		{"target", func(d *Draft) { d.Target = "url" }, "target"},
		{"same route", func(d *Draft) {
			d.Target, d.TargetFromID, d.TargetToID = TargetSearch, "a", "a"
		}, "target_to_id"},
		{"time of day", func(d *Draft) { d.Schedule = Schedule{Days: AllWeekdays, TimeOfDay: 24 * 60} }, "time_of_day"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := validDraft()
			c.edit(&d)
			err := d.Normalize()
			var fe *FieldError
			if !errors.As(err, &fe) || fe.Field != c.field || !errors.Is(err, ErrValidation) {
				t.Fatalf("err = %v, want field %s", err, c.field)
			}
		})
	}
}

func TestTextsFallBackAsPair(t *testing.T) {
	tx := Texts{TitleTK: "tk", BodyTK: "tk body", TitleRU: "ru", BodyRU: "ru body"}
	if ti, b := tx.For("ru"); ti != "ru" || b != "ru body" {
		t.Fatalf("ru = %q %q", ti, b)
	}
	if ti, b := tx.For("en"); ti != "tk" || b != "tk body" {
		t.Fatalf("en falls back to %q %q", ti, b)
	}
	if ti, _ := tx.For("tk"); ti != "tk" {
		t.Fatalf("tk = %q", ti)
	}
}

func TestNextAfterWeekly(t *testing.T) {
	// Weekdays at 08:00. 2026-11-30 is a Monday.
	s := Schedule{Days: weekdays(t, 1, 2, 3, 4, 5), TimeOfDay: 8 * 60}
	got, ok := NextAfter(s, local(2026, 11, 30, 7, 59), ashgabat)
	if !ok || !got.Equal(local(2026, 11, 30, 8, 0)) {
		t.Fatalf("before 08:00 → %v", got)
	}
	got, _ = NextAfter(s, local(2026, 11, 30, 8, 0), ashgabat)
	if !got.Equal(local(2026, 12, 1, 8, 0)) {
		t.Fatalf("at 08:00 → %v, want the next day", got)
	}
	got, _ = NextAfter(s, local(2026, 12, 4, 9, 0), ashgabat)
	if !got.Equal(local(2026, 12, 7, 8, 0)) {
		t.Fatalf("Friday after the run → %v, want Monday", got)
	}
	// A UTC instant is read in the app's zone: 2026-11-30 02:30 UTC is 07:30 in Ashgabat.
	got, _ = NextAfter(s, time.Date(2026, 11, 30, 2, 30, 0, 0, time.UTC), ashgabat)
	if !got.Equal(local(2026, 11, 30, 8, 0)) {
		t.Fatalf("UTC input → %v", got)
	}

	end := local(2026, 12, 2, 12, 0)
	s.EndsAt = &end
	if _, ok := NextAfter(s, local(2026, 12, 2, 8, 0), ashgabat); ok {
		t.Fatal("run after the end date")
	}
	if _, ok := NextAfter(Schedule{}, local(2026, 12, 2, 8, 0), ashgabat); ok {
		t.Fatal("one-off has a next run")
	}
}

func TestDecide(t *testing.T) {
	due := local(2026, 11, 30, 8, 0) // Monday
	weekly := Broadcast{Draft: Draft{Schedule: Schedule{Days: weekdays(t, 1), TimeOfDay: 8 * 60}}, NextRunAt: &due}

	step := Decide(weekly, due.Add(30*time.Second), ashgabat)
	if !step.Send || step.Missed != 0 || step.Next == nil || !step.Next.Equal(local(2026, 12, 7, 8, 0)) {
		t.Fatalf("on time: %+v", step)
	}

	// Seven hours late, skip-when-late: skipped, next week.
	step = Decide(weekly, due.Add(7*time.Hour), ashgabat)
	if step.Send || step.Missed != 0 || !step.Next.Equal(local(2026, 12, 7, 8, 0)) {
		t.Fatalf("late, skip: %+v", step)
	}

	// Three weeks down, send-late: one send, two later Mondays folded in.
	weekly.SendLate = true
	step = Decide(weekly, local(2026, 12, 20, 10, 0), ashgabat)
	if !step.Send || step.Missed != 2 || !step.Next.Equal(local(2026, 12, 21, 8, 0)) {
		t.Fatalf("outage, send late: %+v", step)
	}

	once := Broadcast{NextRunAt: &due}
	step = Decide(once, due.Add(2*time.Hour), ashgabat)
	if step.Send || step.Next != nil {
		t.Fatalf("late one-off without send-late: %+v", step)
	}
	once.SendLate = true
	if step = Decide(once, due.Add(2*time.Hour), ashgabat); !step.Send || step.Next != nil {
		t.Fatalf("late one-off with send-late: %+v", step)
	}

	end := local(2026, 12, 1, 0, 0)
	weekly.Schedule.EndsAt = &end
	if step = Decide(weekly, due, ashgabat); !step.Send || step.Next != nil {
		t.Fatalf("last run should finish: %+v", step)
	}
}

func TestTransitions(t *testing.T) {
	now := local(2026, 11, 29, 12, 0)
	b := Broadcast{Status: StatusDraft}

	l, err := b.Launch(now, ashgabat)
	if err != nil || l.Status != StatusScheduled || !l.NextRunAt.Equal(now) {
		t.Fatalf("launch now: %+v %v", l, err)
	}
	past := now.Add(-time.Minute)
	b.Schedule.SendAt = &past
	if _, err := b.Launch(now, ashgabat); !errors.Is(err, ErrValidation) {
		t.Fatalf("launch in the past: %v", err)
	}
	later := now.Add(time.Hour)
	b.Schedule.SendAt = &later
	l, _ = b.Launch(now, ashgabat)
	if !l.NextRunAt.Equal(later) {
		t.Fatalf("launch later: %v", l.NextRunAt)
	}
	if _, err := l.Launch(now, ashgabat); !errors.Is(err, ErrState) {
		t.Fatalf("second launch: %v", err)
	}

	p, err := l.Pause()
	if err != nil || p.Status != StatusPaused || p.NextRunAt != nil {
		t.Fatalf("pause: %+v %v", p, err)
	}
	// Resumed after its time: sent at once.
	r, _ := p.Resume(later.Add(time.Hour), ashgabat)
	if r.Status != StatusScheduled || !r.NextRunAt.Equal(later.Add(time.Hour)) {
		t.Fatalf("resume: %+v", r)
	}

	ended := Broadcast{Status: StatusPaused, Draft: Draft{Schedule: Schedule{Days: AllWeekdays, EndsAt: &past}}}
	if r, _ := ended.Resume(now, ashgabat); r.Status != StatusFinished {
		t.Fatalf("resume past end: %s", r.Status)
	}

	e, err := l.Edit(Draft{Schedule: Schedule{Days: AllWeekdays, TimeOfDay: 13 * 60}}, now, ashgabat)
	if err != nil || e.Status != StatusScheduled || !e.NextRunAt.Equal(local(2026, 11, 29, 13, 0)) {
		t.Fatalf("edit scheduled: %+v %v", e, err)
	}

	c, err := l.Cancel()
	if err != nil || c.Status != StatusCancelled {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := c.Edit(Draft{}, now, ashgabat); !errors.Is(err, ErrState) {
		t.Fatalf("edit cancelled: %v", err)
	}
	if _, err := c.Cancel(); !errors.Is(err, ErrState) {
		t.Fatalf("cancel twice: %v", err)
	}
}
