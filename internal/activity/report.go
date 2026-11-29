package activity

import (
	"sort"
	"time"
)

// Slot is one hour of the week: Weekday 1 (Monday) to 7 (Sunday), Hour 0–23, local time.
type Slot struct {
	Weekday int
	Hour    int
	// Avg is the mean number of users in this hour over the weeks of the period, counting
	// hours with nobody as zero; Max is the busiest single occurrence.
	Avg float64
	Max int
}

// Report is the activity view of the admin panel.
type Report struct {
	// From is local midnight of the first day asked for; To is now.
	From, To time.Time
	// TrackingSince is the first hour with any count, nil before anyone was counted.
	// Averages start there, so a new installation is not diluted by empty weeks.
	TrackingSince *time.Time
	// Every day from the first counted one (or From) to today; days with nobody are zero.
	Days []DayCount
	// The last 48 hours up to the current one, zeros included.
	Hours []HourCount
	// 7×24 slots, Monday 00:00 first.
	Heatmap []Slot
	// Up to five busiest slots by average, busiest first.
	Peaks []Slot
}

// HoursShown is how many recent hours Report.Hours holds.
const HoursShown = 48

// maxPeaks is how many busiest slots Report.Peaks holds.
const maxPeaks = 5

// BuildReport turns stored counts into the report for the days from..now. hours and days
// may be in any order and may include buckets outside the period.
func BuildReport(hours []HourCount, days []DayCount, first *time.Time, from, now time.Time, loc *time.Location) Report {
	if loc == nil {
		loc = time.UTC
	}
	from = DayStart(from, loc)
	r := Report{From: from, To: now, TrackingSince: first}

	byHour := make(map[int64]int, len(hours))
	for _, h := range hours {
		byHour[HourStart(h.Start, loc).Unix()] = h.Users
	}
	byDay := make(map[int64]int, len(days))
	for _, d := range days {
		byDay[DayStart(d.Day, loc).Unix()] = d.Users
	}

	start := from
	if first != nil && HourStart(*first, loc).After(start) {
		start = HourStart(*first, loc)
	}
	current := HourStart(now, loc)

	// Days: dense from the first counted day to today.
	if first != nil {
		for d := DayStart(start, loc); !d.After(now); d = nextDay(d, loc) {
			r.Days = append(r.Days, DayCount{Day: d, Users: byDay[d.Unix()]})
		}
	}
	// The last 48 hours, the current one included.
	for i := HoursShown - 1; i >= 0; i-- {
		h := HourStart(current.Add(-time.Duration(i)*time.Hour), loc)
		r.Hours = append(r.Hours, HourCount{Start: h, Users: byHour[h.Unix()]})
	}
	// Before anyone was counted the heatmap covers no hours at all.
	heatFrom := current
	if first != nil {
		heatFrom = start
	}
	r.Heatmap = heatmap(byHour, heatFrom, current, loc)
	r.Peaks = peaks(r.Heatmap)
	return r
}

// heatmap averages the hours start..current (the current one excluded: it is still filling
// up) into the 7×24 week slots, Monday 00:00 first.
func heatmap(byHour map[int64]int, start, current time.Time, loc *time.Location) []Slot {
	var sum, seen, peak [7][24]int
	for h := start; h.Before(current); h = HourStart(h.Add(time.Hour), loc) {
		wd, hr := weekday(h), h.Hour()
		n := byHour[h.Unix()]
		sum[wd][hr] += n
		seen[wd][hr]++
		peak[wd][hr] = max(peak[wd][hr], n)
	}
	slots := make([]Slot, 0, 7*24)
	for wd := range 7 {
		for hr := range 24 {
			s := Slot{Weekday: wd + 1, Hour: hr, Max: peak[wd][hr]}
			if seen[wd][hr] > 0 {
				s.Avg = float64(sum[wd][hr]) / float64(seen[wd][hr])
			}
			slots = append(slots, s)
		}
	}
	return slots
}

// peaks returns up to maxPeaks slots with users, busiest on average first.
func peaks(slots []Slot) []Slot {
	var out []Slot
	for _, s := range slots {
		if s.Avg > 0 {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Avg > out[j].Avg })
	if len(out) > maxPeaks {
		out = out[:maxPeaks]
	}
	return out
}

// weekday is 0 for Monday through 6 for Sunday.
func weekday(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }

func nextDay(d time.Time, loc *time.Location) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, loc)
}
