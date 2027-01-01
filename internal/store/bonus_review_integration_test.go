package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
)

// departedTrip publishes a trip that left seven hours ago with one accepted passenger.
func departedTrip(t *testing.T, db *AppDB, driver, passenger string, pickup int) string {
	t.Helper()
	trip := mkTrip(t, db, driver, tripOpts{})
	if err := db.DecideBooking(context.Background(), driver, mustBook(t, db, trip, passenger, pickup, 2, 1), true, time.Now()); err != nil {
		t.Fatal(err)
	}
	departTripInPast(t, db, trip)
	return trip
}

// sendLocation sends one location of an honest ride from Ashgabat to Mary.
func sendLocation(t *testing.T, db *AppDB, user, trip string, stage bonus.Stage) {
	t.Helper()
	c := bonus.Checkin{Stage: stage, Latitude: 37.95, Longitude: 58.38, AccuracyM: 15, RecordedAt: time.Now().Add(-6 * time.Hour)}
	if stage == bonus.StageEnd {
		c.Latitude, c.Longitude, c.RecordedAt = 37.60, 61.83, time.Now()
	}
	if err := db.SaveCheckin(context.Background(), user, trip, c, time.Now()); err != nil {
		t.Error(err)
	}
}

func TestBonusConfirmsItselfWhenBothRodeTogether(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	p, _ := mkUser(t, db, "Oraz")
	id := enroll(t, db, phone)
	trip := departedTrip(t, db, driver, p, 0)
	sendLocation(t, db, driver, trip, bonus.StageStart)
	sendLocation(t, db, p, trip, bonus.StageStart)
	sendLocation(t, db, driver, trip, bonus.StageEnd)
	if err := db.CompleteTrip(ctx, driver, trip, time.Now()); err != nil {
		t.Fatal(err)
	}
	if b := bonusBalance(t, db, id); b.Earned != 0 || b.Pending != bonus.PointsPerPassenger {
		t.Fatalf("before the passenger's arrival = %+v", b)
	}
	sendLocation(t, db, p, trip, bonus.StageEnd)
	if b := bonusBalance(t, db, id); b.Earned != bonus.PointsPerPassenger || b.Pending != 0 {
		t.Fatalf("after the passenger's arrival = %+v", b)
	}
	awards, err := db.BonusAwards(ctx, id)
	if err != nil || len(awards) != 1 || awards[0].Confirmed == nil || awards[0].Confirmed.By != "" {
		t.Fatalf("awards = %+v %v", awards, err)
	}
}

// The last two locations arrive at the same moment: whichever is second must see the first.
func TestBonusConfirmsWhenLocationsArriveTogether(t *testing.T) {
	db := integrationDB(t)
	driver, phone := mkUser(t, db, "Taxi")
	id := enroll(t, db, phone)
	for round := range 5 {
		p, _ := mkUser(t, db, "Oraz")
		trip := departedTrip(t, db, driver, p, 0)
		sendLocation(t, db, driver, trip, bonus.StageStart)
		sendLocation(t, db, p, trip, bonus.StageStart)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			if err := db.CompleteTrip(context.Background(), driver, trip, time.Now()); err != nil {
				t.Error(err)
			}
		}()
		for _, user := range []string{driver, p} {
			go func() {
				defer wg.Done()
				sendLocation(t, db, user, trip, bonus.StageEnd)
			}()
		}
		wg.Wait()
		if b := bonusBalance(t, db, id); b.Earned != (round+1)*bonus.PointsPerPassenger || b.Pending != 0 {
			t.Fatalf("round %d: balance = %+v", round, b)
		}
	}
}

func TestBonusStaffDecidesWaitingPoints(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	a, _ := mkUser(t, db, "Oraz")
	b, _ := mkUser(t, db, "Ayna")
	id := enroll(t, db, phone)
	ridePast(t, db, driver, a, b)
	awards, err := db.BonusAwards(ctx, id)
	if err != nil || len(awards) != 2 {
		t.Fatalf("awards = %d %v", len(awards), err)
	}
	now := time.Now()
	if got, changed, err := db.ConfirmBonusAward(ctx, awards[0].ID, "Shalar", now); err != nil || !changed || got != id {
		t.Fatalf("confirm = %q %v %v", got, changed, err)
	}
	if _, changed, err := db.ConfirmBonusAward(ctx, awards[0].ID, "Other", now); err != nil || changed {
		t.Fatalf("second confirm = %v %v", changed, err)
	}
	if _, _, err := db.PayBonus(ctx, bonus.PayoutInput{DriverID: id, RequestID: randomID(t), Points: 10, PaidBy: "x"}, now); err != nil {
		t.Fatal(err)
	}
	// Waiting points were never in the balance, so they can go although nothing is left in it.
	if _, changed, err := db.VoidBonusAward(ctx, awards[1].ID, "fake", "Shalar", now); err != nil || !changed {
		t.Fatalf("void of waiting points = %v %v", changed, err)
	}
	if _, _, err := db.ConfirmBonusAward(ctx, awards[1].ID, "Shalar", now); !errors.Is(err, bonus.ErrAwardVoided) {
		t.Fatalf("confirm of taken-back points = %v", err)
	}
	if _, _, err := db.ConfirmBonusAward(ctx, randomID(t), "Shalar", now); !errors.Is(err, bonus.ErrNotFound) {
		t.Fatalf("unknown award = %v", err)
	}
	if got := bonusBalance(t, db, id); got != (bonus.Balance{Earned: 10, Paid: 10}) {
		t.Fatalf("balance = %+v", got)
	}
}

func TestTripStartedNotice(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	outsider, _ := mkUser(t, db, "Outsider")
	first, _ := mkUser(t, db, "First")
	later, _ := mkUser(t, db, "Later")
	other, _ := mkUser(t, db, "Other")
	departs := time.Now().Add(time.Hour).Truncate(time.Minute)
	trip := mkTrip(t, db, driver, tripOpts{departs: departs})
	plain := mkTrip(t, db, outsider, tripOpts{departs: departs})
	for _, b := range []struct {
		driver, trip, passenger string
		pickup                  int
	}{{driver, trip, first, 0}, {driver, trip, later, 1}, {outsider, plain, other, 0}} {
		if err := db.DecideBooking(ctx, b.driver, mustBook(t, db, b.trip, b.passenger, b.pickup, 2, 1), true, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	enroll(t, db, phone)
	run := func(now time.Time) {
		t.Helper()
		if err := db.inTx(ctx, "test", func(tx pgx.Tx) error { return notifyStarted(ctx, tx, now) }); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, counts map[string]int) {
		t.Helper()
		for user, n := range counts {
			if got := countNotes(t, db, user, "trip_started"); got != n {
				t.Fatalf("%s: %d notices, want %d", when, got, n)
			}
		}
	}
	run(time.Now())
	want("an hour before", map[string]int{first: 0, later: 0, other: 0})

	// The driver starts early: those who get in at the first stop hear it at once.
	start := bonus.Checkin{Stage: bonus.StageStart, Latitude: 37.95, Longitude: 58.38, RecordedAt: time.Now()}
	if err := db.SaveCheckin(ctx, driver, trip, start, time.Now()); err != nil {
		t.Fatal(err)
	}
	want("driver started", map[string]int{first: 1, later: 0, other: 0})
	due, err := db.PassengerTrips(ctx, first, time.Now())
	if err != nil || len(due) != 1 || !due[0].Started || due[0].Completed || due[0].StartDone {
		t.Fatalf("first passenger's trips = %+v %v", due, err)
	}
	if got, err := db.PassengerTrips(ctx, other, time.Now()); err != nil || len(got) != 0 {
		t.Fatalf("trips of an ordinary driver = %+v %v", got, err)
	}

	// Six hours, three stops, no planned time in the middle: the second stop is expected after three.
	run(departs.Add(2 * time.Hour))
	want("before the second stop", map[string]int{first: 1, later: 0})
	run(departs.Add(3 * time.Hour))
	run(departs.Add(4 * time.Hour))
	want("after the second stop", map[string]int{first: 1, later: 1, other: 0, driver: 0})
}
