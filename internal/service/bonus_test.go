package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/auth"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

const (
	bonusDriverID = "11111111-1111-4111-8111-111111111111"
	bonusTripID   = "22222222-2222-4222-8222-222222222222"
)

// fakeBonus records what reaches the store.
type fakeBonus struct {
	BonusStore
	phone, note, by, reason string
	paid                    bonus.PayoutInput
	awards                  []bonus.Award
	payouts                 []bonus.Payout
	trips                   []bonus.PassengerTrip
	arriveAfter             time.Time
	enrolled                bool
	erasedBefore            time.Time
	saved                   int
}

func (f *fakeBonus) CreateBonusDriver(_ context.Context, phone, note, by string) (string, error) {
	f.phone, f.note, f.by = phone, note, by
	return bonusDriverID, nil
}

func (f *fakeBonus) BonusDriver(_ context.Context, id string) (bonus.Driver, error) {
	return bonus.Driver{ID: id}, nil
}

func (f *fakeBonus) BonusDriverByUser(context.Context, string) (bonus.Driver, error) {
	if !f.enrolled {
		return bonus.Driver{}, bonus.ErrNotFound
	}
	return bonus.Driver{ID: bonusDriverID}, nil
}

func (f *fakeBonus) BonusAwards(context.Context, string) ([]bonus.Award, error) { return f.awards, nil }
func (f *fakeBonus) BonusPayouts(context.Context, string) ([]bonus.Payout, error) {
	return f.payouts, nil
}

func (f *fakeBonus) PayBonus(_ context.Context, in bonus.PayoutInput, _ time.Time) (bonus.Payout, bool, error) {
	f.paid = in
	return bonus.Payout{Points: in.Points}, false, nil
}

func (f *fakeBonus) VoidBonusAward(_ context.Context, _, reason, by string, _ time.Time) (string, bool, error) {
	f.reason, f.by = reason, by
	return bonusDriverID, true, nil
}

func (f *fakeBonus) ConfirmBonusAward(_ context.Context, _, by string, _ time.Time) (string, bool, error) {
	f.by = by
	return bonusDriverID, true, nil
}

func (f *fakeBonus) PassengerTrips(_ context.Context, _ string, arriveAfter time.Time) ([]bonus.PassengerTrip, error) {
	f.arriveAfter = arriveAfter
	return f.trips, nil
}

func (f *fakeBonus) DeleteCheckins(_ context.Context, before time.Time) error {
	f.erasedBefore = before
	return nil
}

func (f *fakeBonus) SaveCheckin(context.Context, string, string, bonus.Checkin, time.Time) error {
	f.saved++
	return nil
}

func TestBonusEnrollNormalizesThePhone(t *testing.T) {
	t.Parallel()
	store := &fakeBonus{}
	s := NewBonuses(store, []string{"6", "7"})
	actor := staff.Actor{Name: "Shalar", Role: staff.RoleAdmin}
	if _, err := s.Enroll(context.Background(), actor, "65 12 34 56", "  Mary – Ashgabat "); err != nil {
		t.Fatal(err)
	}
	if store.phone != "+99365123456" || store.note != "Mary – Ashgabat" || store.by != "Shalar" {
		t.Fatalf("store got %q %q %q", store.phone, store.note, store.by)
	}
	if _, err := s.Enroll(context.Background(), actor, "12345", ""); !errors.Is(err, auth.ErrInvalidPhone) {
		t.Fatalf("bad phone = %v", err)
	}
}

func TestBonusPayoutAndVoidCheckTheirInput(t *testing.T) {
	t.Parallel()
	store := &fakeBonus{}
	s := NewBonuses(store, nil)
	actor := staff.Actor{Name: "Shalar"}
	ctx := context.Background()
	if _, _, err := s.Pay(ctx, actor, bonus.PayoutInput{DriverID: bonusDriverID, RequestID: "x", Points: 40}); !errors.Is(err, bonus.ErrValidation) {
		t.Fatalf("bad request id = %v", err)
	}
	if _, _, err := s.Pay(ctx, actor, bonus.PayoutInput{DriverID: bonusDriverID, RequestID: bonusTripID, Points: 40}); err != nil {
		t.Fatal(err)
	}
	if store.paid.PaidBy != "Shalar" {
		t.Fatalf("paid by %q", store.paid.PaidBy)
	}
	if _, _, err := s.Void(ctx, actor, bonusTripID, " "); !errors.Is(err, bonus.ErrValidation) {
		t.Fatalf("void without a reason = %v", err)
	}
	if _, changed, err := s.Void(ctx, actor, bonusTripID, " fake "); err != nil || !changed || store.reason != "fake" {
		t.Fatalf("void = %v %v %q", changed, err, store.reason)
	}
}

func TestBonusMineIsForEnrolledDriversOnly(t *testing.T) {
	t.Parallel()
	store := &fakeBonus{}
	s := NewBonuses(store, nil)
	ctx := context.Background()
	if _, ok, err := s.Mine(ctx, "user"); ok || err != nil {
		t.Fatalf("outsider = %v %v", ok, err)
	}
	if _, _, err := s.MyHistory(ctx, "user", 1, 20); !errors.Is(err, bonus.ErrNotFound) {
		t.Fatalf("outsider history = %v", err)
	}
	store.enrolled = true
	store.awards = []bonus.Award{{ID: "a", Points: 10, Confirmed: &bonus.Confirmation{}, Trip: bonus.Trip{ID: bonusTripID}}}
	store.payouts = []bonus.Payout{{ID: "p", CreatedAt: time.Now()}}
	items, more, err := s.MyHistory(ctx, "user", 1, 1)
	if err != nil || !more || len(items) != 1 || items[0].Payout == nil {
		t.Fatalf("history = %+v %v %v", items, more, err)
	}
	if trip, err := s.MyTrip(ctx, "user", bonusTripID); err != nil || trip.Points() != 10 {
		t.Fatalf("trip = %+v %v", trip, err)
	}
	if _, err := s.MyTrip(ctx, "user", bonusDriverID); !errors.Is(err, bonus.ErrNotFound) {
		t.Fatalf("foreign trip = %v", err)
	}
}

func TestBonusTripsFilterSuspicious(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	old := now.Add(-200 * 24 * time.Hour)
	trip := func(id string) bonus.Trip {
		return bonus.Trip{ID: id, From: bonus.Place{ID: "a"}, To: bonus.Place{ID: "b"}, DepartsAt: old, ArrivesAt: old.Add(time.Hour), CompletedAt: old.Add(time.Hour)}
	}
	store := &fakeBonus{awards: []bonus.Award{
		{ID: "a", Trip: trip("clean"), Passenger: bonus.Passenger{ID: "p1"}},
		{ID: "b", Trip: trip("odd"), Passenger: bonus.Passenger{ID: "p2"}, SameDevice: true},
	}}
	s := NewBonuses(store, nil)
	s.now = func() time.Time { return now }
	all, _, err := s.Trips(context.Background(), bonusDriverID, bonus.TripsAll, 1, 20)
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %v %v", all, err)
	}
	odd, _, err := s.Trips(context.Background(), bonusDriverID, bonus.TripsSuspicious, 1, 20)
	if err != nil || len(odd) != 1 || odd[0].Trip.ID != "odd" {
		t.Fatalf("suspicious = %v %v", odd, err)
	}
	if err := s.Maintain(context.Background()); err != nil || !store.erasedBefore.Equal(now.Add(-bonus.CheckinRetention)) {
		t.Fatalf("erased before %v, %v", store.erasedBefore, err)
	}
}

func TestBonusCheckinRejectsBadValuesBeforeTheStore(t *testing.T) {
	t.Parallel()
	store := &fakeBonus{}
	s := NewBonuses(store, nil)
	ctx := context.Background()
	if err := s.Checkin(ctx, "user", bonusTripID, bonus.Checkin{Stage: "middle"}); !errors.Is(err, bonus.ErrValidation) {
		t.Fatalf("stage = %v", err)
	}
	if err := s.Checkin(ctx, "user", "nope", bonus.Checkin{Stage: bonus.StageStart}); !errors.Is(err, bonus.ErrNotFound) {
		t.Fatalf("trip id = %v", err)
	}
	if store.saved != 0 {
		t.Fatal("a rejected location reached the store")
	}
	if err := s.Checkin(ctx, "user", bonusTripID, bonus.Checkin{Stage: bonus.StageStart}); err != nil || store.saved != 1 {
		t.Fatalf("saved = %d %v", store.saved, err)
	}
}

func TestBonusConfirmAndPassengerCheckins(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	store := &fakeBonus{trips: []bonus.PassengerTrip{
		{TripID: "now", PickupAt: now.Add(-time.Minute)}, {TripID: "ahead", PickupAt: now.Add(time.Hour)},
	}}
	s := NewBonuses(store, nil)
	s.now = func() time.Time { return now }
	ctx := context.Background()
	if _, _, err := s.Confirm(ctx, staff.Actor{Name: "Shalar"}, "nope"); !errors.Is(err, bonus.ErrNotFound) {
		t.Fatalf("bad id = %v", err)
	}
	if d, changed, err := s.Confirm(ctx, staff.Actor{Name: "Shalar"}, bonusTripID); err != nil || !changed || d.ID != bonusDriverID || store.by != "Shalar" {
		t.Fatalf("confirm = %+v %v %v by %q", d, changed, err, store.by)
	}
	got, err := s.PassengerCheckins(ctx, "user")
	if err != nil || len(got.Due) != 1 || got.Due[0].TripID != "now" || len(got.Upcoming) != 1 || got.Upcoming[0] != "ahead" {
		t.Fatalf("checkins = %+v %v", got, err)
	}
	if !store.arriveAfter.Equal(now.Add(-bonus.CheckinCloses)) {
		t.Fatalf("trips since %v", store.arriveAfter)
	}
}
