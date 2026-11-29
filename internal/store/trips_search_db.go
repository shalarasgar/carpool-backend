package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/ride"
)

// DriverTrips lists the driver's trips. scope is "upcoming" or "history".
func (db *AppDB) DriverTrips(ctx context.Context, driverID, scope string, page, limit int) ([]ride.Trip, bool, error) {
	statuses, order := []string{"active", "full", "in_progress"}, "departs_at ASC"
	if scope == "history" {
		statuses, order = []string{"completed", "cancelled", "expired"}, "departs_at DESC"
	}
	rows, err := db.pool.Query(ctx, `
		SELECT id::text FROM trips
		WHERE driver_id = $1::uuid AND status::text = ANY($2)
		ORDER BY `+order+`, id LIMIT $3 OFFSET $4
	`, driverID, statuses, limit+1, (page-1)*limit)
	if err != nil {
		return nil, false, dbErr("driver trips", err)
	}
	ids, err := collectIDs(rows)
	if err != nil {
		return nil, false, err
	}
	more := len(ids) > limit
	if more {
		ids = ids[:limit]
	}
	trips, err := loadTrips(ctx, db.pool, ids, driverID)
	return trips, more, err
}

func collectIDs(rows pgx.Rows) ([]string, error) {
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, dbErr("scan id", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SearchTrips finds bookable trips where a pickup stop in the "from" area comes before a
// drop-off stop in the "to" area, with at least q.Seats free on every segment between them.
// A welayat matches its active child locations recursively. Dates and times are local to tz.
func (db *AppDB) SearchTrips(ctx context.Context, q ride.SearchQuery, now time.Time, tz string) ([]ride.Trip, bool, error) {
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	var ctes []string
	areaCTE := func(name, id string) {
		p := arg(id)
		ctes = append(ctes, fmt.Sprintf(`%s AS (
			SELECT id FROM locations WHERE id = %s::uuid AND is_active
			UNION
			SELECT l.id FROM locations l JOIN %s a ON l.parent_id = a.id WHERE l.is_active
		)`, name, p, name))
	}
	where := []string{
		"t.status IN ('active', 'full')",
		"t.departs_at > " + arg(now),
		"NOT u.is_blocked",
	}
	if q.ViewerID != "" {
		v := arg(q.ViewerID)
		where = append(where, "t.driver_id <> "+v+"::uuid", fmt.Sprintf(`NOT EXISTS (
			SELECT 1 FROM user_blocks ub
			WHERE (ub.blocker_id = %[1]s::uuid AND ub.blocked_id = t.driver_id)
			   OR (ub.blocker_id = t.driver_id AND ub.blocked_id = %[1]s::uuid))`, v))
	}
	if q.FromID != "" {
		areaCTE("from_area", q.FromID)
		where = append(where, "ps.location_id IN (SELECT id FROM from_area)")
	} else {
		where = append(where, "ps.stop_order = 0")
	}
	if q.ToID != "" {
		areaCTE("to_area", q.ToID)
		where = append(where, "ds.location_id IN (SELECT id FROM to_area)")
	} else {
		where = append(where, "ds.stop_order = (SELECT MAX(x.stop_order) FROM trip_stops x WHERE x.trip_id = t.id)")
	}
	local := ""
	if q.Date != nil || q.TimeFrom != "" || q.TimeTo != "" {
		local = "(COALESCE(ps.planned_at, t.departs_at) AT TIME ZONE " + arg(tz) + "::text)"
	}
	if q.Date != nil {
		where = append(where, local+"::date = "+arg(q.Date.Format("2006-01-02"))+"::date")
	}
	if q.TimeFrom != "" {
		where = append(where, local+"::time >= "+arg(q.TimeFrom)+"::time")
	}
	if q.TimeTo != "" {
		where = append(where, local+"::time <= "+arg(q.TimeTo)+"::time")
	}
	if q.PriceMin != nil {
		where = append(where, "t.suggested_price >= "+arg(*q.PriceMin))
	}
	if q.PriceMax != nil {
		where = append(where, "t.suggested_price <= "+arg(*q.PriceMax))
	}
	if q.AirCond {
		where = append(where, "t.air_conditioning = 'yes'")
	}
	if q.PetsAllowed {
		where = append(where, "t.pets_policy = 'allowed'")
	}
	if q.NoSmoking {
		where = append(where, "t.smoking_policy = 'prohibited'")
	}
	if q.SmokingOK {
		where = append(where, "t.smoking_policy = 'allowed'")
	}
	if q.ChildSeat {
		where = append(where, "t.child_seat = 'yes'")
	}
	if q.MinLuggage != "" {
		var sizes []string
		for _, s := range []string{"small", "medium", "large"} {
			if ride.LuggageRank(s) >= ride.LuggageRank(q.MinLuggage) {
				sizes = append(sizes, s)
			}
		}
		where = append(where, "t.luggage_size = ANY("+arg(sizes)+")")
	}
	if q.MinRating != nil {
		where = append(where, "u.rating_count > 0 AND u.rating_avg >= "+arg(*q.MinRating))
	}
	order := "c.pickup_at, c.id"
	switch q.Sort {
	case "price_asc":
		order = "c.price ASC NULLS LAST, c.pickup_at, c.id"
	case "price_desc":
		order = "c.price DESC NULLS LAST, c.pickup_at, c.id"
	case "rating":
		order = "c.rating DESC, c.pickup_at, c.id"
	}
	seats := arg(q.Seats)
	limit := arg(q.Limit + 1)
	offset := arg((q.Page - 1) * q.Limit)

	with := "WITH RECURSIVE "
	if len(ctes) > 0 {
		with += strings.Join(ctes, ",\n") + ",\n"
	}
	sql := with + `cand AS (
		SELECT DISTINCT ON (t.id) t.id, ps.stop_order AS pickup, ds.stop_order AS dropoff,
		       COALESCE(ps.planned_at, t.departs_at) AS pickup_at, t.suggested_price AS price,
		       u.rating_avg AS rating, t.seats_total
		FROM trips t
		JOIN users u ON u.id = t.driver_id
		JOIN trip_stops ps ON ps.trip_id = t.id AND ps.stop_type IN ('pickup', 'both')
		JOIN trip_stops ds ON ds.trip_id = t.id AND ds.stop_order > ps.stop_order AND ds.stop_type IN ('dropoff', 'both')
		WHERE ` + strings.Join(where, "\n AND ") + `
		ORDER BY t.id, ps.stop_order, ds.stop_order DESC
	)
	SELECT c.id::text, c.pickup, c.dropoff, (c.seats_total - occ.max_load)::int
	FROM cand c
	CROSS JOIN LATERAL (
		SELECT COALESCE(MAX(seg.load), 0) AS max_load FROM (
			SELECT g.s, COALESCE(SUM(b.seats), 0) AS load
			FROM generate_series(c.pickup, c.dropoff - 1) AS g(s)
			LEFT JOIN bookings b ON b.trip_id = c.id AND b.status = 'approved'
			     AND b.pickup_order <= g.s AND b.dropoff_order > g.s
			GROUP BY g.s
		) seg
	) occ
	WHERE c.seats_total - occ.max_load >= ` + seats + `
	ORDER BY ` + order + `
	LIMIT ` + limit + ` OFFSET ` + offset

	rows, err := db.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, false, dbErr("search trips", err)
	}
	var ids []string
	matches := map[string]ride.SegmentMatch{}
	for rows.Next() {
		var id string
		var m ride.SegmentMatch
		if err := rows.Scan(&id, &m.PickupOrder, &m.DropoffOrder, &m.FreeSeats); err != nil {
			rows.Close()
			return nil, false, dbErr("scan search", err)
		}
		ids = append(ids, id)
		matches[id] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, dbErr("search rows", err)
	}
	more := len(ids) > q.Limit
	if more {
		ids = ids[:q.Limit]
	}
	trips, err := loadTrips(ctx, db.pool, ids, q.ViewerID)
	if err != nil {
		return nil, false, err
	}
	for i := range trips {
		m := matches[trips[i].ID]
		trips[i].Match = &m
	}
	return trips, more, nil
}
