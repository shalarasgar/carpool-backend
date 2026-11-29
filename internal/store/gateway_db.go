package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shalarasgar/carpool-backend/internal/smsqueue"
)

// GatewayByHash loads an active gateway credential.
func (db *AppDB) GatewayByHash(ctx context.Context, hash string) (smsqueue.Gateway, error) {
	g, err := scanGateway(db.pool.QueryRow(ctx, gatewaySelect+` WHERE api_key_hash = $1`, hash))
	if errors.Is(err, pgx.ErrNoRows) {
		return smsqueue.Gateway{}, smsqueue.ErrUnauthorized
	}
	if err != nil {
		return smsqueue.Gateway{}, dbErr("load gateway", err)
	}
	if !g.Active {
		return smsqueue.Gateway{}, smsqueue.ErrUnauthorized
	}
	return g, nil
}

// TouchHeartbeat records that the gateway is online.
func (db *AppDB) TouchHeartbeat(ctx context.Context, id string, now time.Time) error {
	tag, err := db.pool.Exec(ctx, `
		UPDATE sms_gateways SET last_heartbeat_at = $2 WHERE id = $1::uuid AND is_active
	`, id, now)
	if err != nil {
		return dbErr("heartbeat", err)
	}
	if tag.RowsAffected() == 0 {
		return smsqueue.ErrUnauthorized
	}
	return nil
}

// ClaimPending locks up to limit eligible jobs for this gateway.
// Eligibility is smsqueue.Eligible, so the SQL and the tests share one rule.
func (db *AppDB) ClaimPending(ctx context.Context, claimer smsqueue.Gateway, limit int, lease time.Duration, now time.Time) ([]smsqueue.Job, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return nil, dbErr("begin claim", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	healthy, err := healthyIDs(ctx, tx, now.Add(-smsqueue.HealthyWindow))
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, phone, message, status, attempts, gateway_id::text, last_error,
		       locked_until, send_started_at, telephony_accepted_at, delivery_status, sent_at, created_at
		FROM sms_queue
		WHERE status = 'pending'
		ORDER BY created_at
		LIMIT 50
		FOR UPDATE SKIP LOCKED
	`)
	if err != nil {
		return nil, dbErr("select pending", err)
	}
	pending, err := collectJobs(rows)
	if err != nil {
		return nil, err
	}

	var claimed []smsqueue.Job
	until := now.Add(lease)
	for _, job := range pending {
		if len(claimed) >= limit {
			break
		}
		if !smsqueue.Eligible(job, claimer, healthy) {
			continue
		}
		job.Status = smsqueue.StatusProcessing
		job.GatewayID = claimer.ID
		job.LockedUntil = until
		job.SendStartedAt = time.Time{}
		job.TelephonyAcceptedAt = time.Time{}
		job.DeliveryStatus = ""
		job.LastError = ""
		if err := saveJob(ctx, tx, job); err != nil {
			return nil, err
		}
		claimed = append(claimed, job)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE sms_gateways SET last_heartbeat_at = $2 WHERE id = $1::uuid AND is_active
	`, claimer.ID, now); err != nil {
		return nil, dbErr("claim heartbeat", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, dbErr("commit claim", err)
	}
	return claimed, nil
}

// MutateJob locks one job, applies fn, and writes the result.
func (db *AppDB) MutateJob(ctx context.Context, id string, fn func(*smsqueue.Job) error) error {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return dbErr("begin mutate", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, jobSelect+` WHERE id = $1::uuid FOR UPDATE`, id)
	if err != nil {
		return dbErr("lock job", err)
	}
	jobs, err := collectJobs(rows)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return smsqueue.ErrNotFound
	}
	job := jobs[0]
	if err := fn(&job); err != nil {
		return err
	}
	if err := saveJob(ctx, tx, job); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return dbErr("commit job", err)
	}
	return nil
}

// ExpireDue applies smsqueue.Expire to a bounded batch of due jobs.
func (db *AppDB) ExpireDue(ctx context.Context, maxAge time.Duration, now time.Time) (int, error) {
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return 0, dbErr("begin expire", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, jobSelect+`
		WHERE (
			send_started_at IS NULL
			AND status IN ('pending', 'processing')
			AND created_at < $1
		) OR (
			status = 'processing' AND locked_until IS NOT NULL AND locked_until < $2
		)
		ORDER BY created_at
		LIMIT 100
		FOR UPDATE SKIP LOCKED
	`, now.Add(-maxAge), now)
	if err != nil {
		return 0, dbErr("select expired", err)
	}
	jobs, err := collectJobs(rows)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, job := range jobs {
		next, ok := smsqueue.Expire(job, maxAge, now)
		if !ok {
			continue
		}
		if err := saveJob(ctx, tx, next); err != nil {
			return 0, err
		}
		changed++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, dbErr("commit expire", err)
	}
	return changed, nil
}

// Cleanup removes old sent or failed SMS rows and consumed OTP rows.
func (db *AppDB) Cleanup(ctx context.Context, before time.Time) error {
	if _, err := db.pool.Exec(ctx, `
		DELETE FROM sms_queue
		WHERE (status = 'sent' AND sent_at IS NOT NULL AND sent_at < $1)
		   OR (status = 'failed' AND created_at < $1)
	`, before); err != nil {
		return dbErr("cleanup sms", err)
	}
	if _, err := db.pool.Exec(ctx, `
		DELETE FROM otp_codes
		WHERE created_at < $1 AND (used OR expires_at < now())
	`, before); err != nil {
		return dbErr("cleanup otp", err)
	}
	return nil
}

// CreateGateway stores a hashed API key. The raw key is not persisted.
func (db *AppDB) CreateGateway(ctx context.Context, name, hash string, prefixes []string) (smsqueue.Gateway, error) {
	if prefixes == nil {
		prefixes = []string{}
	}
	row := db.pool.QueryRow(ctx, `
		INSERT INTO sms_gateways (name, api_key_hash, operator_prefixes)
		VALUES ($1, $2, $3)
		RETURNING id::text, name, operator_prefixes, is_active, last_heartbeat_at, created_at
	`, name, hash, prefixes)
	g, err := scanGateway(row)
	if isUnique(err) {
		return smsqueue.Gateway{}, smsqueue.ErrConflict
	}
	if err != nil {
		return smsqueue.Gateway{}, dbErr("create gateway", err)
	}
	return g, nil
}

// ListGateways returns every gateway without its credential.
func (db *AppDB) ListGateways(ctx context.Context) ([]smsqueue.Gateway, error) {
	return listGateways(ctx, db.pool)
}

// RevokeGateway disables a gateway. Outstanding leases are finished by the reaper.
func (db *AppDB) RevokeGateway(ctx context.Context, id string) error {
	tag, err := db.pool.Exec(ctx, `UPDATE sms_gateways SET is_active = false WHERE id = $1::uuid`, id)
	if err != nil {
		return dbErr("revoke gateway", err)
	}
	if tag.RowsAffected() == 0 {
		return smsqueue.ErrNotFound
	}
	return nil
}

// QueueStats counts jobs by status.
func (db *AppDB) QueueStats(ctx context.Context) (map[string]int, error) {
	rows, err := db.pool.Query(ctx, `SELECT status::text, COUNT(*) FROM sms_queue GROUP BY status`)
	if err != nil {
		return nil, dbErr("stats", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return nil, dbErr("scan stats", err)
		}
		out[status] = n
	}
	return out, rows.Err()
}

const gatewaySelect = `
SELECT id::text, name, operator_prefixes, is_active, last_heartbeat_at, created_at
FROM sms_gateways`

const jobSelect = `
SELECT id::text, phone, message, status::text, attempts, gateway_id::text, last_error,
       locked_until, send_started_at, telephony_accepted_at, delivery_status, sent_at, created_at
FROM sms_queue`

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func scanGateway(row pgx.Row) (smsqueue.Gateway, error) {
	var g smsqueue.Gateway
	var beat *time.Time
	err := row.Scan(&g.ID, &g.Name, &g.Prefixes, &g.Active, &beat, &g.CreatedAt)
	if beat != nil {
		g.LastHeartbeat = *beat
	}
	return g, err
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listGateways(ctx context.Context, q querier) ([]smsqueue.Gateway, error) {
	rows, err := q.Query(ctx, gatewaySelect+` ORDER BY created_at`)
	if err != nil {
		return nil, dbErr("list gateways", err)
	}
	defer rows.Close()
	var out []smsqueue.Gateway
	for rows.Next() {
		g, err := scanGateway(rows)
		if err != nil {
			return nil, dbErr("scan gateway", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func healthyIDs(ctx context.Context, q querier, since time.Time) (map[string]struct{}, error) {
	rows, err := q.Query(ctx, `
		SELECT id::text FROM sms_gateways
		WHERE is_active AND last_heartbeat_at IS NOT NULL AND last_heartbeat_at > $1
	`, since)
	if err != nil {
		return nil, dbErr("healthy gateways", err)
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, dbErr("scan healthy", err)
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

func collectJobs(rows pgx.Rows) ([]smsqueue.Job, error) {
	defer rows.Close()
	var out []smsqueue.Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, dbErr("scan job", err)
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

func scanJob(row pgx.Row) (smsqueue.Job, error) {
	var job smsqueue.Job
	var gatewayID, lastError, delivery *string
	var locked, started, accepted, sent *time.Time
	err := row.Scan(
		&job.ID, &job.Phone, &job.Message, &job.Status, &job.Attempts, &gatewayID, &lastError,
		&locked, &started, &accepted, &delivery, &sent, &job.CreatedAt,
	)
	if err != nil {
		return smsqueue.Job{}, err
	}
	if gatewayID != nil {
		job.GatewayID = *gatewayID
	}
	if lastError != nil {
		job.LastError = *lastError
	}
	if delivery != nil {
		job.DeliveryStatus = *delivery
	}
	if locked != nil {
		job.LockedUntil = *locked
	}
	if started != nil {
		job.SendStartedAt = *started
	}
	if accepted != nil {
		job.TelephonyAcceptedAt = *accepted
	}
	if sent != nil {
		job.SentAt = *sent
	}
	return job, nil
}

func saveJob(ctx context.Context, tx pgx.Tx, job smsqueue.Job) error {
	_, err := tx.Exec(ctx, `
		UPDATE sms_queue SET
			status = $2::sms_status,
			attempts = $3,
			gateway_id = NULLIF($4, '')::uuid,
			last_error = NULLIF($5, ''),
			locked_until = $6,
			send_started_at = $7,
			telephony_accepted_at = $8,
			delivery_status = NULLIF($9, ''),
			sent_at = $10
		WHERE id = $1::uuid
	`, job.ID, job.Status, job.Attempts, job.GatewayID, job.LastError,
		nullTime(job.LockedUntil), nullTime(job.SendStartedAt), nullTime(job.TelephonyAcceptedAt),
		job.DeliveryStatus, nullTime(job.SentAt))
	if err != nil {
		return dbErr("save job", err)
	}
	return nil
}

// queryRower is referenced so a pool and a transaction can both scan one gateway.
var _ queryRower = (*pgxpool.Pool)(nil)
