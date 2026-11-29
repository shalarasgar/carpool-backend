package store

import (
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AppDB is the PostgreSQL repository for OTP challenges and the SMS gateway queue.
type AppDB struct {
	pool *pgxpool.Pool
}

// NewAppDB binds gateway and auth queries to the pool.
func NewAppDB(pool *pgxpool.Pool) *AppDB {
	return &AppDB{pool: pool}
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func dbErr(op string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// Message never contains row values; Detail can, so it is left out.
		return fmt.Errorf("%s: sqlstate %s constraint %s: %s", op, pgErr.Code, pgErr.ConstraintName, pgErr.Message)
	}
	return fmt.Errorf("%s: %v", op, err)
}
