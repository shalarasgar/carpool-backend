package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shalarasgar/carpool-backend/internal/broadcast"
)

const broadcastCols = `
	b.id::text, b.status, b.title_tk, b.body_tk, b.title_ru, b.body_ru, b.title_en, b.body_en,
	b.segment, COALESCE(b.location_id::text, ''), COALESCE(b.inactive_days, 0)::int,
	b.target, COALESCE(b.target_from_id::text, ''), COALESCE(b.target_to_id::text, ''),
	b.repeat_days, b.send_at, b.time_of_day, b.ends_at, b.send_late, b.next_run_at,
	b.created_by_name, b.created_at, b.updated_at, b.cap_hours`

func broadcastDest(b *broadcast.Broadcast, days *int16, timeOfDay *int16) []any {
	return []any{&b.ID, &b.Status, &b.Texts.TitleTK, &b.Texts.BodyTK, &b.Texts.TitleRU, &b.Texts.BodyRU,
		&b.Texts.TitleEN, &b.Texts.BodyEN, &b.Audience.Segment, &b.Audience.LocationID, &b.Audience.InactiveDays,
		&b.Target, &b.TargetFromID, &b.TargetToID, days, &b.Schedule.SendAt, timeOfDay, &b.Schedule.EndsAt,
		&b.SendLate, &b.NextRunAt, &b.CreatedByName, &b.CreatedAt, &b.UpdatedAt, &b.Audience.CapHours}
}

// runCols reads a run aliased r. viewed counts inbox rows read after arrival.
const runCols = `
	r.id::text, r.broadcast_id::text, r.status, r.scheduled_for, r.ran_at, r.skipped_runs,
	r.recipients, r.delivered,
	(SELECT COUNT(*) FROM notifications n WHERE n.broadcast_run_id = r.id AND n.read_at IS NOT NULL)::int,
	COALESCE(r.tested_by, '')`

func runDest(r *broadcast.Run) []any {
	return []any{&r.ID, &r.BroadcastID, &r.Status, &r.ScheduledFor, &r.RanAt, &r.SkippedRuns,
		&r.Recipients, &r.Delivered, &r.Viewed, &r.TestedBy}
}

// broadcastWithLastRun lists broadcasts with their newest real run, if any.
const broadcastWithLastRun = `
	SELECT ` + broadcastCols + `, lr.id IS NOT NULL,
	       COALESCE(lr.id::text, ''), COALESCE(lr.status, ''), COALESCE(lr.scheduled_for, b.created_at),
	       COALESCE(lr.ran_at, b.created_at), COALESCE(lr.skipped_runs, 0), COALESCE(lr.recipients, 0),
	       COALESCE(lr.delivered, 0),
	       (SELECT COUNT(*) FROM notifications n WHERE n.broadcast_run_id = lr.id AND n.read_at IS NOT NULL)::int
	FROM broadcasts b
	LEFT JOIN LATERAL (
		SELECT * FROM broadcast_runs r WHERE r.broadcast_id = b.id AND r.status <> 'test'
		ORDER BY r.ran_at DESC LIMIT 1
	) lr ON true`

func scanBroadcastWithRun(row pgx.Row) (broadcast.Broadcast, error) {
	var b broadcast.Broadcast
	var days, tod int16
	var hasRun bool
	var r broadcast.Run
	dest := append(broadcastDest(&b, &days, &tod), &hasRun, &r.ID, &r.Status, &r.ScheduledFor, &r.RanAt,
		&r.SkippedRuns, &r.Recipients, &r.Delivered, &r.Viewed)
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUID(err) {
			return b, broadcast.ErrNotFound
		}
		return b, dbErr("scan broadcast", err)
	}
	b.Schedule.Days, b.Schedule.TimeOfDay = broadcast.Weekdays(days), int(tod)
	if hasRun {
		r.BroadcastID = b.ID
		b.LastRun = &r
	}
	return b, nil
}

func scanBroadcast(row pgx.Row) (broadcast.Broadcast, error) {
	var b broadcast.Broadcast
	var days, tod int16
	if err := row.Scan(broadcastDest(&b, &days, &tod)...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) || isInvalidUUID(err) {
			return b, broadcast.ErrNotFound
		}
		return b, dbErr("scan broadcast", err)
	}
	b.Schedule.Days, b.Schedule.TimeOfDay = broadcast.Weekdays(days), int(tod)
	return b, nil
}

// broadcastValues are the stored fields from status on, in column order of
// broadcastColumns, as parameters $2.. of a statement whose $1 is the id.
func broadcastValues(b broadcast.Broadcast) []any {
	return []any{string(b.Status), b.Texts.TitleTK, b.Texts.BodyTK, b.Texts.TitleRU, b.Texts.BodyRU,
		b.Texts.TitleEN, b.Texts.BodyEN, string(b.Audience.Segment), b.Audience.LocationID, b.Audience.InactiveDays,
		string(b.Target), b.TargetFromID, b.TargetToID, int16(b.Schedule.Days), b.Schedule.SendAt,
		int16(b.Schedule.TimeOfDay), b.Schedule.EndsAt, b.SendLate, b.NextRunAt, b.Audience.CapHours}
}

const broadcastAssignments = `
	status = $2, title_tk = $3, body_tk = $4, title_ru = $5, body_ru = $6, title_en = $7, body_en = $8,
	segment = $9, location_id = NULLIF($10, '')::uuid, inactive_days = NULLIF($11::int, 0),
	target = $12, target_from_id = NULLIF($13, '')::uuid, target_to_id = NULLIF($14, '')::uuid,
	repeat_days = $15, send_at = $16, time_of_day = $17, ends_at = $18, send_late = $19, next_run_at = $20,
	cap_hours = $21`

// broadcastWriteErr turns an unknown location into the field that named it.
func broadcastWriteErr(op string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		switch pgErr.ConstraintName {
		case "broadcasts_location_id_fkey":
			return &broadcast.FieldError{Field: "location_id", Reason: "unknown"}
		case "broadcasts_target_from_id_fkey":
			return &broadcast.FieldError{Field: "target_from_id", Reason: "unknown"}
		case "broadcasts_target_to_id_fkey":
			return &broadcast.FieldError{Field: "target_to_id", Reason: "unknown"}
		}
	}
	return dbErr(op, err)
}

// CreateBroadcast stores a new broadcast. createdBy is empty for the static ADMIN_TOKEN.
func (db *AppDB) CreateBroadcast(ctx context.Context, b broadcast.Broadcast, createdBy string) (broadcast.Broadcast, error) {
	var id string
	args := append([]any{createdBy, b.CreatedByName}, broadcastValues(b)...)
	err := db.pool.QueryRow(ctx, `
		INSERT INTO broadcasts (created_by, created_by_name, status, title_tk, body_tk, title_ru, body_ru,
			title_en, body_en, segment, location_id, inactive_days, target, target_from_id, target_to_id,
			repeat_days, send_at, time_of_day, ends_at, send_late, next_run_at, cap_hours)
		VALUES (NULLIF($1, '')::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, '')::uuid, NULLIF($12::int, 0),
			$13, NULLIF($14, '')::uuid, NULLIF($15, '')::uuid, $16, $17, $18, $19, $20, $21, $22)
		RETURNING id::text
	`, args...).Scan(&id)
	if err != nil {
		return broadcast.Broadcast{}, broadcastWriteErr("create broadcast", err)
	}
	return db.Broadcast(ctx, id)
}

// Broadcast loads one broadcast with its newest run.
func (db *AppDB) Broadcast(ctx context.Context, id string) (broadcast.Broadcast, error) {
	return scanBroadcastWithRun(db.pool.QueryRow(ctx, broadcastWithLastRun+` WHERE b.id = $1::uuid`, id))
}

// Broadcasts lists broadcasts, newest first. An empty status lists all.
func (db *AppDB) Broadcasts(ctx context.Context, status broadcast.Status, page, limit int) ([]broadcast.Broadcast, bool, error) {
	rows, err := db.pool.Query(ctx, broadcastWithLastRun+`
		WHERE ($1 = '' OR b.status = $1)
		ORDER BY b.created_at DESC, b.id
		LIMIT $2 OFFSET $3
	`, string(status), limit+1, (page-1)*limit)
	if err != nil {
		return nil, false, dbErr("list broadcasts", err)
	}
	defer rows.Close()
	out := []broadcast.Broadcast{}
	for rows.Next() {
		b, err := scanBroadcastWithRun(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, false, dbErr("broadcast rows", err)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// ChangeBroadcast applies change to the locked broadcast and stores the result. The lock
// keeps an edit from interleaving with a run of the same broadcast. It returns the
// broadcast before and after.
func (db *AppDB) ChangeBroadcast(ctx context.Context, id string,
	change func(broadcast.Broadcast) (broadcast.Broadcast, error)) (broadcast.Broadcast, broadcast.Broadcast, error) {
	var before broadcast.Broadcast
	err := db.inTx(ctx, "change broadcast", func(tx pgx.Tx) error {
		var err error
		before, err = scanBroadcast(tx.QueryRow(ctx, `SELECT `+broadcastCols+` FROM broadcasts b WHERE b.id = $1::uuid FOR UPDATE`, id))
		if err != nil {
			return err
		}
		after, err := change(before)
		if err != nil {
			return err
		}
		args := append([]any{id}, broadcastValues(after)...)
		if _, err := tx.Exec(ctx, `UPDATE broadcasts SET `+broadcastAssignments+` WHERE id = $1::uuid`, args...); err != nil {
			return broadcastWriteErr("update broadcast", err)
		}
		return nil
	})
	if err != nil {
		return broadcast.Broadcast{}, broadcast.Broadcast{}, err
	}
	after, err := db.Broadcast(ctx, id)
	return before, after, err
}

// DeleteBroadcast removes a draft with its test runs and their inbox rows.
func (db *AppDB) DeleteBroadcast(ctx context.Context, id string) (broadcast.Broadcast, error) {
	var b broadcast.Broadcast
	err := db.inTx(ctx, "delete broadcast", func(tx pgx.Tx) error {
		var err error
		b, err = scanBroadcast(tx.QueryRow(ctx, `SELECT `+broadcastCols+` FROM broadcasts b WHERE b.id = $1::uuid FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if b.Status != broadcast.StatusDraft {
			return broadcast.ErrState
		}
		if _, err := tx.Exec(ctx, `DELETE FROM broadcasts WHERE id = $1::uuid`, id); err != nil {
			return dbErr("delete broadcast", err)
		}
		return nil
	})
	return b, err
}

// BroadcastRuns lists a broadcast's runs, test sends included, newest first.
func (db *AppDB) BroadcastRuns(ctx context.Context, id string, page, limit int) ([]broadcast.Run, bool, error) {
	rows, err := db.pool.Query(ctx, `
		SELECT `+runCols+` FROM broadcast_runs r
		WHERE r.broadcast_id = $1::uuid
		ORDER BY r.ran_at DESC, r.id
		LIMIT $2 OFFSET $3
	`, id, limit+1, (page-1)*limit)
	if err != nil {
		if isInvalidUUID(err) {
			return nil, false, broadcast.ErrNotFound
		}
		return nil, false, dbErr("broadcast runs", err)
	}
	defer rows.Close()
	out := []broadcast.Run{}
	for rows.Next() {
		var r broadcast.Run
		if err := rows.Scan(runDest(&r)...); err != nil {
			return nil, false, dbErr("scan broadcast run", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, dbErr("broadcast run rows", err)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// audienceSQL is the WHERE of an audience over users u, with tokens replaced by
// parameter numbers. The CTE "area" (areaCTE) must precede the statement for the city
// segment. {cutoff} starts the frequency cap: a user who got real news after it is left
// out (by capSQL).
const audienceSQL = `
	u.deleted_at IS NULL AND NOT u.is_blocked AND u.news_push AND (CASE {seg}::text
		WHEN 'all' THEN true
		WHEN 'drivers' THEN EXISTS (SELECT 1 FROM trips t WHERE t.driver_id = u.id)
		WHEN 'passengers' THEN EXISTS (SELECT 1 FROM bookings b WHERE b.passenger_id = u.id)
		WHEN 'never_travelled' THEN NOT EXISTS (SELECT 1 FROM trips t WHERE t.driver_id = u.id)
			AND NOT EXISTS (SELECT 1 FROM bookings b WHERE b.passenger_id = u.id)
		WHEN 'city' THEN EXISTS (
				SELECT 1 FROM trips t WHERE t.driver_id = u.id
				AND (t.from_location_id IN (SELECT id FROM area) OR t.to_location_id IN (SELECT id FROM area)))
			OR EXISTS (
				SELECT 1 FROM bookings b
				JOIN trip_stops s ON s.trip_id = b.trip_id AND s.stop_order IN (b.pickup_order, b.dropoff_order)
				WHERE b.passenger_id = u.id AND s.location_id IN (SELECT id FROM area))
		WHEN 'inactive' THEN EXISTS (SELECT 1 FROM push_tokens p WHERE p.user_id = u.id)
			AND NOT EXISTS (SELECT 1 FROM push_tokens p WHERE p.user_id = u.id
				AND p.updated_at > {now}::timestamptz - make_interval(days => {days}::int))
		ELSE false END)`

const capSQL = `NOT EXISTS (
	SELECT 1 FROM notifications n JOIN broadcast_runs r ON r.id = n.broadcast_run_id
	WHERE n.user_id = u.id AND n.type = 'news' AND r.status = 'sent' AND n.created_at > {cutoff}::timestamptz)`

// areaCTE is the chosen place and, for a welayat, the places inside it.
const areaCTE = `WITH area AS (
	SELECT id FROM locations WHERE id = NULLIF({loc}::text, '')::uuid OR parent_id = NULLIF({loc}::text, '')::uuid)`

// audienceQuery fills the tokens of q with parameter numbers starting at first, and
// returns the query and the matching arguments.
func audienceQuery(q string, first int, a broadcast.Audience, now time.Time) (string, []any) {
	names := []string{"{seg}", "{loc}", "{days}", "{now}", "{cutoff}"}
	// With no cap the cutoff is now: nobody has news newer than that.
	args := []any{string(a.Segment), a.LocationID, a.InactiveDays, now, now.Add(-a.Cap())}
	pairs := make([]string, 0, 2*len(names))
	for i, n := range names {
		pairs = append(pairs, n, "$"+strconv.Itoa(first+i))
	}
	return strings.NewReplacer(pairs...).Replace(q), args
}

// AudienceSize counts who a run of a would reach at now.
func (db *AppDB) AudienceSize(ctx context.Context, a broadcast.Audience, now time.Time) (broadcast.Size, error) {
	q, args := audienceQuery(areaCTE+`, matched AS (
			SELECT u.id, `+capSQL+` AS fresh FROM users u WHERE `+audienceSQL+`)
		SELECT COUNT(*) FILTER (WHERE fresh)::int,
		       COUNT(*) FILTER (WHERE fresh AND EXISTS (SELECT 1 FROM push_tokens p WHERE p.user_id = matched.id))::int,
		       COUNT(*) FILTER (WHERE NOT fresh)::int
		FROM matched`, 1, a, now)
	var s broadcast.Size
	if err := db.pool.QueryRow(ctx, q, args...).Scan(&s.Recipients, &s.WithPush, &s.Limited); err != nil {
		return s, dbErr("audience size", err)
	}
	return s, nil
}

// insertRun copies the broadcast's texts into a new run. ok is false when a real run
// for the same scheduled time exists.
func insertRun(ctx context.Context, tx pgx.Tx, id string, status broadcast.RunStatus, scheduledFor, now time.Time,
	skipped int, testedBy string) (string, bool, error) {
	var runID string
	err := tx.QueryRow(ctx, `
		INSERT INTO broadcast_runs (broadcast_id, status, scheduled_for, ran_at, skipped_runs, tested_by,
			title_tk, body_tk, title_ru, body_ru, title_en, body_en, target, target_from_id, target_to_id)
		SELECT id, $2, $3, $4, $5, NULLIF($6, ''),
			title_tk, body_tk, title_ru, body_ru, title_en, body_en, target, target_from_id, target_to_id
		FROM broadcasts WHERE id = $1::uuid
		ON CONFLICT (broadcast_id, scheduled_for) WHERE status <> 'test' DO NOTHING
		RETURNING id::text
	`, id, string(status), scheduledFor, now, skipped, testedBy).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, dbErr("insert broadcast run", err)
	}
	return runID, true, nil
}

func setRecipients(ctx context.Context, tx pgx.Tx, runID string, n int) error {
	if _, err := tx.Exec(ctx, `UPDATE broadcast_runs SET recipients = $2 WHERE id = $1::uuid`, runID, n); err != nil {
		return dbErr("count broadcast recipients", err)
	}
	return nil
}

// RunDueBroadcast executes the earliest due broadcast, if any. decide chooses, under
// the row lock, whether the run sends and when the next one is; a broadcast with no
// next run finishes. The run, its inbox rows and the new schedule commit together, so
// a crash either runs it completely or not at all, and SKIP LOCKED lets a second
// server instance take another broadcast instead of waiting.
func (db *AppDB) RunDueBroadcast(ctx context.Context, now time.Time,
	decide func(broadcast.Broadcast) broadcast.Step) (broadcast.Run, bool, error) {
	var run broadcast.Run
	found := false
	err := db.inTx(ctx, "run broadcast", func(tx pgx.Tx) error {
		b, err := scanBroadcast(tx.QueryRow(ctx, `
			SELECT `+broadcastCols+` FROM broadcasts b
			WHERE b.status = 'scheduled' AND b.next_run_at <= $1
			ORDER BY b.next_run_at LIMIT 1
			FOR UPDATE SKIP LOCKED
		`, now))
		if errors.Is(err, broadcast.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		step := decide(b)
		run = broadcast.Run{BroadcastID: b.ID, Status: broadcast.RunSkipped, ScheduledFor: *b.NextRunAt,
			RanAt: now, SkippedRuns: step.Missed}
		if step.Send {
			run.Status = broadcast.RunSent
		}
		runID, inserted, err := insertRun(ctx, tx, b.ID, run.Status, run.ScheduledFor, now, step.Missed, "")
		if err != nil {
			return err
		}
		run.ID = runID
		if inserted && step.Send {
			q, args := audienceQuery(areaCTE+`
				INSERT INTO notifications (user_id, type, broadcast_run_id, dedupe_key, created_at)
				SELECT u.id, 'news', $1::uuid, $2, $3 FROM users u
				WHERE `+audienceSQL+` AND `+capSQL+`
				ON CONFLICT (user_id, dedupe_key) DO NOTHING`, 4, b.Audience, now)
			tag, err := tx.Exec(ctx, q, append([]any{runID, "broadcast:" + runID, now}, args...)...)
			if err != nil {
				return dbErr("broadcast fan-out", err)
			}
			run.Recipients = int(tag.RowsAffected())
			if err := setRecipients(ctx, tx, runID, run.Recipients); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE broadcasts SET next_run_at = $2,
				status = CASE WHEN $2::timestamptz IS NULL THEN 'finished' ELSE status END
			WHERE id = $1::uuid
		`, b.ID, step.Next); err != nil {
			return dbErr("advance broadcast", err)
		}
		return nil
	})
	return run, found, err
}

// SendTestBroadcast puts the broadcast's current texts into one user's inbox, outside
// the schedule, the audience and the frequency cap. The run is marked test and is not
// counted by the cap.
func (db *AppDB) SendTestBroadcast(ctx context.Context, id, userID, testedBy string, now time.Time) (broadcast.Run, error) {
	run := broadcast.Run{BroadcastID: id, Status: broadcast.RunTest, ScheduledFor: now, RanAt: now, TestedBy: testedBy}
	err := db.inTx(ctx, "test broadcast", func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM broadcasts WHERE id = $1::uuid)`, id).Scan(&exists); err != nil {
			if isInvalidUUID(err) {
				return broadcast.ErrNotFound
			}
			return dbErr("find broadcast", err)
		}
		if !exists {
			return broadcast.ErrNotFound
		}
		runID, _, err := insertRun(ctx, tx, id, broadcast.RunTest, now, now, 0, testedBy)
		if err != nil {
			return err
		}
		run.ID = runID
		if _, err := tx.Exec(ctx, `
			INSERT INTO notifications (user_id, type, broadcast_run_id, dedupe_key, created_at)
			VALUES ($1::uuid, 'news', $2::uuid, $3, $4)
		`, userID, runID, "broadcast:"+runID, now); err != nil {
			return dbErr("test broadcast inbox", err)
		}
		run.Recipients = 1
		return setRecipients(ctx, tx, runID, 1)
	})
	return run, err
}

// AddBroadcastDelivered adds pushes FCM accepted, per run id.
func (db *AppDB) AddBroadcastDelivered(ctx context.Context, counts map[string]int) error {
	for id, n := range counts {
		if n == 0 {
			continue
		}
		if _, err := db.pool.Exec(ctx, `UPDATE broadcast_runs SET delivered = delivered + $2 WHERE id = $1::uuid`, id, n); err != nil {
			return dbErr("count broadcast delivered", err)
		}
	}
	return nil
}
