package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/bonus"
	"github.com/shalarasgar/carpool-backend/internal/ride"
)

func randomID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func enroll(t *testing.T, db *AppDB, phone string) string {
	t.Helper()
	id, err := db.CreateBonusDriver(context.Background(), phone, "", "Test staff")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// ridePast runs a trip of driver that departed in the past: every passenger books, is approved,
// and the driver completes the trip.
func ridePast(t *testing.T, db *AppDB, driver string, passengers ...string) string {
	t.Helper()
	ctx := context.Background()
	trip := mkTrip(t, db, driver, tripOpts{seats: 8})
	for _, p := range passengers {
		if err := db.DecideBooking(ctx, driver, mustBook(t, db, trip, p, 0, 2, 1), true, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	departTripInPast(t, db, trip)
	if err := db.CompleteTrip(ctx, driver, trip, time.Now()); err != nil {
		t.Fatal(err)
	}
	return trip
}

func bonusBalance(t *testing.T, db *AppDB, id string) bonus.Balance {
	t.Helper()
	d, err := db.BonusDriver(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d.Balance
}

// confirmAll accepts every waiting award of an enrollment, as staff would.
func confirmAll(t *testing.T, db *AppDB, id string) {
	t.Helper()
	awards, err := db.BonusAwards(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range awards {
		if _, _, err := db.ConfirmBonusAward(context.Background(), a.ID, "Shalar", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBonusPointsForEnrolledDriversOnly(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	outsider, _ := mkUser(t, db, "Outsider")
	p1, _ := mkUser(t, db, "Oraz")
	p2, _ := mkUser(t, db, "Ayna")

	ridePast(t, db, driver, p1) // before enrollment: never counted
	id := enroll(t, db, phone)
	if b := bonusBalance(t, db, id); b.Earned != 0 || b.Pending != 0 {
		t.Fatalf("points for a trip before enrollment: %+v", b)
	}
	trip := ridePast(t, db, driver, p1, p2)
	ridePast(t, db, outsider, p1)
	if b := bonusBalance(t, db, id); b.Pending != 2*bonus.PointsPerPassenger {
		t.Fatalf("balance = %+v", b)
	}
	// Completing again gives nothing more, and a repeat passenger is paid on the next trip.
	if err := db.CompleteTrip(ctx, driver, trip, time.Now()); err != nil {
		t.Fatal(err)
	}
	ridePast(t, db, driver, p1)
	if b := bonusBalance(t, db, id); b.Pending != 3*bonus.PointsPerPassenger {
		t.Fatalf("balance after a repeat ride = %+v", b)
	}

	off := false
	if err := db.UpdateBonusDriver(ctx, id, bonus.DriverUpdate{Active: &off}); err != nil {
		t.Fatal(err)
	}
	ridePast(t, db, driver, p2)
	if b := bonusBalance(t, db, id); b.Pending != 3*bonus.PointsPerPassenger {
		t.Fatalf("a disabled driver got points: %+v", b)
	}
	awards, err := db.BonusAwards(ctx, id)
	if err != nil || len(awards) != 3 {
		t.Fatalf("awards = %d %v", len(awards), err)
	}
	for _, a := range awards {
		if a.Trip.From.ID != ashgabat || a.Trip.To.ID != mary || a.Passenger.FirstName == "" || a.Trip.CompletedAt.IsZero() {
			t.Fatalf("award = %+v", a)
		}
		if a.Passenger.ID == p1 && a.Passenger.OtherDrivers != 1 {
			t.Fatalf("other drivers = %d", a.Passenger.OtherDrivers)
		}
	}
}

func TestBonusCancelAndRebookPaysOnce(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	p, _ := mkUser(t, db, "Oraz")
	id := enroll(t, db, phone)
	trip := mkTrip(t, db, driver, tripOpts{})
	first := mustBook(t, db, trip, p, 0, 2, 1)
	if err := db.DecideBooking(ctx, driver, first, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.CancelBooking(ctx, p, first, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Four seats on one booking are still one passenger.
	if err := db.DecideBooking(ctx, driver, mustBook(t, db, trip, p, 0, 2, 4), true, time.Now()); err != nil {
		t.Fatal(err)
	}
	departTripInPast(t, db, trip)
	// The lifecycle job ends the trip here, not the driver: one run starts it, the next
	// completes it.
	for range 2 {
		if err := db.TripLifecycle(ctx, time.Now().Add(time.Minute), 0, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if s := tripStatus(t, db, trip); s != "completed" {
		t.Fatalf("trip = %s", s)
	}
	if b := bonusBalance(t, db, id); b.Pending != bonus.PointsPerPassenger || b.Earned != 0 {
		t.Fatalf("balance = %+v", b)
	}
}

func TestBonusEnrollmentWaitsForTheAccount(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	phone := randomPhone()
	id := enroll(t, db, phone)
	if _, err := db.CreateBonusDriver(ctx, phone, "", "x"); !errors.Is(err, bonus.ErrAlreadyEnrolled) {
		t.Fatalf("second enrollment = %v", err)
	}
	var user string
	if err := db.pool.QueryRow(ctx, `
		INSERT INTO users (phone, first_name, last_name, name) VALUES ($1, 'Late', 'Test', 'Late Test') RETURNING id::text
	`, phone).Scan(&user); err != nil {
		t.Fatal(err)
	}
	p, _ := mkUser(t, db, "Oraz")
	ridePast(t, db, user, p)
	d, err := db.BonusDriverByUser(ctx, user)
	if err != nil || d.ID != id || d.Phone != phone || d.Balance.Pending != bonus.PointsPerPassenger {
		t.Fatalf("driver = %+v %v", d, err)
	}
	if _, err := db.CreateBonusDriver(ctx, phone, "", "x"); !errors.Is(err, bonus.ErrAlreadyEnrolled) {
		t.Fatalf("enrollment of a linked number = %v", err)
	}
	found, _, err := db.BonusDrivers(ctx, ride.UserQuery{Text: phone[4:], Digits: phone[4:]}, 1, 20)
	if err != nil || len(found) != 1 || found[0].ID != id {
		t.Fatalf("search = %+v %v", found, err)
	}
	stranger, _ := mkUser(t, db, "Stranger")
	if _, err := db.BonusDriverByUser(ctx, stranger); !errors.Is(err, bonus.ErrNotFound) {
		t.Fatalf("stranger = %v", err)
	}
}

func TestBonusPayoutsAndVoids(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	id := enroll(t, db, phone)
	var riders []string
	for range 5 {
		p, _ := mkUser(t, db, "Rider")
		riders = append(riders, p)
	}
	ridePast(t, db, driver, riders...)
	now := time.Now()
	pay := func(points int, request string) (bonus.Payout, bool, error) {
		return db.PayBonus(ctx, bonus.PayoutInput{DriverID: id, RequestID: request, Points: points, PaidBy: "Shalar"}, now)
	}
	if _, _, err := pay(10, randomID(t)); !errors.Is(err, bonus.ErrInsufficientPoints) {
		t.Fatalf("payout of points under review = %v", err)
	}
	confirmAll(t, db, id)
	if _, _, err := pay(80, randomID(t)); !errors.Is(err, bonus.ErrInsufficientPoints) {
		t.Fatalf("payout above the balance = %v", err)
	}
	awards, err := db.BonusAwards(ctx, id)
	if err != nil || len(awards) != 5 {
		t.Fatalf("awards = %d %v", len(awards), err)
	}
	if got, changed, err := db.VoidBonusAward(ctx, awards[0].ID, "fake", "Shalar", now); err != nil || !changed || got != id {
		t.Fatalf("void = %q %v %v", got, changed, err)
	}
	if _, changed, err := db.VoidBonusAward(ctx, awards[0].ID, "again", "Shalar", now); err != nil || changed {
		t.Fatalf("second void = %v %v", changed, err)
	}
	request := randomID(t)
	first, repeated, err := pay(40, request)
	if err != nil || repeated || first.Amount != 40 || first.Currency != bonus.Currency {
		t.Fatalf("payout = %+v %v %v", first, repeated, err)
	}
	if again, repeated, err := pay(40, request); err != nil || !repeated || again.ID != first.ID {
		t.Fatalf("repeated payout = %+v %v %v", again, repeated, err)
	}
	if _, _, err := db.VoidBonusAward(ctx, awards[1].ID, "late", "Shalar", now); !errors.Is(err, bonus.ErrPointsPaid) {
		t.Fatalf("void of paid points = %v", err)
	}
	if b := bonusBalance(t, db, id); b.Earned != 40 || b.Paid != 40 {
		t.Fatalf("balance = %+v", b)
	}
	if list, err := db.BonusPayouts(ctx, id); err != nil || len(list) != 1 || list[0].PaidBy != "Shalar" {
		t.Fatalf("payouts = %+v %v", list, err)
	}
}

// Two admins press "pay" at the same moment: the balance allows one of the payouts.
func TestBonusConcurrentPayoutsNeverOverspend(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	id := enroll(t, db, phone)
	var riders []string
	for range 4 {
		p, _ := mkUser(t, db, "Rider")
		riders = append(riders, p)
	}
	ridePast(t, db, driver, riders...)
	confirmAll(t, db, id)
	const tries = 8
	errs := make([]error, tries)
	requests := make([]string, tries)
	for i := range requests {
		requests[i] = randomID(t)
	}
	var wg sync.WaitGroup
	for i := range tries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = db.PayBonus(ctx, bonus.PayoutInput{DriverID: id, RequestID: requests[i], Points: 40, PaidBy: "x"}, time.Now())
		}()
	}
	wg.Wait()
	paid := 0
	for _, err := range errs {
		if err == nil {
			paid++
		} else if !errors.Is(err, bonus.ErrInsufficientPoints) {
			t.Fatal(err)
		}
	}
	if b := bonusBalance(t, db, id); paid != 1 || b.Available() != 0 {
		t.Fatalf("paid %d times, balance %+v", paid, b)
	}
}

func TestBonusSeesOnePhoneForTwoAccounts(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	friend, _ := mkUser(t, db, "Friend")
	honest, _ := mkUser(t, db, "Honest")
	id := enroll(t, db, phone)
	device := randomID(t)
	for user, dev := range map[string]string{driver: device, friend: device, honest: randomID(t)} {
		if _, err := db.pool.Exec(ctx, `
			INSERT INTO refresh_tokens (user_id, token_hash, device_id, expires_at) VALUES ($1::uuid, $2, $3, now())
		`, user, randomID(t), dev); err != nil {
			t.Fatal(err)
		}
	}
	ridePast(t, db, driver, friend, honest)
	awards, err := db.BonusAwards(ctx, id)
	if err != nil || len(awards) != 2 {
		t.Fatalf("awards = %d %v", len(awards), err)
	}
	for _, a := range awards {
		if a.SameDevice != (a.Passenger.ID == friend) {
			t.Fatalf("%s same device = %v", a.Passenger.FirstName, a.SameDevice)
		}
	}
}

func TestCheckinsOnTripsOfEnrolledDrivers(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	p, _ := mkUser(t, db, "Oraz")
	waiting, _ := mkUser(t, db, "Waiting")
	trip := mkTrip(t, db, driver, tripOpts{})
	if err := db.DecideBooking(ctx, driver, mustBook(t, db, trip, p, 0, 2, 1), true, time.Now()); err != nil {
		t.Fatal(err)
	}
	mustBook(t, db, trip, waiting, 0, 2, 1)
	departTripInPast(t, db, trip)
	start := bonus.Checkin{Stage: bonus.StageStart, Latitude: 37.95, Longitude: 58.38, RecordedAt: time.Now().Add(-7 * time.Hour)}
	if err := db.SaveCheckin(ctx, p, trip, start, time.Now()); !errors.Is(err, bonus.ErrCheckinClosed) {
		t.Fatalf("location on an ordinary trip = %v", err)
	}
	id := enroll(t, db, phone)
	for _, user := range []string{driver, p} {
		if s, err := db.CheckinState(ctx, user, trip); err != nil || !s.Required || s.StartDone || s.EndDone {
			t.Fatalf("state = %+v %v", s, err)
		}
	}
	if s, err := db.CheckinState(ctx, waiting, trip); err != nil || s.Required {
		t.Fatalf("pending passenger state = %+v %v", s, err)
	}
	if err := db.SaveCheckin(ctx, waiting, trip, start, time.Now()); !errors.Is(err, bonus.ErrCheckinClosed) {
		t.Fatalf("location of a pending passenger = %v", err)
	}
	if err := db.SaveCheckin(ctx, p, trip, start, time.Now()); err != nil {
		t.Fatal(err)
	}
	moved := start
	moved.Latitude = 10
	if err := db.SaveCheckin(ctx, p, trip, moved, time.Now()); err != nil {
		t.Fatalf("repeat = %v", err)
	}
	if err := db.CompleteTrip(ctx, driver, trip, time.Now()); err != nil {
		t.Fatal(err)
	}
	// The passenger may confirm the arrival after the driver closed the trip.
	end := bonus.Checkin{Stage: bonus.StageEnd, Latitude: 37.6, Longitude: 61.83, Mocked: true, RecordedAt: time.Now()}
	if err := db.SaveCheckin(ctx, p, trip, end, time.Now()); err != nil {
		t.Fatal(err)
	}
	if s, err := db.CheckinState(ctx, p, trip); err != nil || !s.StartDone || !s.EndDone {
		t.Fatalf("state = %+v %v", s, err)
	}
	awards, err := db.BonusAwards(ctx, id)
	if err != nil || len(awards) != 1 {
		t.Fatalf("awards = %d %v", len(awards), err)
	}
	track := awards[0].Passenger.Track
	if !track.Complete() || track.Start.Latitude != 37.95 || !track.End.Mocked || awards[0].Trip.Driver.Start != nil {
		t.Fatalf("track = %+v", awards[0])
	}
}

func TestDeletingAnAccountErasesItsLocationsAndEndsTheProgramme(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	driver, phone := mkUser(t, db, "Taxi")
	p, _ := mkUser(t, db, "Oraz")
	id := enroll(t, db, phone)
	trip := ridePast(t, db, driver, p)
	c := bonus.Checkin{Stage: bonus.StageEnd, Latitude: 37.6, Longitude: 61.83, RecordedAt: time.Now()}
	for _, user := range []string{driver, p} {
		if err := db.SaveCheckin(ctx, user, trip, c, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []string{driver, p} {
		if _, err := db.DeleteAccount(ctx, user, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	var left int
	if err := db.pool.QueryRow(ctx, `SELECT COUNT(*) FROM trip_checkins WHERE trip_id = $1::uuid`, trip).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d locations left, %v", left, err)
	}
	d, err := db.BonusDriver(ctx, id)
	if err != nil || d.Active || !d.Deleted || d.Phone != "" || d.FirstName != "" || d.Balance.Pending != bonus.PointsPerPassenger {
		t.Fatalf("driver = %+v %v", d, err)
	}
	on := true
	if err := db.UpdateBonusDriver(ctx, id, bonus.DriverUpdate{Active: &on}); !errors.Is(err, bonus.ErrNotFound) {
		t.Fatalf("re-enabling an erased account = %v", err)
	}
	// The number is free for a new enrollment.
	enroll(t, db, phone)
}
