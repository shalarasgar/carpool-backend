package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
	"github.com/shalarasgar/carpool-backend/internal/ride"
)

// execer is what linkBonusDrivers needs of a pool or a transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// linkBonusDrivers binds enrollments made by phone number to the accounts that own the number
// by now. Every reader calls it first, so registration does not have to know about the points
// programme. An account that is enrolled already keeps its own enrollment.
func linkBonusDrivers(ctx context.Context, q execer) error {
	_, err := q.Exec(ctx, `
		UPDATE bonus_drivers d SET user_id = u.id, phone = NULL
		FROM users u
		WHERE d.phone IS NOT NULL AND u.phone = d.phone AND u.deleted_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM bonus_drivers e WHERE e.user_id = u.id)
	`)
	if err != nil {
		return dbErr("link bonus drivers", err)
	}
	return nil
}

const bonusDriverSelect = `
	SELECT d.id::text, COALESCE(u.phone, d.phone, ''), COALESCE(d.user_id::text, ''),
	       COALESCE(u.first_name, ''), COALESCE(u.last_name, ''), COALESCE(u.photo_url, ''),
	       d.note, d.is_active, u.deleted_at IS NOT NULL, d.created_by_name, d.created_at,
	       l.trips, l.passengers, l.earned, l.pending,
	       (SELECT COALESCE(SUM(p.points), 0) FROM bonus_payouts p WHERE p.bonus_driver_id = d.id)::int
	FROM bonus_drivers d
	LEFT JOIN users u ON u.id = d.user_id
	CROSS JOIN LATERAL (
		SELECT COUNT(DISTINCT a.trip_id)::int AS trips, COUNT(DISTINCT a.passenger_id)::int AS passengers,
		       COALESCE(SUM(a.points) FILTER (WHERE a.voided_at IS NULL AND a.confirmed_at IS NOT NULL), 0)::int AS earned,
		       COALESCE(SUM(a.points) FILTER (WHERE a.voided_at IS NULL AND a.confirmed_at IS NULL), 0)::int AS pending
		FROM bonus_awards a WHERE a.bonus_driver_id = d.id
	) l`

func scanBonusDriver(row pgx.Row) (bonus.Driver, error) {
	var d bonus.Driver
	err := row.Scan(&d.ID, &d.Phone, &d.UserID, &d.FirstName, &d.LastName, &d.PhotoURL, &d.Note, &d.Active,
		&d.Deleted, &d.CreatedBy, &d.CreatedAt, &d.Trips, &d.Passengers, &d.Balance.Earned, &d.Balance.Pending, &d.Balance.Paid)
	return d, err
}

// bonusDriver loads the one driver that where selects.
func (db *AppDB) bonusDriver(ctx context.Context, where, arg string) (bonus.Driver, error) {
	d, err := scanBonusDriver(db.pool.QueryRow(ctx, bonusDriverSelect+` WHERE `+where, arg))
	if errors.Is(err, pgx.ErrNoRows) || isInvalidUUID(err) {
		return bonus.Driver{}, bonus.ErrNotFound
	}
	if err != nil {
		return bonus.Driver{}, dbErr("bonus driver", err)
	}
	return d, nil
}

// BonusDriver loads an enrollment by its id.
func (db *AppDB) BonusDriver(ctx context.Context, id string) (bonus.Driver, error) {
	if err := linkBonusDrivers(ctx, db.pool); err != nil {
		return bonus.Driver{}, err
	}
	return db.bonusDriver(ctx, `d.id = $1::uuid`, id)
}

// BonusDriverByUser loads the enrollment of an account, disabled ones included.
func (db *AppDB) BonusDriverByUser(ctx context.Context, userID string) (bonus.Driver, error) {
	if err := linkBonusDrivers(ctx, db.pool); err != nil {
		return bonus.Driver{}, err
	}
	return db.bonusDriver(ctx, `d.user_id = $1::uuid`, userID)
}

// BonusDrivers lists the enrolled drivers, active first, then by balance. q must be
// normalized: letters search the name and the note, three or more digits the phone.
func (db *AppDB) BonusDrivers(ctx context.Context, q ride.UserQuery, page, limit int) ([]bonus.Driver, bool, error) {
	if err := linkBonusDrivers(ctx, db.pool); err != nil {
		return nil, false, err
	}
	var phonePattern, textPattern string
	if q.Digits != "" {
		phonePattern = "%" + q.Digits + "%"
	}
	if q.HasLetters() {
		textPattern = "%" + likeEscaper.Replace(q.Text) + "%"
	}
	rows, err := db.pool.Query(ctx, bonusDriverSelect+`
		WHERE $1 = ''
		   OR ($2 <> '' AND COALESCE(u.phone, d.phone) LIKE $2)
		   OR ($3 <> '' AND (btrim(u.first_name || ' ' || u.last_name) ILIKE $3 OR d.note ILIKE $3))
		ORDER BY d.is_active DESC, l.earned DESC, d.created_at DESC, d.id
		LIMIT $4 OFFSET $5
	`, q.Text, phonePattern, textPattern, limit+1, (page-1)*limit)
	if err != nil {
		return nil, false, dbErr("bonus drivers", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (bonus.Driver, error) { return scanBonusDriver(row) })
	if err != nil {
		return nil, false, dbErr("scan bonus drivers", err)
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// CreateBonusDriver enrolls the owner of a phone number, or the number itself when it has no
// account yet, and returns the enrollment's id.
func (db *AppDB) CreateBonusDriver(ctx context.Context, phone, note, createdBy string) (string, error) {
	if err := linkBonusDrivers(ctx, db.pool); err != nil {
		return "", err
	}
	var id string
	err := db.pool.QueryRow(ctx, `
		WITH owner AS (SELECT (SELECT id FROM users WHERE phone = $1 AND deleted_at IS NULL) AS id)
		INSERT INTO bonus_drivers (phone, user_id, note, created_by_name)
		SELECT CASE WHEN owner.id IS NULL THEN $1 END, owner.id, $2, $3 FROM owner
		RETURNING id::text
	`, phone, note, createdBy).Scan(&id)
	if isUnique(err) {
		return "", bonus.ErrAlreadyEnrolled
	}
	if err != nil {
		return "", dbErr("create bonus driver", err)
	}
	return id, nil
}

// UpdateBonusDriver changes the note or switches the enrollment on or off. An erased account
// cannot be switched on again.
func (db *AppDB) UpdateBonusDriver(ctx context.Context, id string, u bonus.DriverUpdate) error {
	tag, err := db.pool.Exec(ctx, `
		UPDATE bonus_drivers d SET note = COALESCE($2, d.note), is_active = COALESCE($3, d.is_active)
		WHERE d.id = $1::uuid
		  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = d.user_id AND u.deleted_at IS NOT NULL)
	`, id, u.Note, u.Active)
	if err != nil {
		return dbErr("update bonus driver", err)
	}
	if tag.RowsAffected() == 0 {
		return bonus.ErrNotFound
	}
	return nil
}
