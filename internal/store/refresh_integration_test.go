package store

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/auth"
)

// putRefresh stores a refresh token for the user and returns its hash.
func putRefresh(t *testing.T, db *AppDB, userID string, expires time.Time) string {
	t.Helper()
	hash := fmt.Sprintf("hash-%d", rand.Int64())
	if _, err := db.pool.Exec(context.Background(), `
		INSERT INTO refresh_tokens (user_id, token_hash, device_id, expires_at) VALUES ($1::uuid, $2, 'device-r', $3)
	`, userID, hash, expires); err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestRotateRefresh(t *testing.T) {
	db := integrationDB(t)
	ctx := context.Background()
	user, phone := mkUser(t, db, "Rotor")
	exp := time.Now().Add(time.Hour)
	fresh := func() string { return fmt.Sprintf("hash-%d", rand.Int64()) }

	first := putRefresh(t, db, user, exp)
	second := fresh()
	got, err := db.RotateRefresh(ctx, first, second, "", exp)
	if err != nil || got.ID != user || got.Phone != phone {
		t.Fatalf("rotate = %+v, %v", got, err)
	}
	third := fresh()
	if _, err := db.RotateRefresh(ctx, second, third, "device-new", exp); err != nil {
		t.Fatalf("rotate the replacement: %v", err)
	}

	// Presenting a used token again revokes the whole family, the newest token too.
	if _, err := db.RotateRefresh(ctx, first, fresh(), "", exp); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("reuse err = %v", err)
	}
	if _, err := db.RotateRefresh(ctx, third, fresh(), "", exp); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("token after reuse err = %v", err)
	}

	if _, err := db.RotateRefresh(ctx, "unknown-hash", fresh(), "", exp); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("unknown token err = %v", err)
	}
	expired := putRefresh(t, db, user, time.Now().Add(-time.Minute))
	if _, err := db.RotateRefresh(ctx, expired, fresh(), "", exp); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("expired token err = %v", err)
	}

	blockedToken := putRefresh(t, db, user, exp)
	if _, err := db.pool.Exec(ctx, `UPDATE users SET is_blocked = true WHERE id = $1::uuid`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RotateRefresh(ctx, blockedToken, fresh(), "", exp); !errors.Is(err, auth.ErrBlocked) {
		t.Fatalf("blocked user err = %v", err)
	}
	// The blocked user's token is spent: the next try is not a session either.
	if _, err := db.RotateRefresh(ctx, blockedToken, fresh(), "", exp); err == nil {
		t.Fatal("a blocked user's token rotated twice")
	}
}
