// Package testdb helps integration tests that share one PostgreSQL database across packages.
// go test runs packages in parallel, so tests in different packages run at the same time.
package testdb

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// broadcastsLock is the advisory lock key of the broadcast tests.
const broadcastsLock = 7_000_001

// LockBroadcasts holds a database-wide advisory lock until the test ends. A broadcast runner
// picks any due broadcast and sends it to every matching user, so one package's broadcast test
// would run another's broadcasts and reach its users.
func LockBroadcasts(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, broadcastsLock); err != nil {
		conn.Release()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Closing the session releases the lock even if the unlock fails.
		_, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, broadcastsLock)
		conn.Release()
	})
}
