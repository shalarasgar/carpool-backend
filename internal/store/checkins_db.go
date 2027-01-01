package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
)

// checkinTripSelect finds a trip that asks its participants for a location: its driver is in
// the points programme, and the viewer drives it or has an accepted booking on it.
const checkinTripSelect = `
	SELECT t.departs_at, t.arrives_at
	FROM trips t
	JOIN bonus_drivers d ON d.user_id = t.driver_id AND d.is_active
	WHERE t.id = $1::uuid AND t.status IN ('active', 'full', 'in_progress', 'completed')
	  AND (t.driver_id = $2::uuid
	       OR EXISTS (SELECT 1 FROM bookings b WHERE b.trip_id = t.id AND b.passenger_id = $2::uuid
	                  AND b.status IN ('approved', 'completed')))`

// CheckinState tells whether the trip asks userID for locations, and which arrived.
func (db *AppDB) CheckinState(ctx context.Context, userID, tripID string) (bonus.CheckinState, error) {
	if err := linkBonusDrivers(ctx, db.pool); err != nil {
		return bonus.CheckinState{}, err
	}
	s := bonus.CheckinState{Required: true}
	err := db.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM trip_checkins c WHERE c.trip_id = $1::uuid AND c.user_id = $2::uuid AND c.stage = 'start'),
		       EXISTS (SELECT 1 FROM trip_checkins c WHERE c.trip_id = $1::uuid AND c.user_id = $2::uuid AND c.stage = 'end')
		FROM (`+checkinTripSelect+`) asked
	`, tripID, userID).Scan(&s.StartDone, &s.EndDone)
	if errors.Is(err, pgx.ErrNoRows) {
		return bonus.CheckinState{}, nil
	}
	if err != nil {
		return bonus.CheckinState{}, dbErr("checkin state", err)
	}
	return s, nil
}

// SaveCheckin keeps the first location a participant sends for a stage; a repeat changes
// nothing. A trip that does not ask for locations refuses them, so none are kept needlessly. The
// driver's start tells the passengers that the trip began; a location that arrives after the trip
// may confirm its points.
func (db *AppDB) SaveCheckin(ctx context.Context, userID, tripID string, c bonus.Checkin, now time.Time) error {
	if err := linkBonusDrivers(ctx, db.pool); err != nil {
		return err
	}
	return db.inTx(ctx, "save checkin", func(tx pgx.Tx) error {
		if err := insertCheckin(ctx, tx, userID, tripID, c, now); err != nil {
			return err
		}
		if err := notifyStarted(ctx, tx, now); err != nil {
			return err
		}
		return confirmTripAwards(ctx, tx, tripID, now)
	})
}

// insertCheckin checks and keeps one location. It locks the trip, like its completion does, so two
// locations that arrive together are reviewed one after the other.
func insertCheckin(ctx context.Context, tx pgx.Tx, userID, tripID string, c bonus.Checkin, now time.Time) error {
	var departs, arrives time.Time
	err := tx.QueryRow(ctx, checkinTripSelect+` FOR NO KEY UPDATE OF t`, tripID, userID).Scan(&departs, &arrives)
	if errors.Is(err, pgx.ErrNoRows) {
		return bonus.ErrCheckinClosed
	}
	if err != nil {
		return dbErr("checkin trip", err)
	}
	if err := c.CheckTime(departs, arrives, now); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO trip_checkins (trip_id, user_id, stage, latitude, longitude, accuracy_m, is_mocked, recorded_at, received_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (trip_id, user_id, stage) DO NOTHING
	`, tripID, userID, string(c.Stage), c.Latitude, c.Longitude, c.AccuracyM, c.Mocked, c.RecordedAt, now); err != nil {
		return dbErr("save checkin", err)
	}
	return nil
}

// DeleteCheckins erases locations received before the given time.
func (db *AppDB) DeleteCheckins(ctx context.Context, before time.Time) error {
	if _, err := db.pool.Exec(ctx, `DELETE FROM trip_checkins WHERE received_at < $1`, before); err != nil {
		return dbErr("delete old checkins", err)
	}
	return nil
}
