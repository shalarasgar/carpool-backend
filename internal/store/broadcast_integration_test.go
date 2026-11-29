package store

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/broadcast"
	"github.com/shalarasgar/carpool-backend/internal/ride"
	"github.com/shalarasgar/carpool-backend/internal/testdb"
)

func newsDraft(a broadcast.Audience) broadcast.Draft {
	if a.CapHours == 0 {
		a.CapHours = broadcast.DefaultCapHours
	}
	return broadcast.Draft{
		Texts:    broadcast.Texts{TitleTK: "Täzelik", BodyTK: "Täze ugurlar", TitleRU: "Новость", BodyRU: "Новые маршруты"},
		Audience: a,
		Target:   broadcast.TargetInbox,
	}
}

// launchNow stores a broadcast and schedules it for now.
func launchNow(t *testing.T, db *AppDB, d broadcast.Draft, now time.Time) broadcast.Broadcast {
	t.Helper()
	ctx := context.Background()
	if err := d.Normalize(); err != nil {
		t.Fatal(err)
	}
	b, err := db.CreateBroadcast(ctx, broadcast.Broadcast{Draft: d, Status: broadcast.StatusDraft, CreatedByName: "test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, b, err = db.ChangeBroadcast(ctx, b.ID, func(b broadcast.Broadcast) (broadcast.Broadcast, error) {
		return b.Launch(now, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// runDue runs every due broadcast, including any left over by earlier test runs, and
// returns the runs by broadcast id.
func runDue(t *testing.T, db *AppDB, now time.Time) map[string]broadcast.Run {
	t.Helper()
	out := map[string]broadcast.Run{}
	for range 100 {
		run, found, err := db.RunDueBroadcast(context.Background(), now, func(b broadcast.Broadcast) broadcast.Step {
			return broadcast.Decide(b, now, time.UTC)
		})
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			return out
		}
		out[run.BroadcastID] = run
	}
	t.Fatal("due broadcasts never ran out")
	return nil
}

// broadcastDB is the test database, held by this test alone among the broadcast tests,
// with the broadcasts earlier runs left due already sent, so they reach no user made here.
func broadcastDB(t *testing.T) *AppDB {
	t.Helper()
	db := integrationDB(t)
	testdb.LockBroadcasts(t, db.pool)
	runDue(t, db, time.Now())
	return db
}

func setToken(t *testing.T, db *AppDB, userID string, at time.Time) {
	t.Helper()
	if err := db.SavePushToken(context.Background(), userID, fmt.Sprintf("tok-%d", rand.Int64()), "android", at); err != nil {
		t.Fatal(err)
	}
}

func TestBroadcastSegmentsCapAndInbox(t *testing.T) {
	db := broadcastDB(t)
	ctx := context.Background()
	now := time.Now()

	driver, _ := mkUser(t, db, "Driver")
	quietDriver, _ := mkUser(t, db, "Quiet")
	passenger, _ := mkUser(t, db, "Pasha")
	newbie, _ := mkUser(t, db, "Newbie")
	sleeper, _ := mkUser(t, db, "Sleeper")
	awake, _ := mkUser(t, db, "Awake")

	// Ashgabat → Tejen → Mary. The passenger rides Tejen → Mary; Tejen is in Ahal.
	trip := mkTrip(t, db, driver, tripOpts{})
	mustBook(t, db, trip, passenger, 1, 2, 1)
	mkTrip(t, db, quietDriver, tripOpts{departs: now.Add(96 * time.Hour).Truncate(time.Minute)})
	off := false
	if _, err := db.UpdateProfile(ctx, quietDriver, ride.ProfilePatch{NewsPush: &off}); err != nil {
		t.Fatal(err)
	}
	ru := "ru"
	if _, err := db.UpdateProfile(ctx, passenger, ride.ProfilePatch{Locale: &ru}); err != nil {
		t.Fatal(err)
	}
	// Bookings and trips land in the passenger's and driver's inbox too; only news counts here.
	setToken(t, db, sleeper, now.Add(-10*24*time.Hour))
	setToken(t, db, awake, now.Add(-time.Hour))
	setToken(t, db, passenger, now)

	got := func(user string) int { return countNotes(t, db, user, "news") }

	// Passengers: the passenger only.
	pass := newsDraft(broadcast.Audience{Segment: broadcast.SegmentPassengers})
	pass.Target, pass.TargetFromID, pass.TargetToID = broadcast.TargetSearch, tejen, mary
	b1 := launchNow(t, db, pass, now)
	runs := runDue(t, db, now.Add(time.Second))
	if r := runs[b1.ID]; r.Status != broadcast.RunSent || r.Recipients < 1 {
		t.Fatalf("passengers run = %+v", r)
	}
	if got(passenger) != 1 || got(driver) != 0 || got(newbie) != 0 {
		t.Fatalf("passengers: passenger %d driver %d newbie %d", got(passenger), got(driver), got(newbie))
	}
	b1, _ = db.Broadcast(ctx, b1.ID)
	if b1.Status != broadcast.StatusFinished || b1.NextRunAt != nil || b1.LastRun == nil {
		t.Fatalf("one-off after its run: %+v", b1)
	}
	if again := runDue(t, db, now.Add(2*time.Second)); again[b1.ID].ID != "" {
		t.Fatal("a finished broadcast ran again")
	}

	// The inbox shows the news in the user's language with its search route.
	list, _, err := db.Notifications(ctx, passenger, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	var news *ride.Notification
	for i := range list {
		if list[i].Type == ride.NoteNews {
			news = &list[i]
		}
	}
	if news == nil || news.Title != "Новость" || news.Body != "Новые маршруты" || news.Target != "search" ||
		news.From == nil || news.From.ID != tejen || news.To == nil || news.To.ID != mary {
		t.Fatalf("inbox news = %+v", news)
	}

	// The push job carries the same text and the run, and delivery is counted.
	jobs, err := db.ClaimPushes(ctx, time.Now(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var job *ride.PushJob
	for i := range jobs {
		if jobs[i].NotificationID == news.ID {
			job = &jobs[i]
		}
	}
	if job == nil || job.Title != "Новость" || job.BroadcastRunID != b1.LastRun.ID || len(job.Tokens) != 1 {
		t.Fatalf("push job = %+v", job)
	}
	if err := db.AddBroadcastDelivered(ctx, map[string]int{job.BroadcastRunID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkNotificationsRead(ctx, passenger, []string{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	history, _, err := db.BroadcastRuns(ctx, b1.ID, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].Delivered != 1 || history[0].Viewed != 1 {
		t.Fatalf("run history = %+v", history)
	}

	// City Ahal (a welayat): the passenger picked up in Tejen but is capped; the driver
	// drove Ashgabat → Mary and never started or ended in Ahal.
	size, err := db.AudienceSize(ctx, broadcast.Audience{Segment: broadcast.SegmentCity, LocationID: ahal}, now)
	if err != nil {
		t.Fatal(err)
	}
	if size.Limited < 1 {
		t.Fatalf("the capped passenger is not counted as limited: %+v", size)
	}
	launchNow(t, db, newsDraft(broadcast.Audience{Segment: broadcast.SegmentCity, LocationID: ahal}), now)
	runDue(t, db, now.Add(time.Second))
	if got(passenger) != 1 || got(driver) != 0 {
		t.Fatalf("city: passenger %d (capped), driver %d", got(passenger), got(driver))
	}

	// Drivers: the driver, not the one who turned news off.
	launchNow(t, db, newsDraft(broadcast.Audience{Segment: broadcast.SegmentDrivers}), now)
	runDue(t, db, now.Add(time.Second))
	if got(driver) != 1 || got(quietDriver) != 0 {
		t.Fatalf("drivers: driver %d, opted out %d", got(driver), got(quietDriver))
	}

	// Inactive for a week: the one whose app last started ten days ago.
	launchNow(t, db, newsDraft(broadcast.Audience{Segment: broadcast.SegmentInactive, InactiveDays: 7}), now)
	runDue(t, db, now.Add(time.Second))
	if got(sleeper) != 1 || got(awake) != 0 {
		t.Fatalf("inactive: sleeper %d awake %d", got(sleeper), got(awake))
	}

	// Never travelled: the newbie and the awake user, not the driver.
	launchNow(t, db, newsDraft(broadcast.Audience{Segment: broadcast.SegmentNeverTravelled}), now)
	runDue(t, db, now.Add(time.Second))
	if got(newbie) != 1 || got(awake) != 1 || got(driver) != 1 {
		t.Fatalf("never travelled: newbie %d driver %d", got(newbie), got(driver))
	}

	// Without a cap the same people get news again at once.
	noCap := newsDraft(broadcast.Audience{Segment: broadcast.SegmentDrivers})
	noCap.Audience.CapHours = 0
	launchNow(t, db, noCap, now)
	runDue(t, db, now.Add(time.Second))
	if got(driver) != 2 {
		t.Fatalf("no cap: driver got %d news, want 2", got(driver))
	}

	// A test send reaches even an opted-out user and does not count for the cap.
	b, err := db.CreateBroadcast(ctx, broadcast.Broadcast{Draft: newsDraft(broadcast.Audience{Segment: broadcast.SegmentAll}),
		Status: broadcast.StatusDraft, CreatedByName: "test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SendTestBroadcast(ctx, b.ID, quietDriver, "Tester", now); err != nil {
		t.Fatal(err)
	}
	if got(quietDriver) != 1 {
		t.Fatal("test send did not reach the opted-out user")
	}
	runs2, _, _ := db.BroadcastRuns(ctx, b.ID, 1, 20)
	if len(runs2) != 1 || runs2[0].Status != broadcast.RunTest || runs2[0].TestedBy != "Tester" {
		t.Fatalf("test run = %+v", runs2)
	}
	if b, _ = db.Broadcast(ctx, b.ID); b.LastRun != nil {
		t.Fatal("a test run shows as the last run")
	}
	// Deleting the draft removes its test run and the inbox row.
	if _, err := db.DeleteBroadcast(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got(quietDriver) != 0 {
		t.Fatal("deleting the draft left its test news in the inbox")
	}
	if _, err := db.DeleteBroadcast(ctx, b1.ID); !errors.Is(err, broadcast.ErrState) {
		t.Fatalf("deleting a finished broadcast: %v", err)
	}
}

func TestBroadcastWeeklyLateRunIsSkipped(t *testing.T) {
	db := broadcastDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	user, _ := mkUser(t, db, "Weekly")
	setToken(t, db, user, now)

	d := newsDraft(broadcast.Audience{Segment: broadcast.SegmentInactive, InactiveDays: 365})
	d.Schedule = broadcast.Schedule{Days: broadcast.AllWeekdays, TimeOfDay: 0}
	d.SendLate = false
	b := launchNow(t, db, d, now)
	// The server was down: the run is three hours overdue.
	if _, err := db.pool.Exec(ctx, `UPDATE broadcasts SET next_run_at = $2 WHERE id = $1::uuid`,
		b.ID, now.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	run := runDue(t, db, now)[b.ID]
	if run.Status != broadcast.RunSkipped || run.Recipients != 0 {
		t.Fatalf("late run = %+v", run)
	}
	b, _ = db.Broadcast(ctx, b.ID)
	if b.Status != broadcast.StatusScheduled || b.NextRunAt == nil || !b.NextRunAt.After(now) {
		t.Fatalf("after a skipped run: %+v", b)
	}
	if _, _, err := db.ChangeBroadcast(ctx, b.ID, func(b broadcast.Broadcast) (broadcast.Broadcast, error) {
		return b.Cancel()
	}); err != nil {
		t.Fatal(err)
	}

	// An unknown place is reported on its field.
	bad := newsDraft(broadcast.Audience{Segment: broadcast.SegmentCity, LocationID: "00000000-0000-4000-8000-000000000000"})
	_, err := db.CreateBroadcast(ctx, broadcast.Broadcast{Draft: bad, Status: broadcast.StatusDraft, CreatedByName: "t"}, "")
	var fe *broadcast.FieldError
	if !errors.As(err, &fe) || fe.Field != "location_id" {
		t.Fatalf("unknown location: %v", err)
	}
}
