package bonus

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	dayOne   = time.Date(2026, 12, 21, 7, 0, 0, 0, time.UTC)
	ashgabat = Place{ID: "ashgabat"}
	mary     = Place{ID: "mary"}
)

// Coordinates of the two towns, about 300 km apart.
func at(stage Stage, lat, lng float64, when time.Time) *Checkin {
	return &Checkin{Stage: stage, Latitude: lat, Longitude: lng, RecordedAt: when}
}

func ridden(departs time.Time) Track {
	return Track{Start: at(StageStart, 37.95, 58.38, departs), End: at(StageEnd, 37.60, 61.83, departs.Add(5*time.Hour))}
}

// award is an honest award: a full trip, both locations, a passenger who also rides with others.
func award(id, passenger string, from, to Place, departs time.Time) Award {
	return Award{
		ID: id, Points: PointsPerPassenger, Seats: 1, Confirmed: &Confirmation{}, CreatedAt: departs.Add(5 * time.Hour),
		Trip: Trip{ID: "trip-" + id, From: from, To: to, DepartsAt: departs, ArrivesAt: departs.Add(5 * time.Hour),
			CompletedAt: departs.Add(5 * time.Hour), Driver: ridden(departs)},
		Passenger: Passenger{ID: passenger, OtherDrivers: 1, Track: ridden(departs)},
	}
}

func TestBalance(t *testing.T) {
	t.Parallel()
	b := Balance{Earned: 170, Paid: 40}
	if b.Available() != 130 {
		t.Fatalf("available %d", b.Available())
	}
	for points, want := range map[int]error{
		1: nil, 10: nil, 50: nil, 130: nil, 0: ErrValidation, -40: ErrValidation, 131: ErrInsufficientPoints,
	} {
		if err := b.CheckPayout(points); !errors.Is(err, want) {
			t.Errorf("payout of %d = %v, want %v", points, err, want)
		}
	}
	if err := b.CheckVoid(10); err != nil {
		t.Fatal(err)
	}
	if err := (Balance{Earned: 40, Paid: 40}).CheckVoid(10); !errors.Is(err, ErrPointsPaid) {
		t.Fatalf("void of paid points = %v", err)
	}
}

func TestReviewLeavesHonestTripsAlone(t *testing.T) {
	t.Parallel()
	got := Review([]Award{award("a", "oraz", ashgabat, mary, dayOne)}, dayOne.Add(24*time.Hour))
	if len(got[0].Flags) != 0 || got[0].Ordinal != 1 {
		t.Fatalf("honest award = flags %v, ordinal %d", got[0].Flags, got[0].Ordinal)
	}
}

func TestReviewFlags(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		change func(a *Award)
		want   Flag
	}{
		"one phone":        {func(a *Award) { a.SameDevice = true }, FlagSameDevice},
		"finished early":   {func(a *Award) { a.Trip.CompletedAt = a.Trip.DepartsAt.Add(20 * time.Minute) }, FlagFinishedEarly},
		"account erased":   {func(a *Award) { a.Passenger.Deleted = true }, FlagPassengerDeleted},
		"no passenger end": {func(a *Award) { a.Passenger.Track.End = nil }, FlagLocationMissing},
		"no driver at all": {func(a *Award) { a.Trip.Driver = Track{} }, FlagLocationMissing},
		"passenger stayed home but pressed arrived": {func(a *Award) {
			a.Passenger.Track.End = at(StageEnd, 37.95, 58.38, a.Trip.CompletedAt)
		}, FlagLocationMismatch},
		"nobody moved": {func(a *Award) {
			stay := Track{Start: at(StageStart, 37.95, 58.38, a.Trip.DepartsAt), End: at(StageEnd, 37.95, 58.39, a.Trip.CompletedAt)}
			a.Trip.Driver, a.Passenger.Track = stay, stay
		}, FlagNotMoved},
		"mock location": {func(a *Award) {
			end := *a.Passenger.Track.End
			end.Mocked = true
			a.Passenger.Track.End = &end
		}, FlagLocationFake},
	}
	for name, c := range cases {
		a := award("a", "oraz", ashgabat, mary, dayOne)
		c.change(&a)
		if got := Review([]Award{a}, dayOne.Add(24*time.Hour))[0].Flags; !slices.Contains(got, c.want) {
			t.Errorf("%s: flags = %v, want %s", name, got, c.want)
		}
	}
}

// A passenger who gets in at a later stop confirms the start far from the driver's start, but
// hours later: that is a normal trip.
func TestReviewAcceptsALaterPickup(t *testing.T) {
	t.Parallel()
	a := award("a", "oraz", ashgabat, mary, dayOne)
	a.Passenger.Track.Start = at(StageStart, 37.38, 60.50, dayOne.Add(150*time.Minute)) // Tejen
	if got := Review([]Award{a}, dayOne.Add(24*time.Hour))[0].Flags; len(got) != 0 {
		t.Fatalf("flags = %v", got)
	}
}

// A phone that shares only an approximate location is kilometres off, which is not a lie; a huge
// radius must not excuse any distance either.
func TestReviewAllowsForInaccurateLocations(t *testing.T) {
	t.Parallel()
	a := award("a", "oraz", ashgabat, mary, dayOne)
	off := at(StageStart, 37.995, 58.38, dayOne) // 5 km north of the driver
	off.AccuracyM = 2500
	a.Passenger.Track.Start = off
	if got := Review([]Award{a}, dayOne.Add(24*time.Hour))[0].Flags; len(got) != 0 {
		t.Fatalf("flags = %v", got)
	}
	far := at(StageStart, 37.60, 61.83, dayOne)
	far.AccuracyM = 1_000_000
	a.Passenger.Track.Start = far
	if got := Review([]Award{a}, dayOne.Add(24*time.Hour))[0].Flags; !slices.Contains(got, FlagLocationMismatch) {
		t.Fatalf("a huge radius excused 300 km: %v", got)
	}
}

func TestReviewNumbersRepeatsAndFindsReturns(t *testing.T) {
	t.Parallel()
	there := award("a", "oraz", ashgabat, mary, dayOne)
	back := award("b", "oraz", mary, ashgabat, dayOne.Add(12*time.Hour))
	later := award("c", "oraz", mary, ashgabat, dayOne.Add(10*24*time.Hour))
	other := award("d", "ayna", ashgabat, mary, dayOne)
	got := Review([]Award{later, other, back, there}, dayOne.Add(11*24*time.Hour))

	byID := map[string]Award{}
	for _, a := range got {
		byID[a.ID] = a
	}
	if got[0].ID != "c" {
		t.Fatalf("newest first, got %s", got[0].ID)
	}
	if byID["a"].Ordinal != 1 || byID["b"].Ordinal != 2 || byID["c"].Ordinal != 3 || byID["d"].Ordinal != 1 {
		t.Fatalf("ordinals = %d %d %d %d", byID["a"].Ordinal, byID["b"].Ordinal, byID["c"].Ordinal, byID["d"].Ordinal)
	}
	for id, want := range map[string]bool{"a": true, "b": true, "c": false, "d": false} {
		if slices.Contains(byID[id].Flags, FlagRoundTrip) != want {
			t.Errorf("round trip of %s = %v, want %v", id, !want, want)
		}
	}
}

func TestReviewFlagsPassengersOfOneDriverOnly(t *testing.T) {
	t.Parallel()
	var awards []Award
	for i := range onlyDriverTrips {
		a := award(string(rune('a'+i)), "oraz", ashgabat, mary, dayOne.Add(time.Duration(i)*72*time.Hour))
		a.Passenger.OtherDrivers = 0
		awards = append(awards, a)
	}
	now := dayOne.Add(20 * 24 * time.Hour)
	if !slices.Contains(Review(awards, now)[0].Flags, FlagOnlyThisDriver) {
		t.Fatal("three trips with one driver only are not flagged")
	}
	if slices.Contains(Review(awards[:2], now)[0].Flags, FlagOnlyThisDriver) {
		t.Fatal("two trips are flagged already")
	}
}

// Locations are erased after the retention, which must not make old trips suspicious.
func TestReviewIgnoresErasedLocations(t *testing.T) {
	t.Parallel()
	a := award("a", "oraz", ashgabat, mary, dayOne)
	a.Trip.Driver, a.Passenger.Track = Track{}, Track{}
	if got := Review([]Award{a}, dayOne.Add(CheckinRetention+48*time.Hour))[0].Flags; len(got) != 0 {
		t.Fatalf("flags = %v", got)
	}
}

func TestConfirmsItself(t *testing.T) {
	t.Parallel()
	if a := award("a", "oraz", ashgabat, mary, dayOne); !a.ConfirmsItself() {
		t.Fatal("an honest ride waits for a review")
	}
	for name, change := range map[string]func(a *Award){
		"one phone":           func(a *Award) { a.SameDevice = true },
		"account erased":      func(a *Award) { a.Passenger.Deleted = true },
		"finished early":      func(a *Award) { a.Trip.CompletedAt = a.Trip.DepartsAt.Add(time.Hour) },
		"passenger sent none": func(a *Award) { a.Passenger.Track = Track{} },
		"driver sent no end":  func(a *Award) { a.Trip.Driver.End = nil },
		"passenger at home": func(a *Award) {
			a.Passenger.Track.End = at(StageEnd, 37.95, 58.38, a.Trip.CompletedAt)
		},
		"fake location": func(a *Award) {
			start := *a.Trip.Driver.Start
			start.Mocked = true
			a.Trip.Driver.Start = &start
		},
	} {
		a := award("a", "oraz", ashgabat, mary, dayOne)
		change(&a)
		if a.ConfirmsItself() {
			t.Errorf("%s: confirmed without a review", name)
		}
	}
}

func TestStatusAndFilters(t *testing.T) {
	t.Parallel()
	ok := award("a", "oraz", ashgabat, mary, dayOne)
	waiting := award("b", "ayna", ashgabat, mary, dayOne)
	waiting.Confirmed = nil
	gone := award("c", "batyr", ashgabat, mary, dayOne)
	gone.Void = &Void{Reason: "fake"}
	for _, c := range []struct {
		award            Award
		status           Status
		counted, pending int
	}{{ok, StatusConfirmed, 10, 0}, {waiting, StatusPending, 0, 10}, {gone, StatusVoid, 0, 0}} {
		if c.award.Status() != c.status || c.award.Counted() != c.counted || c.award.Pending() != c.pending {
			t.Errorf("%s = %s %d %d", c.award.ID, c.award.Status(), c.award.Counted(), c.award.Pending())
		}
	}
	trips := ByTrip([]Award{ok, waiting, gone})
	if got := TripsPending.Apply(trips); len(got) != 1 || got[0].Trip.ID != "trip-b" {
		t.Fatalf("pending = %+v", got)
	}
	if got := TripsAll.Apply(trips); len(got) != 3 {
		t.Fatalf("all = %+v", got)
	}
}

func TestDueCheckins(t *testing.T) {
	t.Parallel()
	pickup := dayOne
	for name, c := range map[string]struct {
		trip PassengerTrip
		now  time.Time
		want Stage
	}{
		"an hour before":               {PassengerTrip{PickupAt: pickup}, pickup.Add(-time.Hour), ""},
		"the driver started early":     {PassengerTrip{PickupAt: pickup, Started: true}, pickup.Add(-time.Hour), StageStart},
		"time to get in":               {PassengerTrip{PickupAt: pickup}, pickup, StageStart},
		"start sent, still on the way": {PassengerTrip{PickupAt: pickup, StartDone: true}, pickup.Add(time.Hour), ""},
		"completed":                    {PassengerTrip{PickupAt: pickup, StartDone: true, Completed: true}, pickup.Add(time.Hour), StageEnd},
		"completed, start missed":      {PassengerTrip{PickupAt: pickup, Completed: true}, pickup.Add(time.Hour), StageEnd},
		"all sent":                     {PassengerTrip{PickupAt: pickup, StartDone: true, EndDone: true, Completed: true}, pickup.Add(time.Hour), ""},
	} {
		stage, due := c.trip.Due(c.now)
		if due != (c.want != "") || (due && stage != c.want) {
			t.Errorf("%s = %q %v, want %q", name, stage, due, c.want)
		}
	}
	got := SplitCheckins([]PassengerTrip{
		{TripID: "ahead", PickupAt: pickup.Add(time.Hour)}, {TripID: "riding", PickupAt: pickup, StartDone: true},
		{TripID: "now", PickupAt: pickup},
	}, pickup)
	if len(got.Due) != 1 || got.Due[0].TripID != "now" || !slices.Equal(got.Upcoming, []string{"ahead"}) {
		t.Fatalf("split = %+v", got)
	}
}

func TestHistoryAndOperations(t *testing.T) {
	t.Parallel()
	first := award("a", "oraz", ashgabat, mary, dayOne)
	second := award("b", "ayna", ashgabat, mary, dayOne)
	second.Trip = first.Trip
	second.Void = &Void{Reason: "did not travel", By: "Shalar", At: dayOne.Add(30 * time.Hour)}
	payouts := []Payout{{ID: "p", Points: 40, CreatedAt: dayOne.Add(48 * time.Hour)}}

	trips := ByTrip([]Award{first, second})
	if len(trips) != 1 || len(trips[0].Awards) != 2 || trips[0].Points() != PointsPerPassenger {
		t.Fatalf("trips = %+v", trips)
	}
	h := History(trips, payouts)
	if len(h) != 2 || h[0].Payout == nil || h[1].Trip == nil {
		t.Fatalf("history = %+v", h)
	}
	ops := Operations([]Award{first, second}, payouts)
	if len(ops) != 2 || ops[0].Payout == nil || ops[1].Void == nil || ops[1].Void.ID != "b" {
		t.Fatalf("operations = %+v", ops)
	}
	riders := ByPassenger([]Award{first, second, award("c", "oraz", ashgabat, mary, dayOne.Add(72*time.Hour))})
	if riders[0].Passenger.ID != "oraz" || riders[0].Trips != 2 || riders[0].Points != 20 || riders[1].Points != 0 {
		t.Fatalf("riders = %+v", riders)
	}
}

func TestPage(t *testing.T) {
	t.Parallel()
	list := []int{1, 2, 3}
	if got, more := Page(list, 1, 2); !slices.Equal(got, []int{1, 2}) || !more {
		t.Fatalf("page 1 = %v %v", got, more)
	}
	if got, more := Page(list, 2, 2); !slices.Equal(got, []int{3}) || more {
		t.Fatalf("page 2 = %v %v", got, more)
	}
	if got, more := Page(list, 5, 2); len(got) != 0 || more {
		t.Fatalf("page 5 = %v %v", got, more)
	}
}

func TestCheckinRules(t *testing.T) {
	t.Parallel()
	good := at(StageStart, 37.95, 58.38, dayOne)
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]Checkin{
		"stage": {Stage: "middle"}, "latitude": {Stage: StageStart, Latitude: 91},
		"longitude": {Stage: StageEnd, Longitude: -181}, "accuracy": {Stage: StageEnd, AccuracyM: -1},
	} {
		if err := c.Validate(); !errors.Is(err, ErrValidation) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	arrives := dayOne.Add(5 * time.Hour)
	cases := []struct {
		name     string
		stage    Stage
		recorded time.Time
		now      time.Time
		want     error
	}{
		{"start an hour before", StageStart, dayOne.Add(-time.Hour), dayOne.Add(-time.Hour), nil},
		{"start a day before", StageStart, dayOne.Add(-24 * time.Hour), dayOne.Add(-24 * time.Hour), ErrCheckinClosed},
		{"end before departure", StageEnd, dayOne.Add(-time.Minute), dayOne.Add(-time.Minute), ErrCheckinClosed},
		{"end sent late", StageEnd, arrives, arrives.Add(24 * time.Hour), nil},
		{"end sent too late", StageEnd, arrives, arrives.Add(CheckinCloses + time.Hour), ErrCheckinClosed},
		{"clock ahead", StageEnd, arrives.Add(time.Hour), arrives, ErrCheckinClosed},
	}
	for _, c := range cases {
		got := at(c.stage, 1, 1, c.recorded).CheckTime(dayOne, arrives, c.now)
		if !errors.Is(got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTexts(t *testing.T) {
	t.Parallel()
	if _, err := NormalizeReason("  "); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty reason = %v", err)
	}
	if got, err := NormalizeReason(" ýalan syýahat "); err != nil || got != "ýalan syýahat" {
		t.Fatalf("reason = %q %v", got, err)
	}
	if _, err := NormalizeNote(strings.Repeat("ý", MaxText+1)); !errors.Is(err, ErrValidation) {
		t.Fatalf("long note = %v", err)
	}
}
