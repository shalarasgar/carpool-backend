package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/appversion"
)

const appVersionCols = `platform, latest_build, min_build, store_url, message_tk, message_ru, message_en,
	updated_at, updated_by_name`

func scanAppVersion(row pgx.Row) (appversion.Policy, error) {
	var p appversion.Policy
	err := row.Scan(&p.Platform, &p.LatestBuild, &p.MinBuild, &p.StoreURL, &p.MessageTK, &p.MessageRU, &p.MessageEN,
		&p.UpdatedAt, &p.UpdatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, appversion.ErrNotFound
	}
	if err != nil {
		return p, dbErr("scan app version", err)
	}
	return p, nil
}

// AppVersions returns the update policy of every platform.
func (db *AppDB) AppVersions(ctx context.Context) ([]appversion.Policy, error) {
	rows, err := db.pool.Query(ctx, `SELECT `+appVersionCols+` FROM app_versions ORDER BY platform`)
	if err != nil {
		return nil, dbErr("app versions", err)
	}
	defer rows.Close()
	out := []appversion.Policy{}
	for rows.Next() {
		p, err := scanAppVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SaveAppVersion replaces a platform's policy and returns the stored one with the
// policy it replaced.
func (db *AppDB) SaveAppVersion(ctx context.Context, p appversion.Policy, by string, now time.Time) (appversion.Policy, appversion.Policy, error) {
	var before, after appversion.Policy
	err := db.inTx(ctx, "save app version", func(tx pgx.Tx) error {
		var err error
		before, err = scanAppVersion(tx.QueryRow(ctx, `SELECT `+appVersionCols+` FROM app_versions WHERE platform = $1 FOR UPDATE`,
			string(p.Platform)))
		if err != nil {
			return err
		}
		after, err = scanAppVersion(tx.QueryRow(ctx, `
			UPDATE app_versions SET latest_build = $2, min_build = $3, store_url = $4,
				message_tk = $5, message_ru = $6, message_en = $7, updated_at = $8, updated_by_name = $9
			WHERE platform = $1
			RETURNING `+appVersionCols,
			string(p.Platform), p.LatestBuild, p.MinBuild, p.StoreURL, p.MessageTK, p.MessageRU, p.MessageEN, now, by))
		return err
	})
	return before, after, err
}
