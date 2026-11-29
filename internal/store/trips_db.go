package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shalarasgar/carpool-backend/internal/ride"
)

const tripSelect = `
SELECT t.id::text, t.status::text, t.departs_at, t.arrives_at, t.seats_total, t.suggested_price::float8,
       t.price_negotiable, t.currency, COALESCE(t.note, ''), COALESCE(t.conditions, ''),
       t.air_conditioning, t.audio_system, t.music_policy, t.smoking_policy, t.pets_policy,
       t.luggage_size, t.child_seat, t.conversation, t.created_at, t.updated_at,
       ` + summarySelect + `,
       v.id::text, v.brand, v.model, v.color, v.plate, v.year::int, v.vehicle_type, v.passenger_seats::int, v.photo_url
FROM trips t
JOIN users u ON u.id = t.driver_id
LEFT JOIN vehicles v ON v.id = t.vehicle_id`

func scanTrip(row pgx.Row) (ride.Trip, error) {
	var t ride.Trip
	var status string
	var vID, vBrand, vModel, vColor, vPlate, vType, vPhoto *string
	var vYear, vSeats *int
	a := &t.Amenities
	dest := []any{&t.ID, &status, &t.DepartsAt, &t.ArrivesAt, &t.SeatsTotal, &t.Price,
		&t.PriceNegotiable, &t.Currency, &t.Description, &t.Conditions,
		&a.AirConditioning, &a.AudioSystem, &a.MusicPolicy, &a.SmokingPolicy, &a.PetsPolicy,
		&a.LuggageSize, &a.ChildSeat, &a.Conversation, &t.CreatedAt, &t.UpdatedAt}
	dest = append(dest, scanSummary(&t.Driver)...)
	dest = append(dest, &vID, &vBrand, &vModel, &vColor, &vPlate, &vYear, &vType, &vSeats, &vPhoto)
	if err := row.Scan(dest...); err != nil {
		return ride.Trip{}, err
	}
	t.Status = ride.TripStatus(status)
	if vID != nil {
		t.Vehicle = &ride.Vehicle{
			ID: *vID, Brand: deref(vBrand), Model: deref(vModel), Color: deref(vColor), Plate: deref(vPlate),
			Year: vYear, Type: deref(vType), PassengerSeats: vSeats, PhotoURL: deref(vPhoto),
		}
	}
	return t, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// loadTrips loads full trips in the order of ids, with stops, free seats per segment,
// and the viewer's relation. The plate is cleared unless the viewer may see it.
func loadTrips(ctx context.Context, q dbtx, ids []string, viewerID string) ([]ride.Trip, error) {
	if len(ids) == 0 {
		return []ride.Trip{}, nil
	}
	byID, err := scanTrips(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	if err := attachStops(ctx, q, ids, byID); err != nil {
		return nil, err
	}
	occ, err := occupantsByTrip(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	if err := attachCounts(ctx, q, ids, byID); err != nil {
		return nil, err
	}
	viewerBookings := map[string][2]string{}
	if viewerID != "" {
		if viewerBookings, err = latestViewerBookings(ctx, q, ids, viewerID); err != nil {
			return nil, err
		}
	}
	out := make([]ride.Trip, 0, len(ids))
	for _, id := range ids {
		t, ok := byID[id]
		if !ok {
			continue
		}
		load := ride.SegmentLoad(occ[id], len(t.Stops))
		t.FreeBySegment = make([]int, len(load))
		for i, l := range load {
			t.FreeBySegment[i] = max(t.SeatsTotal-l, 0)
		}
		forViewer(t, viewerID, viewerBookings)
		out = append(out, *t)
	}
	return out, nil
}

// scanTrips reads the trip rows of ids, by id.
func scanTrips(ctx context.Context, q dbtx, ids []string) (map[string]*ride.Trip, error) {
	rows, err := q.Query(ctx, tripSelect+` WHERE t.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, dbErr("load trips", err)
	}
	defer rows.Close()
	byID := map[string]*ride.Trip{}
	for rows.Next() {
		t, err := scanTrip(rows)
		if err != nil {
			return nil, dbErr("scan trip", err)
		}
		byID[t.ID] = &t
	}
	if err := rows.Err(); err != nil {
		return nil, dbErr("trips rows", err)
	}
	return byID, nil
}

// forViewer sets the viewer's relation to the trip and hides what only the driver, or a
// passenger the driver approved, may see: the plate and the booking counts.
func forViewer(t *ride.Trip, viewerID string, viewerBookings map[string][2]string) {
	if viewerID != "" {
		t.Viewer = &ride.TripViewer{IsDriver: t.Driver.ID == viewerID}
		if b, ok := viewerBookings[t.ID]; ok {
			t.Viewer.BookingID = b[0]
			t.Viewer.BookingStatus = ride.BookingStatus(b[1])
		}
	}
	if t.Vehicle != nil && !t.Viewer.CanSeePlate() {
		t.Vehicle.Plate = ""
	}
	if t.Viewer == nil || !t.Viewer.IsDriver {
		t.PendingRequests, t.ApprovedSeats = 0, 0
	}
}

func attachStops(ctx context.Context, q dbtx, ids []string, byID map[string]*ride.Trip) error {
	rows, err := q.Query(ctx, `
		SELECT s.trip_id::text, s.stop_order, COALESCE(s.meeting_point, ''), s.planned_at, s.stop_type,
		       l.id::text, COALESCE(l.parent_id::text, ''), l.type::text, l.name_tk, l.name_ru, l.name_en, l.sort_order
		FROM trip_stops s
		JOIN locations l ON l.id = s.location_id
		WHERE s.trip_id = ANY($1::uuid[])
		ORDER BY s.trip_id, s.stop_order
	`, ids)
	if err != nil {
		return dbErr("load stops", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tripID, stopType string
		var s ride.StopView
		l := &s.Location
		if err := rows.Scan(&tripID, &s.Order, &s.MeetingPoint, &s.PlannedAt, &stopType,
			&l.ID, &l.ParentID, &l.Type, &l.NameTK, &l.NameRU, &l.NameEN, &l.SortOrder); err != nil {
			return dbErr("scan stop", err)
		}
		s.Type = ride.StopType(stopType)
		s.LocationID = l.ID
		if t, ok := byID[tripID]; ok {
			t.Stops = append(t.Stops, s)
		}
	}
	return rows.Err()
}

func attachCounts(ctx context.Context, q dbtx, ids []string, byID map[string]*ride.Trip) error {
	rows, err := q.Query(ctx, `
		SELECT trip_id::text,
		       COUNT(*) FILTER (WHERE status = 'pending')::int,
		       COALESCE(SUM(seats) FILTER (WHERE status IN ('approved', 'completed')), 0)::int
		FROM bookings WHERE trip_id = ANY($1::uuid[]) GROUP BY trip_id
	`, ids)
	if err != nil {
		return dbErr("booking counts", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var pending, approved int
		if err := rows.Scan(&id, &pending, &approved); err != nil {
			return dbErr("scan counts", err)
		}
		if t, ok := byID[id]; ok {
			t.PendingRequests, t.ApprovedSeats = pending, approved
		}
	}
	return rows.Err()
}

// occupantsByTrip returns the approved bookings of each trip as route occupants.
// This is the only source of seat availability.
func occupantsByTrip(ctx context.Context, q dbtx, ids []string) (map[string][]ride.Occupant, error) {
	rows, err := q.Query(ctx, `
		SELECT trip_id::text, pickup_order, dropoff_order, seats
		FROM bookings WHERE trip_id = ANY($1::uuid[]) AND status = 'approved'
	`, ids)
	if err != nil {
		return nil, dbErr("load occupants", err)
	}
	defer rows.Close()
	out := map[string][]ride.Occupant{}
	for rows.Next() {
		var id string
		var o ride.Occupant
		if err := rows.Scan(&id, &o.From, &o.To, &o.Seats); err != nil {
			return nil, dbErr("scan occupant", err)
		}
		out[id] = append(out[id], o)
	}
	return out, rows.Err()
}

func latestViewerBookings(ctx context.Context, q dbtx, ids []string, viewerID string) (map[string][2]string, error) {
	rows, err := q.Query(ctx, `
		SELECT DISTINCT ON (trip_id) trip_id::text, id::text, status::text
		FROM bookings
		WHERE trip_id = ANY($1::uuid[]) AND passenger_id = $2::uuid
		ORDER BY trip_id, (status IN ('pending', 'approved', 'completed')) DESC, created_at DESC
	`, ids, viewerID)
	if err != nil {
		return nil, dbErr("viewer bookings", err)
	}
	defer rows.Close()
	out := map[string][2]string{}
	for rows.Next() {
		var tripID, id, status string
		if err := rows.Scan(&tripID, &id, &status); err != nil {
			return nil, dbErr("scan viewer booking", err)
		}
		out[tripID] = [2]string{id, status}
	}
	return out, rows.Err()
}

// Trip loads one trip for a viewer.
func (db *AppDB) Trip(ctx context.Context, id, viewerID string) (ride.Trip, error) {
	trips, err := loadTrips(ctx, db.pool, []string{id}, viewerID)
	if err != nil {
		return ride.Trip{}, err
	}
	if len(trips) == 0 {
		return ride.Trip{}, ride.ErrNotFound
	}
	return trips[0], nil
}

// lockedTrip is the state of a trip read under FOR UPDATE.
type lockedTrip struct {
	ID         string
	DriverID   string
	VehicleID  string
	Status     ride.TripStatus
	DepartsAt  time.Time
	ArrivesAt  time.Time
	SeatsTotal int
	Stops      []ride.Stop
	Occupants  []ride.Occupant
}

// lockTrip takes the row lock every seat-changing transaction serializes on, then reads
// the route and the approved occupants. Under READ COMMITTED each later statement sees
// every booking committed by the previous lock holder.
func lockTrip(ctx context.Context, tx pgx.Tx, id string) (lockedTrip, error) {
	var t lockedTrip
	var status string
	var vehicleID *string
	err := tx.QueryRow(ctx, `
		SELECT id::text, driver_id::text, vehicle_id::text, status::text, departs_at, arrives_at, seats_total
		FROM trips WHERE id = $1::uuid FOR UPDATE
	`, id).Scan(&t.ID, &t.DriverID, &vehicleID, &status, &t.DepartsAt, &t.ArrivesAt, &t.SeatsTotal)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidUUID(err) {
		return lockedTrip{}, ride.ErrNotFound
	}
	if err != nil {
		return lockedTrip{}, dbErr("lock trip", err)
	}
	t.Status = ride.TripStatus(status)
	t.VehicleID = deref(vehicleID)

	rows, err := tx.Query(ctx, `
		SELECT stop_order, location_id::text, stop_type, planned_at
		FROM trip_stops WHERE trip_id = $1::uuid ORDER BY stop_order
	`, id)
	if err != nil {
		return lockedTrip{}, dbErr("trip stops", err)
	}
	for rows.Next() {
		var s ride.Stop
		var typ string
		if err := rows.Scan(&s.Order, &s.LocationID, &typ, &s.PlannedAt); err != nil {
			rows.Close()
			return lockedTrip{}, dbErr("scan trip stop", err)
		}
		s.Type = ride.StopType(typ)
		t.Stops = append(t.Stops, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return lockedTrip{}, dbErr("trip stops rows", err)
	}
	occ, err := occupantsByTrip(ctx, tx, []string{id})
	if err != nil {
		return lockedTrip{}, err
	}
	t.Occupants = occ[id]
	return t, nil
}

// refreshTripStatus moves a bookable trip between active and full after a seat change.
func refreshTripStatus(ctx context.Context, tx pgx.Tx, t lockedTrip, occupants []ride.Occupant) error {
	next := ride.StatusAfterLoad(t.Status, t.SeatsTotal, occupants, len(t.Stops))
	if next == t.Status {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE trips SET status = $2::trip_status WHERE id = $1::uuid`, t.ID, next); err != nil {
		return dbErr("trip status", err)
	}
	return nil
}
