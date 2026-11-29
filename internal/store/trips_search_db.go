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

// searchSQL accumulates the placeholders, CTEs and WHERE terms of one trip search.
type searchSQL struct {
	args  []any
	ctes  []string
	where []string
}

// arg binds v and returns its placeholder.
func (b *searchSQL) arg(v any) string {
	b.args = append(b.args, v)
	return fmt.Sprintf("$%d", len(b.args))
}

func (b *searchSQL) and(terms ...string) { b.where = append(b.where, terms...) }

// area adds a recursive CTE `name` of the location id and its active descendants.
func (b *searchSQL) area(name, id string) {
	p := b.arg(id)
	b.ctes = append(b.ctes, fmt.Sprintf(`%s AS (
			SELECT id FROM locations WHERE id = %s::uuid AND is_active
			UNION
			SELECT l.id FROM locations l JOIN %s a ON l.parent_id = a.id WHERE l.is_active
		)`, name, p, name))
}

// viewer hides the viewer's own trips and trips of drivers blocked either way.
func (b *searchSQL) viewer(viewerID string) {
	if viewerID == "" {
		return
	}
	v := b.arg(viewerID)
	b.and("t.driver_id <> "+v+"::uuid", fmt.Sprintf(`NOT EXISTS (
			SELECT 1 FROM user_blocks ub
			WHERE (ub.blocker_id = %[1]s::uuid AND ub.blocked_id = t.driver_id)
			   OR (ub.blocker_id = t.driver_id AND ub.blocked_id = %[1]s::uuid))`, v))
}

// route picks the pickup stop in the from area and the drop-off in the to area; without an
// area the first or the last stop.
func (b *searchSQL) route(fromID, toID string) {
	if fromID != "" {
		b.area("from_area", fromID)
		b.and("ps.location_id IN (SELECT id FROM from_area)")
	} else {
		b.and("ps.stop_order = 0")
	}
	if toID != "" {
		b.area("to_area", toID)
		b.and("ds.location_id IN (SELECT id FROM to_area)")
	} else {
		b.and("ds.stop_order = (SELECT MAX(x.stop_order) FROM trip_stops x WHERE x.trip_id = t.id)")
	}
}

// when filters by the local date and time of the pickup.
func (b *searchSQL) when(q ride.SearchQuery, tz string) {
	if q.Date == nil && q.TimeFrom == "" && q.TimeTo == "" {
		return
	}
	local := "(COALESCE(ps.planned_at, t.departs_at) AT TIME ZONE " + b.arg(tz) + "::text)"
	if q.Date != nil {
		b.and(local + "::date = " + b.arg(q.Date.Format("2006-01-02")) + "::date")
	}
	if q.TimeFrom != "" {
		b.and(local + "::time >= " + b.arg(q.TimeFrom) + "::time")
	}
	if q.TimeTo != "" {
		b.and(local + "::time <= " + b.arg(q.TimeTo) + "::time")
	}
}

// filters adds the price, amenity and rating filters.
func (b *searchSQL) filters(q ride.SearchQuery) {
	if q.PriceMin != nil {
		b.and("t.suggested_price >= " + b.arg(*q.PriceMin))
	}
	if q.PriceMax != nil {
		b.and("t.suggested_price <= " + b.arg(*q.PriceMax))
	}
	flags := []struct {
		on   bool
		term string
	}{
		{q.AirCond, "t.air_conditioning = 'yes'"},
		{q.PetsAllowed, "t.pets_policy = 'allowed'"},
		{q.NoSmoking, "t.smoking_policy = 'prohibited'"},
		{q.SmokingOK, "t.smoking_policy = 'allowed'"},
		{q.ChildSeat, "t.child_seat = 'yes'"},
	}
	for _, f := range flags {
		if f.on {
			b.and(f.term)
		}
	}
	if q.MinLuggage != "" {
		b.and("t.luggage_size = ANY(" + b.arg(luggageAtLeast(q.MinLuggage)) + ")")
	}
	if q.MinRating != nil {
		b.and("u.rating_count > 0 AND u.rating_avg >= " + b.arg(*q.MinRating))
	}
}

// luggageAtLeast lists the luggage sizes not smaller than smallest.
func luggageAtLeast(smallest string) []string {
	var sizes []string
	for _, s := range []string{"small", "medium", "large"} {
		if ride.LuggageRank(s) >= ride.LuggageRank(smallest) {
			sizes = append(sizes, s)
		}
	}
	return sizes
}

// searchOrder is the ORDER BY of a search sort; the default is the earliest pickup.
func searchOrder(sort string) string {
	switch sort {
	case "price_asc":
		return "c.price ASC NULLS LAST, c.pickup_at, c.id"
	case "price_desc":
		return "c.price DESC NULLS LAST, c.pickup_at, c.id"
	case "rating":
		return "c.rating DESC, c.pickup_at, c.id"
	}
	return "c.pickup_at, c.id"
}

// sql is the whole search query: candidates with their best segment, then the free seats
// of that segment, which must fit q.Seats.
func (b *searchSQL) sql(q ride.SearchQuery) string {
	seats := b.arg(q.Seats)
	limit := b.arg(q.Limit + 1)
	offset := b.arg((q.Page - 1) * q.Limit)
	with := "WITH RECURSIVE "
	if len(b.ctes) > 0 {
		with += strings.Join(b.ctes, ",\n") + ",\n"
	}
	return with + `cand AS (
		SELECT DISTINCT ON (t.id) t.id, ps.stop_order AS pickup, ds.stop_order AS dropoff,
		       COALESCE(ps.planned_at, t.departs_at) AS pickup_at, t.suggested_price AS price,
		       u.rating_avg AS rating, t.seats_total
		FROM trips t
		JOIN users u ON u.id = t.driver_id
		JOIN trip_stops ps ON ps.trip_id = t.id AND ps.stop_type IN ('pickup', 'both')
		JOIN trip_stops ds ON ds.trip_id = t.id AND ds.stop_order > ps.stop_order AND ds.stop_type IN ('dropoff', 'both')
		WHERE ` + strings.Join(b.where, "\n AND ") + `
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
	ORDER BY ` + searchOrder(q.Sort) + `
	LIMIT ` + limit + ` OFFSET ` + offset
}

// SearchTrips finds bookable trips where a pickup stop in the "from" area comes before a
// drop-off stop in the "to" area, with at least q.Seats free on every segment between them.
// A welayat matches its active child locations recursively. Dates and times are local to tz.
func (db *AppDB) SearchTrips(ctx context.Context, q ride.SearchQuery, now time.Time, tz string) ([]ride.Trip, bool, error) {
	b := &searchSQL{}
	b.and("t.status IN ('active', 'full')", "t.departs_at > "+b.arg(now), "NOT u.is_blocked")
	b.viewer(q.ViewerID)
	b.route(q.FromID, q.ToID)
	b.when(q, tz)
	b.filters(q)
	rows, err := db.pool.Query(ctx, b.sql(q), b.args...)
	if err != nil {
		return nil, false, dbErr("search trips", err)
	}
	ids, matches, err := scanMatches(rows)
	if err != nil {
		return nil, false, err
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

// scanMatches reads the search rows: trip ids in order and the matched segment of each.
func scanMatches(rows pgx.Rows) ([]string, map[string]ride.SegmentMatch, error) {
	defer rows.Close()
	var ids []string
	matches := map[string]ride.SegmentMatch{}
	for rows.Next() {
		var id string
		var m ride.SegmentMatch
		if err := rows.Scan(&id, &m.PickupOrder, &m.DropoffOrder, &m.FreeSeats); err != nil {
			return nil, nil, dbErr("scan search", err)
		}
		ids = append(ids, id)
		matches[id] = m
	}
	if err := rows.Err(); err != nil {
		return nil, nil, dbErr("search rows", err)
	}
	return ids, matches, nil
}
