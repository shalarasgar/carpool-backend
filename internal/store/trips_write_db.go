package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shalarasgar/carpool-backend/internal/ride"
)

// checkOverlap returns an OverlapError when the driver has another live trip whose
// schedule, widened by buffer, collides with [departs, arrives).
func checkOverlap(ctx context.Context, tx pgx.Tx, driverID, excludeTripID string, departs, arrives time.Time, buffer time.Duration) error {
	exclude := excludeTripID
	if exclude == "" {
		exclude = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, departs_at, arrives_at FROM trips
		WHERE driver_id = $1::uuid AND id <> $2::uuid
		  AND status IN ('active', 'full', 'in_progress')
		  AND departs_at < $3 AND arrives_at > $4
		ORDER BY departs_at
	`, driverID, exclude, arrives.Add(buffer), departs.Add(-buffer))
	if err != nil {
		return dbErr("overlap check", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var dep, arr time.Time
		if err := rows.Scan(&id, &dep, &arr); err != nil {
			return dbErr("scan overlap", err)
		}
		if ride.Overlaps(departs, arrives, dep, arr, buffer) {
			return &ride.OverlapError{TripID: id}
		}
	}
	return rows.Err()
}

func isExclusion(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23P01"
}

func checkLocations(ctx context.Context, tx pgx.Tx, stops []ride.Stop) error {
	ids := make([]string, len(stops))
	for i, s := range stops {
		ids[i] = s.LocationID
	}
	var n int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM locations l
		LEFT JOIN locations p ON p.id = l.parent_id
		WHERE l.id = ANY($1::uuid[]) AND l.is_active AND (p.id IS NULL OR p.is_active)
	`, ids).Scan(&n); err != nil {
		return dbErr("check locations", err)
	}
	if n != len(ids) {
		return ride.ErrLocationInactive
	}
	return nil
}

// CreateTrip publishes a trip. The driver's users row is locked first, so two concurrent
// requests of one driver run the overlap check one after the other. The exclusion
// constraint trips_driver_no_overlap backs the check up.
func (db *AppDB) CreateTrip(ctx context.Context, in ride.TripInput, buffer time.Duration) (string, error) {
	var id string
	err := db.inTx(ctx, "create trip", func(tx pgx.Tx) error {
		driver, err := lockProfile(ctx, tx, in.DriverID)
		if err != nil {
			return err
		}
		if !driver.Complete() {
			return ride.ErrProfileIncomplete
		}
		vehicle, err := ownedVehicle(ctx, tx, in.DriverID, in.VehicleID)
		if errors.Is(err, ride.ErrNotFound) {
			return &ride.FieldError{Field: "vehicle_id", Reason: "not_found"}
		}
		if err != nil {
			return err
		}
		if vehicle.PassengerSeats != nil && in.SeatsTotal > *vehicle.PassengerSeats {
			return &ride.FieldError{Field: "seats_total", Reason: "exceeds_vehicle"}
		}
		if err := checkLocations(ctx, tx, in.Stops); err != nil {
			return err
		}
		if err := checkOverlap(ctx, tx, in.DriverID, "", in.DepartsAt, in.ArrivesAt, buffer); err != nil {
			return err
		}
		first, last := in.Stops[0], in.Stops[len(in.Stops)-1]
		a := in.Amenities
		err = tx.QueryRow(ctx, `
			INSERT INTO trips (driver_id, vehicle_id, from_location_id, to_location_id, departs_at, arrives_at,
				seats_total, suggested_price, price_negotiable, note, conditions,
				air_conditioning, audio_system, music_policy, smoking_policy, pets_policy, luggage_size, child_seat, conversation)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, NULLIF($10, ''), NULLIF($11, ''),
				$12, $13, $14, $15, $16, $17, $18, $19)
			RETURNING id::text
		`, in.DriverID, in.VehicleID, first.LocationID, last.LocationID, in.DepartsAt, in.ArrivesAt,
			in.SeatsTotal, in.Price, in.PriceNegotiable, in.Description, in.Conditions,
			a.AirConditioning, a.AudioSystem, a.MusicPolicy, a.SmokingPolicy, a.PetsPolicy, a.LuggageSize, a.ChildSeat, a.Conversation,
		).Scan(&id)
		if isExclusion(err) {
			return &ride.OverlapError{}
		}
		if err != nil {
			return dbErr("insert trip", err)
		}
		for _, s := range in.Stops {
			if _, err := tx.Exec(ctx, `
				INSERT INTO trip_stops (trip_id, location_id, stop_order, meeting_point, planned_at, stop_type)
				VALUES ($1::uuid, $2::uuid, $3, NULLIF($4, ''), $5, $6)
			`, id, s.LocationID, s.Order, s.MeetingPoint, optTime(s.PlannedAt), string(s.Type)); err != nil {
				return dbErr("insert stop", err)
			}
		}
		return nil
	})
	return id, err
}

// UpdateTrip applies a driver's patch. Seats cannot drop below the approved load of any
// segment; the schedule can only move while no pending or approved booking exists.
func (db *AppDB) UpdateTrip(ctx context.Context, driverID, tripID string, p ride.TripPatch, now time.Time, buffer time.Duration) error {
	return db.inTx(ctx, "update trip", func(tx pgx.Tx) error {
		if _, err := lockProfile(ctx, tx, driverID); err != nil {
			return err
		}
		t, err := lockTrip(ctx, tx, tripID)
		if err != nil {
			return err
		}
		if err := editableBy(t, driverID, now); err != nil {
			return err
		}
		vehicleID, seats, err := patchedSeats(ctx, tx, t, p)
		if err != nil {
			return err
		}
		departs, arrives := t.DepartsAt, t.ArrivesAt
		if p.ScheduleChange() {
			departs, arrives = *p.DepartsAt, *p.ArrivesAt
			if err := reschedule(ctx, tx, t, departs, arrives, now, buffer); err != nil {
				return err
			}
		}
		if err := writeTripPatch(ctx, tx, tripID, p, vehicleID, seats, departs, arrives); err != nil {
			return err
		}
		if err := setMeetingPoints(ctx, tx, tripID, p.MeetingPoints); err != nil {
			return err
		}
		t.SeatsTotal = seats
		if err := refreshTripStatus(ctx, tx, t, t.Occupants); err != nil {
			return err
		}
		return notifyPassengers(ctx, tx, tripID, ride.NoteTripUpdated, driverID,
			fmt.Sprintf("trip_updated:%s:%d", tripID, now.UnixNano()), []ride.BookingStatus{ride.BookingApproved})
	})
}

// editableBy refuses a trip that is not the driver's, no longer bookable, or already started.
func editableBy(t lockedTrip, driverID string, now time.Time) error {
	if t.DriverID != driverID {
		return ride.ErrForbidden
	}
	if !t.Status.Bookable() {
		return ride.ErrTripNotActive
	}
	if !t.DepartsAt.After(now) {
		return ride.ErrTripStarted
	}
	return nil
}

// patchedSeats returns the vehicle and seat count after the patch: the vehicle must be the
// driver's and hold the seats, and the seats must cover the approved load of every segment.
func patchedSeats(ctx context.Context, tx pgx.Tx, t lockedTrip, p ride.TripPatch) (string, int, error) {
	vehicleID := t.VehicleID
	if p.VehicleID != nil {
		vehicleID = *p.VehicleID
	}
	seats := t.SeatsTotal
	if p.SeatsTotal != nil {
		seats = *p.SeatsTotal
	}
	if vehicleID != "" {
		v, err := ownedVehicle(ctx, tx, t.DriverID, vehicleID)
		if errors.Is(err, ride.ErrNotFound) {
			return "", 0, &ride.FieldError{Field: "vehicle_id", Reason: "not_found"}
		}
		if err != nil {
			return "", 0, err
		}
		if v.PassengerSeats != nil && seats > *v.PassengerSeats {
			return "", 0, &ride.FieldError{Field: "seats_total", Reason: "exceeds_vehicle"}
		}
	}
	if seats < ride.MaxLoad(t.Occupants, len(t.Stops)) {
		return "", 0, ride.ErrSeatsBelowBooked
	}
	return vehicleID, seats, nil
}

// reschedule moves the trip to departs–arrives: only without pending or approved bookings,
// only to a valid future schedule that does not overlap the driver's other trips.
func reschedule(ctx context.Context, tx pgx.Tx, t lockedTrip, departs, arrives, now time.Time, buffer time.Duration) error {
	var active int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM bookings WHERE trip_id = $1::uuid AND status IN ('pending', 'approved')
	`, t.ID).Scan(&active); err != nil {
		return dbErr("active bookings", err)
	}
	if active > 0 {
		return ride.ErrTripHasBookings
	}
	if err := ride.ValidateSchedule(departs, arrives, now); err != nil {
		return err
	}
	if err := checkOverlap(ctx, tx, t.DriverID, t.ID, departs, arrives, buffer); err != nil {
		return err
	}
	return shiftStops(ctx, tx, t, departs, arrives)
}

// writeTripPatch updates the trip row. Fields the patch leaves out keep their values.
func writeTripPatch(ctx context.Context, tx pgx.Tx, tripID string, p ride.TripPatch, vehicleID string, seats int,
	departs, arrives time.Time) error {
	amen := p.Amenities
	if amen == nil {
		amen = &ride.Amenities{}
	}
	_, err := tx.Exec(ctx, `
		UPDATE trips SET
			vehicle_id = $2::uuid, seats_total = $3, departs_at = $4, arrives_at = $5,
			suggested_price = CASE WHEN $6 THEN NULL WHEN $7::float8 IS NULL THEN suggested_price ELSE $7 END,
			price_negotiable = COALESCE($8, price_negotiable),
			note = CASE WHEN $9::text IS NULL THEN note ELSE NULLIF($9, '') END,
			conditions = CASE WHEN $10::text IS NULL THEN conditions ELSE NULLIF($10, '') END,
			air_conditioning = COALESCE(NULLIF($11, ''), air_conditioning),
			audio_system = COALESCE(NULLIF($12, ''), audio_system),
			music_policy = COALESCE(NULLIF($13, ''), music_policy),
			smoking_policy = COALESCE(NULLIF($14, ''), smoking_policy),
			pets_policy = COALESCE(NULLIF($15, ''), pets_policy),
			luggage_size = COALESCE(NULLIF($16, ''), luggage_size),
			child_seat = COALESCE(NULLIF($17, ''), child_seat),
			conversation = COALESCE(NULLIF($18, ''), conversation)
		WHERE id = $1::uuid
	`, tripID, nullString(vehicleID), seats, departs, arrives, p.ClearPrice, p.Price, p.PriceNegotiable,
		p.Description, p.Conditions, amen.AirConditioning, amen.AudioSystem, amen.MusicPolicy,
		amen.SmokingPolicy, amen.PetsPolicy, amen.LuggageSize, amen.ChildSeat, amen.Conversation)
	if isExclusion(err) {
		return &ride.OverlapError{}
	}
	if err != nil {
		return dbErr("update trip", err)
	}
	return nil
}

// setMeetingPoints replaces the meeting points of the given stop orders.
func setMeetingPoints(ctx context.Context, tx pgx.Tx, tripID string, points map[int]string) error {
	for order, mp := range points {
		tag, err := tx.Exec(ctx, `
			UPDATE trip_stops SET meeting_point = NULLIF($3, '') WHERE trip_id = $1::uuid AND stop_order = $2
		`, tripID, order, mp)
		if err != nil {
			return dbErr("update meeting point", err)
		}
		if tag.RowsAffected() == 0 {
			return &ride.FieldError{Field: "meeting_points", Reason: "unknown_stop"}
		}
	}
	return nil
}

// shiftStops moves every stop's planned time with the trip. An intermediate time that
// would fall outside the new schedule is cleared rather than guessed.
func shiftStops(ctx context.Context, tx pgx.Tx, t lockedTrip, departs, arrives time.Time) error {
	delta := departs.Sub(t.DepartsAt)
	last := len(t.Stops) - 1
	for _, s := range t.Stops {
		var planned *time.Time
		switch {
		case s.Order == 0:
			planned = &departs
		case s.Order == last:
			planned = &arrives
		case s.PlannedAt != nil:
			moved := s.PlannedAt.Add(delta)
			if moved.After(departs) && moved.Before(arrives) {
				planned = &moved
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE trip_stops SET planned_at = $3 WHERE trip_id = $1::uuid AND stop_order = $2
		`, t.ID, s.Order, optTime(planned)); err != nil {
			return dbErr("shift stop", err)
		}
	}
	return nil
}

// CancelTrip cancels a trip that has not departed and every pending or approved booking on
// it, in one transaction. A repeated cancel is a no-op.
func (db *AppDB) CancelTrip(ctx context.Context, driverID, tripID string, now time.Time) error {
	return db.inTx(ctx, "cancel trip", func(tx pgx.Tx) error {
		t, err := lockTrip(ctx, tx, tripID)
		if err != nil {
			return err
		}
		if t.DriverID != driverID {
			return ride.ErrForbidden
		}
		return cancelLockedTrip(ctx, tx, t, now)
	})
}

// cancelLockedTrip cancels t and its open bookings for its driver. The caller holds the
// trip lock.
func cancelLockedTrip(ctx context.Context, tx pgx.Tx, t lockedTrip, now time.Time) error {
	if t.Status == ride.TripCancelled {
		return nil
	}
	if t.Status == ride.TripInProgress || (t.Status.Bookable() && !t.DepartsAt.After(now)) {
		return ride.ErrTripStarted
	}
	if !ride.CanTransitionTrip(t.Status, ride.TripCancelled) {
		return ride.ErrTripNotActive
	}
	if _, err := tx.Exec(ctx, `
		UPDATE trips SET status = 'cancelled', cancelled_at = $2 WHERE id = $1::uuid
	`, t.ID, now); err != nil {
		return dbErr("cancel trip", err)
	}
	// Notify before the bookings change status, so the passenger set is still visible.
	if err := notifyPassengers(ctx, tx, t.ID, ride.NoteTripCancelled, t.DriverID,
		"trip_cancelled:"+t.ID, []ride.BookingStatus{ride.BookingPending, ride.BookingApproved}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE bookings SET status = 'cancelled_by_driver', cancelled_at = $2
		WHERE trip_id = $1::uuid AND status IN ('pending', 'approved')
	`, t.ID, now); err != nil {
		return dbErr("cancel trip bookings", err)
	}
	return nil
}

// CompleteTrip lets the driver close a trip after departure. A repeated call is a no-op.
func (db *AppDB) CompleteTrip(ctx context.Context, driverID, tripID string, now time.Time) error {
	return db.inTx(ctx, "complete trip", func(tx pgx.Tx) error {
		t, err := lockTrip(ctx, tx, tripID)
		if err != nil {
			return err
		}
		if t.DriverID != driverID {
			return ride.ErrForbidden
		}
		if t.Status == ride.TripCompleted {
			return nil
		}
		if !t.Status.Live() {
			return ride.ErrTripNotActive
		}
		if t.DepartsAt.After(now) {
			return ride.ErrTripNotStarted
		}
		return finishTrip(ctx, tx, tripID, ride.TripCompleted, now)
	})
}

// finishTrip moves a departed trip to completed or expired. Approved bookings complete and
// pending ones expire. A driver of the points programme gets the points here, so both ways a
// trip ends (by the driver, by the lifecycle job) pay the same. The caller holds the trip lock.
func finishTrip(ctx context.Context, tx pgx.Tx, tripID string, status ride.TripStatus, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		UPDATE trips SET status = $2::trip_status, completed_at = $3 WHERE id = $1::uuid
	`, tripID, status, now); err != nil {
		return dbErr("finish trip", err)
	}
	if err := expirePending(ctx, tx, tripID, now); err != nil {
		return err
	}
	if err := notifyPassengers(ctx, tx, tripID, ride.NoteTripCompleted, "",
		"trip_completed:"+tripID, []ride.BookingStatus{ride.BookingApproved}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE bookings SET status = 'completed', completed_at = $2 WHERE trip_id = $1::uuid AND status = 'approved'
	`, tripID, now); err != nil {
		return dbErr("complete bookings", err)
	}
	if err := awardTripPoints(ctx, tx, tripID, now); err != nil {
		return err
	}
	var driverID string
	if err := tx.QueryRow(ctx, `SELECT driver_id::text FROM trips WHERE id = $1::uuid`, tripID).Scan(&driverID); err != nil {
		return dbErr("trip driver", err)
	}
	return insertEvents(ctx, tx, []ride.Event{{
		UserID: driverID, Type: ride.NoteTripCompleted, TripID: tripID, DedupeKey: "trip_completed:" + tripID,
	}})
}

func expirePending(ctx context.Context, tx pgx.Tx, tripID string, now time.Time) error {
	rows, err := tx.Query(ctx, `
		UPDATE bookings SET status = 'expired', decided_at = $2
		WHERE trip_id = $1::uuid AND status = 'pending'
		RETURNING id::text, passenger_id::text
	`, tripID, now)
	if err != nil {
		return dbErr("expire pending", err)
	}
	var events []ride.Event
	for rows.Next() {
		var id, passenger string
		if err := rows.Scan(&id, &passenger); err != nil {
			rows.Close()
			return dbErr("scan expired", err)
		}
		events = append(events, ride.Event{
			UserID: passenger, Type: ride.NoteBookingExpired, TripID: tripID, BookingID: id, DedupeKey: "booking_expired:" + id,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return dbErr("expired rows", err)
	}
	return insertEvents(ctx, tx, events)
}
