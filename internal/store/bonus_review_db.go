package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
)

// confirmTripAwards confirms the waiting points of a trip that the locations of both speak for.
// It runs when the trip completes and after every later location; the caller holds the trip lock,
// so the last location to arrive always sees the others.
func confirmTripAwards(ctx context.Context, tx pgx.Tx, tripID string, now time.Time) error {
	awards, err := bonusAwards(ctx, tx, awardsOfTrip, tripID)
	if err != nil {
		return err
	}
	for _, a := range awards {
		if a.Status() != bonus.StatusPending || !a.ConfirmsItself() {
			continue
		}
		if err := confirmAward(ctx, tx, a.ID, "", now); err != nil {
			return err
		}
	}
	return nil
}

// confirmAward counts waiting points. by is empty when no staff member decided it.
func confirmAward(ctx context.Context, tx pgx.Tx, id, by string, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		UPDATE bonus_awards SET confirmed_at = $2, confirmed_by_name = $3
		WHERE id = $1::uuid AND confirmed_at IS NULL AND voided_at IS NULL
	`, id, now, by); err != nil {
		return dbErr("confirm award", err)
	}
	return nil
}

// lockedAward is an award read under its own lock, with its driver's balance.
type lockedAward struct {
	driverID  string
	points    int
	confirmed bool
	voided    bool
	balance   bonus.Balance
}

// lockBonusAward locks an award and then the enrollment it belongs to. In this order the balance
// already holds the points when the award reads as confirmed.
func lockBonusAward(ctx context.Context, tx pgx.Tx, id string) (lockedAward, error) {
	var a lockedAward
	err := tx.QueryRow(ctx, `
		SELECT bonus_driver_id::text, points, confirmed_at IS NOT NULL, voided_at IS NOT NULL
		FROM bonus_awards WHERE id = $1::uuid FOR UPDATE
	`, id).Scan(&a.driverID, &a.points, &a.confirmed, &a.voided)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidUUID(err) {
		return a, bonus.ErrNotFound
	}
	if err != nil {
		return a, dbErr("lock award", err)
	}
	a.balance, err = lockBonusBalance(ctx, tx, a.driverID)
	return a, err
}

// ConfirmBonusAward counts the points of an award that waited for a review and returns the
// driver's enrollment id. changed is false when they counted already.
func (db *AppDB) ConfirmBonusAward(ctx context.Context, id, by string, now time.Time) (driverID string, changed bool, err error) {
	err = db.inTx(ctx, "confirm bonus award", func(tx pgx.Tx) error {
		a, err := lockBonusAward(ctx, tx, id)
		if err != nil {
			return err
		}
		driverID = a.driverID
		if a.voided {
			return bonus.ErrAwardVoided
		}
		if a.confirmed {
			return nil
		}
		changed = true
		return confirmAward(ctx, tx, id, by, now)
	})
	return driverID, changed, err
}

// VoidBonusAward takes the points of one award back and returns the driver's enrollment id.
// changed is false when they had been taken back before. Points that still wait for a review were
// never in the balance, so they can always be taken back.
func (db *AppDB) VoidBonusAward(ctx context.Context, id, reason, by string, now time.Time) (driverID string, changed bool, err error) {
	err = db.inTx(ctx, "void bonus award", func(tx pgx.Tx) error {
		a, err := lockBonusAward(ctx, tx, id)
		if err != nil {
			return err
		}
		driverID = a.driverID
		if a.voided {
			return nil
		}
		if a.confirmed {
			if err := a.balance.CheckVoid(a.points); err != nil {
				return err
			}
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
