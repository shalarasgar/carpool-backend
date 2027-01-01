package service

import (
	"context"
	"errors"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/auth"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
	"github.com/shalarasgar/carpool-backend/internal/ride"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

// BonusStore keeps the enrolled drivers, their points and payouts, and trip locations. The
// points themselves are given inside the store when a trip completes.
type BonusStore interface {
	BonusDrivers(ctx context.Context, q ride.UserQuery, page, limit int) ([]bonus.Driver, bool, error)
	BonusDriver(ctx context.Context, id string) (bonus.Driver, error)
	BonusDriverByUser(ctx context.Context, userID string) (bonus.Driver, error)
	CreateBonusDriver(ctx context.Context, phone, note, createdBy string) (string, error)
	UpdateBonusDriver(ctx context.Context, id string, u bonus.DriverUpdate) error
	BonusAwards(ctx context.Context, driverID string) ([]bonus.Award, error)
	BonusPayouts(ctx context.Context, driverID string) ([]bonus.Payout, error)
	PayBonus(ctx context.Context, in bonus.PayoutInput, now time.Time) (bonus.Payout, bool, error)
	ConfirmBonusAward(ctx context.Context, id, by string, now time.Time) (string, bool, error)
	VoidBonusAward(ctx context.Context, id, reason, by string, now time.Time) (string, bool, error)
	CheckinState(ctx context.Context, userID, tripID string) (bonus.CheckinState, error)
	PassengerTrips(ctx context.Context, userID string, arriveAfter time.Time) ([]bonus.PassengerTrip, error)
	SaveCheckin(ctx context.Context, userID, tripID string, c bonus.Checkin, now time.Time) error
	DeleteCheckins(ctx context.Context, before time.Time) error
}

// Bonuses runs the points programme for drivers who advertise the app: the panel's side, the
// driver's own page, and the two locations of a trip that earns points.
type Bonuses struct {
	store    BonusStore
	prefixes []string
	now      func() time.Time
}

// NewBonuses returns the service. prefixes are the mobile prefixes a driver's number must
// have, as for sign-in.
func NewBonuses(store BonusStore, prefixes []string) *Bonuses {
	return &Bonuses{store: store, prefixes: prefixes, now: time.Now}
}

// Maintain erases trip locations past their retention (run by a jobs.Reaper).
func (s *Bonuses) Maintain(ctx context.Context) error {
	return s.store.DeleteCheckins(ctx, s.now().Add(-bonus.CheckinRetention))
}

// Drivers lists the enrolled drivers, active first.
func (s *Bonuses) Drivers(ctx context.Context, q ride.UserQuery, page, limit int) ([]bonus.Driver, bool, error) {
	if err := q.Normalize(); err != nil {
		return nil, false, err
	}
	page, limit = pageBounds(page, limit)
	return s.store.BonusDrivers(ctx, q, page, limit)
}

// Driver returns one enrollment.
func (s *Bonuses) Driver(ctx context.Context, id string) (bonus.Driver, error) {
	if !ride.ValidID(id) {
		return bonus.Driver{}, bonus.ErrNotFound
	}
	return s.store.BonusDriver(ctx, id)
}

// Enroll adds a driver by phone number. A number without an account waits for its owner to
// register.
func (s *Bonuses) Enroll(ctx context.Context, a staff.Actor, phoneRaw, note string) (bonus.Driver, error) {
	phone, err := auth.NormalizePhone(phoneRaw, s.prefixes)
	if err != nil {
		return bonus.Driver{}, err
	}
	if note, err = bonus.NormalizeNote(note); err != nil {
		return bonus.Driver{}, err
	}
	id, err := s.store.CreateBonusDriver(ctx, phone, note, a.Name)
	if err != nil {
		return bonus.Driver{}, err
	}
	return s.store.BonusDriver(ctx, id)
}

// UpdateDriver changes the note or switches the enrollment on or off. Points already earned
// stay and can be paid out while it is off.
func (s *Bonuses) UpdateDriver(ctx context.Context, id string, u bonus.DriverUpdate) (bonus.Driver, error) {
	if !ride.ValidID(id) {
		return bonus.Driver{}, bonus.ErrNotFound
	}
	if err := u.Normalize(); err != nil {
		return bonus.Driver{}, err
	}
	if err := s.store.UpdateBonusDriver(ctx, id, u); err != nil {
		return bonus.Driver{}, err
	}
	return s.store.BonusDriver(ctx, id)
}

// reviewed loads the awards of a driver, numbered and flagged, newest first. It answers
// ErrNotFound for an unknown driver.
func (s *Bonuses) reviewed(ctx context.Context, id string) ([]bonus.Award, error) {
	if _, err := s.Driver(ctx, id); err != nil {
		return nil, err
	}
	awards, err := s.store.BonusAwards(ctx, id)
	if err != nil {
		return nil, err
	}
	return bonus.Review(awards, s.now()), nil
}

// Trips lists a driver's trips with passengers, newest first, narrowed by filter.
func (s *Bonuses) Trips(ctx context.Context, id string, filter bonus.TripFilter, page, limit int) ([]bonus.TripAwards, bool, error) {
	awards, err := s.reviewed(ctx, id)
	if err != nil {
		return nil, false, err
	}
	trips := filter.Apply(bonus.ByTrip(awards))
	page, limit = pageBounds(page, limit)
	items, more := bonus.Page(trips, page, limit)
	return items, more, nil
}

// Passengers sums a driver's passengers, the most frequent first.
func (s *Bonuses) Passengers(ctx context.Context, id string, page, limit int) ([]bonus.Rider, bool, error) {
	awards, err := s.reviewed(ctx, id)
	if err != nil {
		return nil, false, err
	}
	page, limit = pageBounds(page, limit)
	items, more := bonus.Page(bonus.ByPassenger(awards), page, limit)
	return items, more, nil
}

// Operations lists a driver's payouts and points taken back, newest first.
func (s *Bonuses) Operations(ctx context.Context, id string, page, limit int) ([]bonus.Operation, bool, error) {
	awards, err := s.reviewed(ctx, id)
	if err != nil {
		return nil, false, err
	}
	payouts, err := s.store.BonusPayouts(ctx, id)
	if err != nil {
		return nil, false, err
	}
	page, limit = pageBounds(page, limit)
	items, more := bonus.Page(bonus.Operations(awards, payouts), page, limit)
	return items, more, nil
}

// Pay records money handed over to a driver. Repeating a request id changes nothing.
func (s *Bonuses) Pay(ctx context.Context, a staff.Actor, in bonus.PayoutInput) (bonus.Payout, bool, error) {
	if !ride.ValidID(in.DriverID) {
		return bonus.Payout{}, false, bonus.ErrNotFound
	}
	if !ride.ValidID(in.RequestID) {
		return bonus.Payout{}, false, &bonus.FieldError{Field: "request_id", Reason: "format"}
	}
	in.PaidBy = a.Name
	return s.store.PayBonus(ctx, in, s.now())
}

// Confirm counts the points of one award that waited for a review and returns the driver with the
// new balance.
func (s *Bonuses) Confirm(ctx context.Context, a staff.Actor, awardID string) (bonus.Driver, bool, error) {
	if !ride.ValidID(awardID) {
		return bonus.Driver{}, false, bonus.ErrNotFound
	}
	driverID, changed, err := s.store.ConfirmBonusAward(ctx, awardID, a.Name, s.now())
	if err != nil {
		return bonus.Driver{}, false, err
	}
	d, err := s.store.BonusDriver(ctx, driverID)
	return d, changed, err
}

// Void takes the points of one award back and returns the driver with the new balance. The
// driver sees the reason.
func (s *Bonuses) Void(ctx context.Context, a staff.Actor, awardID, reason string) (bonus.Driver, bool, error) {
	if !ride.ValidID(awardID) {
		return bonus.Driver{}, false, bonus.ErrNotFound
	}
	reason, err := bonus.NormalizeReason(reason)
	if err != nil {
		return bonus.Driver{}, false, err
	}
	driverID, changed, err := s.store.VoidBonusAward(ctx, awardID, reason, a.Name, s.now())
	if err != nil {
		return bonus.Driver{}, false, err
	}
	d, err := s.store.BonusDriver(ctx, driverID)
	return d, changed, err
}

// Mine returns the caller's enrollment. ok is false for a user outside the programme. A
// disabled driver keeps the page: the points are still theirs.
func (s *Bonuses) Mine(ctx context.Context, userID string) (d bonus.Driver, ok bool, err error) {
	d, err = s.store.BonusDriverByUser(ctx, userID)
	if errors.Is(err, bonus.ErrNotFound) {
		return bonus.Driver{}, false, nil
	}
	return d, err == nil, err
}

// MyHistory lists the caller's trips with points and payouts, newest first.
func (s *Bonuses) MyHistory(ctx context.Context, userID string, page, limit int) ([]bonus.HistoryItem, bool, error) {
	d, err := s.store.BonusDriverByUser(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	awards, err := s.store.BonusAwards(ctx, d.ID)
	if err != nil {
		return nil, false, err
	}
	payouts, err := s.store.BonusPayouts(ctx, d.ID)
	if err != nil {
		return nil, false, err
	}
	page, limit = pageBounds(page, limit)
	items, more := bonus.Page(bonus.History(bonus.ByTrip(awards), payouts), page, limit)
	return items, more, nil
}

// MyTrip returns one trip of the caller with the points of each passenger.
func (s *Bonuses) MyTrip(ctx context.Context, userID, tripID string) (bonus.TripAwards, error) {
	d, err := s.store.BonusDriverByUser(ctx, userID)
	if err != nil {
		return bonus.TripAwards{}, err
	}
	awards, err := s.store.BonusAwards(ctx, d.ID)
	if err != nil {
		return bonus.TripAwards{}, err
	}
	for _, t := range bonus.ByTrip(awards) {
		if t.Trip.ID == tripID {
			return t, nil
		}
	}
	return bonus.TripAwards{}, bonus.ErrNotFound
}

// CheckinState tells whether a trip asks the caller for locations, and which were sent.
func (s *Bonuses) CheckinState(ctx context.Context, userID, tripID string) (bonus.CheckinState, error) {
	if !ride.ValidID(tripID) {
		return bonus.CheckinState{}, bonus.ErrNotFound
	}
	return s.store.CheckinState(ctx, userID, tripID)
}

// PassengerCheckins tells the caller's phone which locations to send now, as a passenger, and which
// trips ahead will ask for one.
func (s *Bonuses) PassengerCheckins(ctx context.Context, userID string) (bonus.PassengerCheckins, error) {
	now := s.now()
	trips, err := s.store.PassengerTrips(ctx, userID, now.Add(-bonus.CheckinCloses))
	if err != nil {
		return bonus.PassengerCheckins{}, err
	}
	return bonus.SplitCheckins(trips, now), nil
}

// Checkin records where the caller is at a stage of a trip.
func (s *Bonuses) Checkin(ctx context.Context, userID, tripID string, c bonus.Checkin) error {
	if !ride.ValidID(tripID) {
		return bonus.ErrNotFound
	}
	if err := c.Validate(); err != nil {
		return err
	}
	return s.store.SaveCheckin(ctx, userID, tripID, c, s.now())
}
