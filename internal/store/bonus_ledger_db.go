package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
)

// awardTripPoints gives an enrolled driver the points of a trip that has just completed: one
// row per passenger. For any other driver it does nothing. The caller holds the trip lock.
func awardTripPoints(ctx context.Context, tx pgx.Tx, tripID string, now time.Time) error {
	if err := linkBonusDrivers(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO bonus_awards (bonus_driver_id, trip_id, booking_id, passenger_id, points, same_device, created_at)
		SELECT DISTINCT ON (b.passenger_id) d.id, t.id, b.id, b.passenger_id, $2,
		       EXISTS (SELECT 1 FROM refresh_tokens mine JOIN refresh_tokens theirs ON theirs.device_id = mine.device_id
		               WHERE mine.user_id = t.driver_id AND theirs.user_id = b.passenger_id),
		       $3
		FROM trips t
		JOIN bonus_drivers d ON d.user_id = t.driver_id AND d.is_active
		JOIN bookings b ON b.trip_id = t.id AND b.status = 'completed'
		WHERE t.id = $1::uuid
		ORDER BY b.passenger_id, b.created_at
		ON CONFLICT (trip_id, passenger_id) DO NOTHING
	`, tripID, bonus.PointsPerPassenger, now); err != nil {
		return dbErr("award trip points", err)
	}
	return nil
}

const bonusAwardsSelect = `
	SELECT a.id::text, a.points, a.same_device, a.created_at, a.voided_at,
	       COALESCE(a.voided_by_name, ''), COALESCE(a.void_reason, ''), b.seats,
	       t.id::text, t.driver_id::text, t.departs_at, t.arrives_at, COALESCE(t.completed_at, a.created_at),
	       lf.id::text, lf.name_tk, lf.name_ru, lf.name_en, lt.id::text, lt.name_tk, lt.name_ru, lt.name_en,
	       u.id::text, u.first_name, u.last_name, COALESCE(u.photo_url, ''), COALESCE(u.phone, ''),
	       u.deleted_at IS NOT NULL,
	       (SELECT COUNT(*) FROM bookings ob JOIN trips ot ON ot.id = ob.trip_id
	         WHERE ob.passenger_id = u.id AND ob.status = 'completed' AND ot.driver_id <> t.driver_id)::int
	FROM bonus_awards a
	JOIN bookings b ON b.id = a.booking_id
	JOIN trips t ON t.id = a.trip_id
	JOIN locations lf ON lf.id = t.from_location_id
	JOIN locations lt ON lt.id = t.to_location_id
	JOIN users u ON u.id = a.passenger_id
	WHERE a.bonus_driver_id = $1::uuid
	ORDER BY t.departs_at DESC, a.id`

// trackKey names one participant of one trip.
type trackKey struct{ tripID, userID string }

// BonusAwards loads every award of a driver with the trip, the passenger and the locations of
// both. A driver has at most a few hundred, and the review rules need all of them at once.
func (db *AppDB) BonusAwards(ctx context.Context, driverID string) ([]bonus.Award, error) {
	tracks, err := db.bonusTracks(ctx, driverID)
	if err != nil {
		return nil, err
	}
	rows, err := db.pool.Query(ctx, bonusAwardsSelect, driverID)
	if err != nil {
		return nil, dbErr("bonus awards", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (bonus.Award, error) {
		return scanBonusAward(row, tracks)
	})
	if err != nil {
		return nil, dbErr("scan bonus awards", err)
	}
	return out, nil
}

func scanBonusAward(row pgx.CollectableRow, tracks map[trackKey]bonus.Track) (bonus.Award, error) {
	var a bonus.Award
	var v bonus.Void
	var voidedAt *time.Time
	var driverUserID string
	t, p := &a.Trip, &a.Passenger
	if err := row.Scan(&a.ID, &a.Points, &a.SameDevice, &a.CreatedAt, &voidedAt, &v.By, &v.Reason, &a.Seats,
		&t.ID, &driverUserID, &t.DepartsAt, &t.ArrivesAt, &t.CompletedAt,
		&t.From.ID, &t.From.NameTK, &t.From.NameRU, &t.From.NameEN, &t.To.ID, &t.To.NameTK, &t.To.NameRU, &t.To.NameEN,
		&p.ID, &p.FirstName, &p.LastName, &p.PhotoURL, &p.Phone, &p.Deleted, &p.OtherDrivers); err != nil {
		return bonus.Award{}, err
	}
	if voidedAt != nil {
		v.At = *voidedAt
		a.Void = &v
	}
	t.Driver = tracks[trackKey{t.ID, driverUserID}]
	p.Track = tracks[trackKey{t.ID, p.ID}]
	return a, nil
}

// bonusTracks loads the locations sent on a driver's awarded trips.
func (db *AppDB) bonusTracks(ctx context.Context, driverID string) (map[trackKey]bonus.Track, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT trip_id::text, user_id::text, stage, latitude, longitude, accuracy_m, is_mocked, recorded_at
		FROM trip_checkins
		WHERE trip_id IN (SELECT trip_id FROM bonus_awards WHERE bonus_driver_id = $1::uuid)
	`, driverID)
	if err != nil {
		return nil, dbErr("bonus locations", err)
	}
	defer rows.Close()
	out := map[trackKey]bonus.Track{}
	for rows.Next() {
		var k trackKey
		var stage string
		var c bonus.Checkin
		if err := rows.Scan(&k.tripID, &k.userID, &stage, &c.Latitude, &c.Longitude, &c.AccuracyM, &c.Mocked, &c.RecordedAt); err != nil {
			return nil, dbErr("scan bonus location", err)
		}
		c.Stage = bonus.Stage(stage)
		track := out[k]
		if c.Stage == bonus.StageStart {
			track.Start = &c
		} else {
			track.End = &c
		}
		out[k] = track
	}
	if err := rows.Err(); err != nil {
		return nil, dbErr("bonus location rows", err)
	}
	return out, nil
}

const bonusPayoutSelect = `SELECT id::text, points, amount, currency, paid_by_name, created_at FROM bonus_payouts`

func scanBonusPayout(row pgx.Row) (bonus.Payout, error) {
	var p bonus.Payout
	err := row.Scan(&p.ID, &p.Points, &p.Amount, &p.Currency, &p.PaidBy, &p.CreatedAt)
	return p, err
}

// BonusPayouts lists a driver's payouts, newest first.
func (db *AppDB) BonusPayouts(ctx context.Context, driverID string) ([]bonus.Payout, error) {
	rows, err := db.pool.Query(ctx, bonusPayoutSelect+` WHERE bonus_driver_id = $1::uuid ORDER BY created_at DESC, id`, driverID)
	if err != nil {
		return nil, dbErr("bonus payouts", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (bonus.Payout, error) { return scanBonusPayout(row) })
	if err != nil {
		return nil, dbErr("scan bonus payouts", err)
	}
	return out, nil
}

// lockBonusBalance locks an enrollment against other payouts and voids, and returns its
// balance. New points may still arrive; they only make the balance larger.
func lockBonusBalance(ctx context.Context, tx pgx.Tx, driverID string) (bonus.Balance, error) {
	var b bonus.Balance
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM bonus_drivers WHERE id = $1::uuid FOR NO KEY UPDATE`, driverID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidUUID(err) {
		return b, bonus.ErrNotFound
	}
	if err != nil {
		return b, dbErr("lock bonus driver", err)
	}
	// A separate statement, so it sees what the previous holder of the lock committed.
	if err := tx.QueryRow(ctx, `
		SELECT (SELECT COALESCE(SUM(points), 0) FROM bonus_awards WHERE bonus_driver_id = $1::uuid AND voided_at IS NULL)::int,
		       (SELECT COALESCE(SUM(points), 0) FROM bonus_payouts WHERE bonus_driver_id = $1::uuid)::int
	`, id).Scan(&b.Earned, &b.Paid); err != nil {
		return b, dbErr("bonus balance", err)
	}
	return b, nil
}

// PayBonus records a payout. repeated is true when the same request was recorded before; the
// first payout is returned then and nothing changes.
func (db *AppDB) PayBonus(ctx context.Context, in bonus.PayoutInput, now time.Time) (p bonus.Payout, repeated bool, err error) {
	err = db.inTx(ctx, "bonus payout", func(tx pgx.Tx) error {
		balance, err := lockBonusBalance(ctx, tx, in.DriverID)
		if err != nil {
			return err
		}
		p, err = scanBonusPayout(tx.QueryRow(ctx, bonusPayoutSelect+`
			WHERE request_id = $1::uuid AND bonus_driver_id = $2::uuid AND points = $3
		`, in.RequestID, in.DriverID, in.Points))
		if err == nil {
			repeated = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return dbErr("repeated payout", err)
		}
		if err := balance.CheckPayout(in.Points); err != nil {
			return err
		}
		p, err = scanBonusPayout(tx.QueryRow(ctx, `
			INSERT INTO bonus_payouts (bonus_driver_id, request_id, points, amount, currency, paid_by_name, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7)
			RETURNING id::text, points, amount, currency, paid_by_name, created_at
		`, in.DriverID, in.RequestID, in.Points, in.Points*bonus.ManatPerPoint, bonus.Currency, in.PaidBy, now))
		if isUnique(err) {
			return bonus.ErrRequestReused
		}
		if err != nil {
			return dbErr("insert payout", err)
		}
		return nil
	})
	return p, repeated, err
}

// VoidBonusAward takes the points of one award back and returns the driver's enrollment id.
// changed is false when they had been taken back before.
func (db *AppDB) VoidBonusAward(ctx context.Context, id, reason, by string, now time.Time) (driverID string, changed bool, err error) {
	err = db.inTx(ctx, "void bonus award", func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT bonus_driver_id::text FROM bonus_awards WHERE id = $1::uuid`, id).Scan(&driverID)
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUID(err) {
			return bonus.ErrNotFound
		}
		if err != nil {
			return dbErr("award driver", err)
		}
		balance, err := lockBonusBalance(ctx, tx, driverID)
		if err != nil {
			return err
		}
		var points int
		var voided bool
		if err := tx.QueryRow(ctx, `
			SELECT points, voided_at IS NOT NULL FROM bonus_awards WHERE id = $1::uuid
		`, id).Scan(&points, &voided); err != nil {
			return dbErr("read award", err)
		}
		if voided {
			return nil
		}
		if err := balance.CheckVoid(points); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE bonus_awards SET voided_at = $2, voided_by_name = $3, void_reason = $4 WHERE id = $1::uuid
		`, id, now, by, reason); err != nil {
			return dbErr("void award", err)
		}
		changed = true
		return nil
	})
	return driverID, changed, err
}
