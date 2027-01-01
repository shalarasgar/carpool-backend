package bonus

import (
	"slices"
	"time"
)

// Flag is a reason to look at an award before paying. A flag never takes points away.
type Flag string

// Flags of an award.
const (
	// FlagSameDevice: the driver and the passenger signed in on one phone.
	FlagSameDevice Flag = "same_device"
	// FlagRoundTrip: the same passenger rode the way back within a day.
	FlagRoundTrip Flag = "round_trip"
	// FlagFinishedEarly: the trip was completed in less than half of its planned time.
	FlagFinishedEarly Flag = "finished_early"
	// FlagOnlyThisDriver: the passenger rides often, and with nobody else.
	FlagOnlyThisDriver Flag = "only_this_driver"
	// FlagPassengerDeleted: the passenger erased the account.
	FlagPassengerDeleted Flag = "passenger_deleted"
	// FlagLocationMissing: the driver or the passenger did not send both locations.
	FlagLocationMissing Flag = "location_missing"
	// FlagLocationMismatch: the two were too far apart to share a car.
	FlagLocationMismatch Flag = "location_mismatch"
	// FlagNotMoved: the driver or the passenger ended where they started.
	FlagNotMoved Flag = "not_moved"
	// FlagLocationFake: a phone reported a location from a mock provider.
	FlagLocationFake Flag = "location_fake"
)

const (
	roundTripWindow = 24 * time.Hour
	// onlyDriverTrips is from how many trips "always the same driver" is worth a look.
	onlyDriverTrips = 3
	// movedKm is the least distance of a trip between two towns.
	movedKm = 5.0
	// togetherKm and togetherKmPerMinute bound how far apart two people in one car can be
	// recorded: the base covers inaccurate GPS, the rate a car at 120 km/h.
	togetherKm          = 3.0
	togetherKmPerMinute = 2.0
	// maxAccuracyKm caps how much of its own inaccuracy one location may excuse: a phone that
	// shares only an approximate location reports 2 to 3 km.
	maxAccuracyKm = 5.0
	// earlyShare is the share of the planned time below which a trip ended early.
	earlyShare = 0.5
)

// Place is a stop's name in the three languages.
type Place struct {
	ID     string
	NameTK string
	NameRU string
	NameEN string
}

// Trip is the trip an award belongs to.
type Trip struct {
	ID          string
	From        Place
	To          Place
	DepartsAt   time.Time
	ArrivesAt   time.Time
	CompletedAt time.Time
	Driver      Track
}

// Passenger is who the points were given for. OtherDrivers counts their completed trips with
// other drivers.
type Passenger struct {
	ID           string
	FirstName    string
	LastName     string
	PhotoURL     string
	Phone        string
	Deleted      bool
	OtherDrivers int
	Track        Track
}

// Void is why, when and by whom points were taken back.
type Void struct {
	Reason string
	By     string
	At     time.Time
}

// Confirmation is when and by whom points were accepted. By is empty when the locations of both
// confirmed them without staff.
type Confirmation struct {
	By string
	At time.Time
}

// Status is where an award stands.
type Status string

// Statuses of an award.
const (
	StatusPending   Status = "pending"
	StatusConfirmed Status = "confirmed"
	StatusVoid      Status = "void"
)

// Award is the points of one passenger on one trip. Ordinal and Flags are set by Review.
type Award struct {
	ID         string
	Trip       Trip
	Passenger  Passenger
	Seats      int
	Points     int
	SameDevice bool
	CreatedAt  time.Time
	Confirmed  *Confirmation
	Void       *Void
	// Ordinal is which trip of this passenger with this driver it is, from 1.
	Ordinal int
	Flags   []Flag
}

// Status tells whether the points count, wait for a review or were taken back.
func (a Award) Status() Status {
	switch {
	case a.Void != nil:
		return StatusVoid
	case a.Confirmed != nil:
		return StatusConfirmed
	default:
		return StatusPending
	}
}

// Counted is the points the driver really gets: none while they wait or once taken back.
func (a Award) Counted() int { return a.pointsIf(StatusConfirmed) }

// Pending is the points that wait for a review.
func (a Award) Pending() int { return a.pointsIf(StatusPending) }

func (a Award) pointsIf(s Status) int {
	if a.Status() != s {
		return 0
	}
	return a.Points
}

// ConfirmsItself reports whether the points need no review: both sent both locations, those fit
// a shared ride, and nothing else speaks against it. Riding often with one driver is no reason to
// wait, because repeat passengers are paid like new ones.
func (a Award) ConfirmsItself() bool {
	return !a.SameDevice && !a.Passenger.Deleted && !a.Trip.finishedEarly() &&
		len(locationFlags(a.Trip.Driver, a.Passenger.Track)) == 0
}

// Review numbers a driver's awards per passenger and flags the ones to look at. awards must
// be all awards of one driver; the result is ordered by departure, newest first.
func Review(awards []Award, now time.Time) []Award {
	out := slices.Clone(awards)
	slices.SortFunc(out, func(a, b Award) int {
		if c := a.Trip.DepartsAt.Compare(b.Trip.DepartsAt); c != 0 {
			return c
		}
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	byPassenger := map[string][]Award{}
	for i := range out {
		id := out[i].Passenger.ID
		byPassenger[id] = append(byPassenger[id], out[i])
		out[i].Ordinal = len(byPassenger[id])
	}
	for i := range out {
		out[i].Flags = flags(out[i], byPassenger[out[i].Passenger.ID], now)
	}
	slices.Reverse(out)
	return out
}

func flags(a Award, sameRider []Award, now time.Time) []Flag {
	checks := []struct {
		flag Flag
		hit  bool
	}{
		{FlagSameDevice, a.SameDevice},
		{FlagRoundTrip, hasReturn(a, sameRider)},
		{FlagFinishedEarly, a.Trip.finishedEarly()},
		{FlagOnlyThisDriver, len(sameRider) >= onlyDriverTrips && a.Passenger.OtherDrivers == 0},
		{FlagPassengerDeleted, a.Passenger.Deleted},
	}
	out := []Flag{}
	for _, c := range checks {
		if c.hit {
			out = append(out, c.flag)
		}
	}
	// Old locations are erased, so their absence says nothing.
	if now.Sub(a.Trip.CompletedAt) < CheckinRetention {
		out = append(out, locationFlags(a.Trip.Driver, a.Passenger.Track)...)
	}
	return out
}

func hasReturn(a Award, sameRider []Award) bool {
	return slices.ContainsFunc(sameRider, func(b Award) bool {
		return b.Trip.From.ID == a.Trip.To.ID && b.Trip.To.ID == a.Trip.From.ID &&
			b.Trip.DepartsAt.Sub(a.Trip.DepartsAt).Abs() <= roundTripWindow
	})
}

func (t Trip) finishedEarly() bool {
	planned := t.ArrivesAt.Sub(t.DepartsAt)
	return t.CompletedAt.Sub(t.DepartsAt) < time.Duration(float64(planned)*earlyShare)
}

func locationFlags(driver, passenger Track) []Flag {
	var out []Flag
	if !driver.Complete() || !passenger.Complete() {
		out = append(out, FlagLocationMissing)
	}
	if apart(driver.Start, passenger.Start) || apart(driver.End, passenger.End) {
		out = append(out, FlagLocationMismatch)
	}
	if stayed(driver) || stayed(passenger) {
		out = append(out, FlagNotMoved)
	}
	if driver.mocked() || passenger.mocked() {
		out = append(out, FlagLocationFake)
	}
	return out
}

func stayed(t Track) bool {
	km, ok := t.DistanceKm()
	return ok && km < movedKm
}

// apart reports whether two locations are too far from each other for one car, given the time
// between them. A passenger may get in at a later stop, so the time difference matters.
func apart(a, b *Checkin) bool {
	if a == nil || b == nil {
		return false
	}
	minutes := a.RecordedAt.Sub(b.RecordedAt).Abs().Minutes()
	allowed := togetherKm + togetherKmPerMinute*minutes + a.accuracyKm() + b.accuracyKm()
	return distanceKm(*a, *b) > allowed
}
