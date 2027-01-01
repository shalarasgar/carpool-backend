package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
	"github.com/shalarasgar/carpool-backend/internal/ride"
)

// enrolledBookings joins the bookings b of enrolled drivers' trips t with pickup_at, when the
// passenger gets in, and started, whether the driver has already begun the trip. A stop without a
// planned time is expected in proportion to its place on the route. The driver's start counts only
// for those who get in at the first stop.
const enrolledBookings = `
	FROM bookings b
	JOIN trips t ON t.id = b.trip_id
	JOIN bonus_drivers d ON d.user_id = t.driver_id AND d.is_active
	JOIN trip_stops ps ON ps.trip_id = t.id AND ps.stop_order = b.pickup_order
	CROSS JOIN LATERAL (
		SELECT COALESCE(ps.planned_at, t.departs_at + (t.arrives_at - t.departs_at) *
		           (b.pickup_order::float8 / (SELECT GREATEST(MAX(x.stop_order), 1) FROM trip_stops x WHERE x.trip_id = t.id))
		       ) AS pickup_at,
		       b.pickup_order = 0 AND EXISTS (
		           SELECT 1 FROM trip_checkins c WHERE c.trip_id = t.id AND c.user_id = t.driver_id AND c.stage = 'start'
		       ) AS started
	) p`

// notifyStarted tells passengers of enrolled drivers that their trip has started: once the driver
// says so, or at the time they get in. Each passenger hears it once per trip.
func notifyStarted(ctx context.Context, tx pgx.Tx, now time.Time) error {
	rows, err := tx.Query(ctx, `
		SELECT b.id::text, b.passenger_id::text, t.id::text`+enrolledBookings+`
		WHERE b.status = 'approved' AND t.status IN ('active', 'full', 'in_progress')
		  AND (p.started OR p.pickup_at <= $1)
		  AND NOT EXISTS (
			SELECT 1 FROM notifications n
			WHERE n.user_id = b.passenger_id AND n.dedupe_key = 'trip_started:' || t.id::text)
	`, now)
	if err != nil {
		return dbErr("started trips", err)
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ride.Event, error) {
		e := ride.Event{Type: ride.NoteTripStarted}
		err := row.Scan(&e.BookingID, &e.UserID, &e.TripID)
		e.DedupeKey = "trip_started:" + e.TripID
		return e, err
	})
	if err != nil {
		return dbErr("scan started trips", err)
	}
	return insertEvents(ctx, tx, events)
}

// PassengerTrips lists the accepted bookings of userID on enrolled drivers' trips that arrive after
// the given time, and which of their locations were sent.
func (db *AppDB) PassengerTrips(ctx context.Context, userID string, arriveAfter time.Time) ([]bonus.PassengerTrip, error) {
	if err := linkBonusDrivers(ctx, db.pool); err != nil {
		return nil, err
	}
	rows, err := db.pool.Query(ctx, `
		SELECT t.id::text, p.pickup_at, p.started, t.status = 'completed',
		       EXISTS (SELECT 1 FROM trip_checkins c WHERE c.trip_id = t.id AND c.user_id = b.passenger_id AND c.stage = 'start'),
		       EXISTS (SELECT 1 FROM trip_checkins c WHERE c.trip_id = t.id AND c.user_id = b.passenger_id AND c.stage = 'end')
		`+enrolledBookings+`
		WHERE b.passenger_id = $1::uuid AND t.arrives_at > $2
		  AND ((b.status = 'approved' AND t.status IN ('active', 'full', 'in_progress'))
		       OR (b.status = 'completed' AND t.status = 'completed'))
		ORDER BY t.departs_at, t.id
	`, userID, arriveAfter)
	if err != nil {
		return nil, dbErr("passenger trips", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (bonus.PassengerTrip, error) {
		var t bonus.PassengerTrip
		err := row.Scan(&t.TripID, &t.PickupAt, &t.Started, &t.Completed, &t.StartDone, &t.EndDone)
		return t, err
	})
	if err != nil {
		return nil, dbErr("scan passenger trips", err)
	}
	return out, nil
}
