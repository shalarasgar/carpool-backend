package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/auth"
	"github.com/shalarasgar/carpool-backend/internal/smsqueue"
)

// CreateChallenge stores a hashed OTP and a pending SMS in one transaction.
func (db *AppDB) CreateChallenge(ctx context.Context, in auth.Challenge) (auth.ChallengeResult, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return auth.ChallengeResult{}, dbErr("begin challenge", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, in.Phone); err != nil {
		return auth.ChallengeResult{}, dbErr("lock phone", err)
	}
	if !in.SkipLimits {
		if err := enforceOTPLimits(ctx, tx, in); err != nil {
			return auth.ChallengeResult{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE otp_codes SET used = true WHERE phone = $1 AND used = false`, in.Phone); err != nil {
		return auth.ChallengeResult{}, dbErr("retire otp", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO otp_codes (phone, code_hash, expires_at, ip, device_id)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''))
	`, in.Phone, in.CodeHash, in.ExpiresAt, nullString(in.IP), in.DeviceID); err != nil {
		return auth.ChallengeResult{}, dbErr("insert otp", err)
	}

	healthy := true
	if !in.NoSMS {
		gateways, err := listGateways(ctx, tx)
		if err != nil {
			return auth.ChallengeResult{}, err
		}
		var gatewayID string
		gatewayID, healthy = smsqueue.ChooseGateway(in.Phone, gateways, in.Now)
		if _, err := tx.Exec(ctx, `
			INSERT INTO sms_queue (phone, message, gateway_id)
			VALUES ($1, $2, NULLIF($3, '')::uuid)
		`, in.Phone, in.Message, gatewayID); err != nil {
			return auth.ChallengeResult{}, dbErr("insert sms", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return auth.ChallengeResult{}, dbErr("commit challenge", err)
	}
	return auth.ChallengeResult{NoHealthyGateway: !healthy}, nil
}

func enforceOTPLimits(ctx context.Context, tx pgx.Tx, in auth.Challenge) error {
	if !in.SkipPhoneLimits {
		if err := enforcePhoneLimits(ctx, tx, in); err != nil {
			return err
		}
	}
	if in.IP != "" {
		var ipCount int
		var oldestIP *time.Time
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*), MIN(created_at) FROM otp_codes
			WHERE ip = $1 AND created_at > $2
		`, in.IP, in.Now.Add(-time.Hour)).Scan(&ipCount, &oldestIP); err != nil {
			return dbErr("ip otp", err)
		}
		if ipCount >= in.IPHourlyMax && oldestIP != nil {
			return &smsqueue.RateLimited{RetryAfter: oldestIP.Add(time.Hour).Sub(in.Now)}
		}
	}
	if in.DeviceID != "" {
		var deviceCount int
		var oldestDevice *time.Time
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*), MIN(created_at) FROM otp_codes
			WHERE device_id = $1 AND created_at > $2
		`, in.DeviceID, in.Now.Add(-time.Hour)).Scan(&deviceCount, &oldestDevice); err != nil {
			return dbErr("device otp", err)
		}
		if deviceCount >= in.DeviceHourlyMax && oldestDevice != nil {
			return &smsqueue.RateLimited{RetryAfter: oldestDevice.Add(time.Hour).Sub(in.Now)}
		}
	}
	return nil
}

func enforcePhoneLimits(ctx context.Context, tx pgx.Tx, in auth.Challenge) error {
	var sinceLast *time.Time
	err := tx.QueryRow(ctx, `
		SELECT created_at FROM otp_codes WHERE phone = $1 ORDER BY created_at DESC LIMIT 1
	`, in.Phone).Scan(&sinceLast)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return dbErr("latest otp", err)
	}
	if sinceLast != nil && in.Now.Sub(*sinceLast) < in.PhoneInterval {
		return &smsqueue.RateLimited{RetryAfter: in.PhoneInterval - in.Now.Sub(*sinceLast)}
	}

	var daily int
	var oldestDaily *time.Time
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*), MIN(created_at)
		FROM otp_codes
		WHERE phone = $1 AND created_at > $2
	`, in.Phone, in.Now.Add(-24*time.Hour)).Scan(&daily, &oldestDaily); err != nil {
		return dbErr("daily otp", err)
	}
	if daily >= in.PhoneDailyMax && oldestDaily != nil {
		return &smsqueue.RateLimited{RetryAfter: oldestDaily.Add(24 * time.Hour).Sub(in.Now)}
	}
	return nil
}

// VerifyOTP checks the latest unused code, then issues a refresh token.
func (db *AppDB) VerifyOTP(ctx context.Context, in auth.VerifySpec) (auth.SessionUser, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return auth.SessionUser{}, dbErr("begin verify", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	matched, err := consumeOTP(ctx, tx, in)
	if err != nil {
		return auth.SessionUser{}, err
	}
	if !matched {
		if err := tx.Commit(ctx); err != nil {
			return auth.SessionUser{}, dbErr("commit otp attempt", err)
		}
		return auth.SessionUser{}, auth.ErrInvalidCode
	}

	user, err := upsertUser(ctx, tx, in.Phone, in.Locale)
	if errors.Is(err, auth.ErrBlocked) {
		if cerr := tx.Commit(ctx); cerr != nil {
			return auth.SessionUser{}, dbErr("commit blocked verify", cerr)
		}
		return auth.SessionUser{}, auth.ErrBlocked
	}
	if err != nil {
		return auth.SessionUser{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO refresh_tokens (user_id, token_hash, device_id, expires_at)
		VALUES ($1::uuid, $2, $3, $4)
	`, user.ID, in.RefreshHash, in.DeviceID, in.RefreshExpiry); err != nil {
		return auth.SessionUser{}, dbErr("insert refresh", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return auth.SessionUser{}, dbErr("commit verify", err)
	}
	return user, nil
}

// consumeOTP locks the phone and checks its latest unused code. It returns true and marks
// the code used on a match. On a miss it records the attempt (or expiry) and returns false;
// the caller must commit so the attempt counter is kept, then report auth.ErrInvalidCode.
func consumeOTP(ctx context.Context, tx pgx.Tx, in auth.VerifySpec) (bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, in.Phone); err != nil {
		return false, dbErr("lock phone", err)
	}

	var (
		otpID    string
		hash     string
		expires  time.Time
		attempts int
	)
	err := tx.QueryRow(ctx, `
		SELECT id::text, code_hash, expires_at, attempts
		FROM otp_codes
		WHERE phone = $1 AND used = false
		ORDER BY created_at DESC
		LIMIT 1
		FOR UPDATE
	`, in.Phone).Scan(&otpID, &hash, &expires, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, dbErr("load otp", err)
	}
	if !expires.After(in.Now) {
		if _, err := tx.Exec(ctx, `UPDATE otp_codes SET used = true WHERE id = $1::uuid`, otpID); err != nil {
			return false, dbErr("expire otp", err)
		}
		return false, nil
	}
	if in.Match == nil || !in.Match(hash) {
		attempts++
		used := attempts >= in.MaxAttempts
		if _, err := tx.Exec(ctx, `UPDATE otp_codes SET attempts = $2, used = $3 WHERE id = $1::uuid`, otpID, attempts, used); err != nil {
			return false, dbErr("bump otp", err)
		}
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE otp_codes SET used = true WHERE id = $1::uuid`, otpID); err != nil {
		return false, dbErr("use otp", err)
	}
	return true, nil
}

func upsertUser(ctx context.Context, tx pgx.Tx, phone, locale string) (auth.SessionUser, error) {
	var user auth.SessionUser
	var blocked bool
	err := tx.QueryRow(ctx, `
		SELECT id::text, phone, name, locale, is_blocked
		FROM users WHERE phone = $1 FOR UPDATE
	`, phone).Scan(&user.ID, &user.Phone, &user.Name, &user.Locale, &blocked)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `
			INSERT INTO users (phone, locale) VALUES ($1, $2)
			RETURNING id::text, phone, name, locale
		`, phone, locale).Scan(&user.ID, &user.Phone, &user.Name, &user.Locale)
		if err != nil {
			return auth.SessionUser{}, dbErr("insert user", err)
		}
		user.IsNew = true
		return user, nil
	}
	if err != nil {
		return auth.SessionUser{}, dbErr("load user", err)
	}
	if blocked {
		return auth.SessionUser{}, auth.ErrBlocked
	}
	return user, nil
}

// RotateRefresh revokes the presented token and stores its replacement.
// A revoked token revokes every active token for that user.
func (db *AppDB) RotateRefresh(ctx context.Context, oldHash, newHash, deviceID string, exp time.Time) (auth.SessionUser, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return auth.SessionUser{}, dbErr("begin refresh", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stored, err := lockRefresh(ctx, tx, oldHash)
	if err != nil {
		return auth.SessionUser{}, err
	}
	if stored.revoked != nil {
		return auth.SessionUser{}, revokeFamily(ctx, tx, stored.userID)
	}
	if !stored.expires.After(time.Now()) {
		// Best effort: the token is refused either way, revoking it only tidies the table.
		_, _ = tx.Exec(ctx, `UPDATE refresh_tokens SET revoked_at = now() WHERE token_hash = $1`, oldHash)
		_ = tx.Commit(ctx)
		return auth.SessionUser{}, auth.ErrUnauthorized
	}
	user, blocked, err := refreshUser(ctx, tx, stored.userID)
	if err != nil {
		return auth.SessionUser{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE refresh_tokens SET revoked_at = now() WHERE token_hash = $1`, oldHash); err != nil {
		return auth.SessionUser{}, dbErr("revoke refresh", err)
	}
	if blocked {
		if err := tx.Commit(ctx); err != nil {
			return auth.SessionUser{}, dbErr("commit blocked refresh", err)
		}
		return auth.SessionUser{}, auth.ErrBlocked
	}
	device := stored.device
	if deviceID != "" {
		device = deviceID
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO refresh_tokens (user_id, token_hash, device_id, expires_at)
		VALUES ($1::uuid, $2, $3, $4)
	`, stored.userID, newHash, device, exp); err != nil {
		return auth.SessionUser{}, dbErr("insert rotated refresh", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return auth.SessionUser{}, dbErr("commit refresh", err)
	}
	return user, nil
}

// storedRefresh is a refresh token row, locked for rotation.
type storedRefresh struct {
	userID  string
	device  string
	revoked *time.Time
	expires time.Time
}

// lockRefresh locks the token's row. An unknown token is ErrUnauthorized.
func lockRefresh(ctx context.Context, tx pgx.Tx, hash string) (storedRefresh, error) {
	var r storedRefresh
	err := tx.QueryRow(ctx, `
		SELECT user_id::text, revoked_at, expires_at, device_id
		FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE
	`, hash).Scan(&r.userID, &r.revoked, &r.expires, &r.device)
	if errors.Is(err, pgx.ErrNoRows) {
		return storedRefresh{}, auth.ErrUnauthorized
	}
	if err != nil {
		return storedRefresh{}, dbErr("load refresh", err)
	}
	return r, nil
}

// revokeFamily answers the reuse of a revoked token, a sign of theft: every active token
// of the user is revoked and committed, and the request gets ErrUnauthorized.
func revokeFamily(ctx context.Context, tx pgx.Tx, userID string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = now()
		WHERE user_id = $1::uuid AND revoked_at IS NULL
	`, userID); err != nil {
		return dbErr("revoke family", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return dbErr("commit reuse", err)
	}
	return auth.ErrUnauthorized
}

// refreshUser loads the session user of a token and whether the account is blocked.
func refreshUser(ctx context.Context, tx pgx.Tx, userID string) (auth.SessionUser, bool, error) {
	var user auth.SessionUser
	var blocked bool
	if err := tx.QueryRow(ctx, `
		SELECT id::text, phone, name, locale, is_blocked FROM users WHERE id = $1::uuid
	`, userID).Scan(&user.ID, &user.Phone, &user.Name, &user.Locale, &blocked); err != nil {
		return auth.SessionUser{}, false, dbErr("load refresh user", err)
	}
	return user, blocked, nil
}

// RevokeRefresh marks a refresh token revoked. An unknown token is not an error.
func (db *AppDB) RevokeRefresh(ctx context.Context, hash string) error {
	_, err := db.pool.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = COALESCE(revoked_at, now()) WHERE token_hash = $1
	`, hash)
	if err != nil {
		return dbErr("revoke refresh", err)
	}
	return nil
}
