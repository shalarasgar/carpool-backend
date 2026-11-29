package ride

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Trip is a published ride with its route. Segments holds the free seats of each segment.
type Trip struct {
	ID              string
	Status          TripStatus
	Driver          UserSummary
	Vehicle         *Vehicle
	Stops           []StopView
	DepartsAt       time.Time
	ArrivesAt       time.Time
	SeatsTotal      int
	Price           *float64
	PriceNegotiable bool
	Currency        string
	Description     string
	Conditions      string
	Amenities       Amenities
	FreeBySegment   []int
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// Match is set by search: the stops that matched the requested route.
	Match *SegmentMatch
	// Viewer is set when the trip is loaded for a signed-in user.
	Viewer *TripViewer
	// Counts for the driver's own list.
	PendingRequests int
	ApprovedSeats   int
}

// StopView is a stop with its localized location.
type StopView struct {
	Stop
	Location Location
}

// SegmentMatch is the matched pickup and drop-off and the seats free between them.
type SegmentMatch struct {
	PickupOrder  int
	DropoffOrder int
	FreeSeats    int
}

// TripViewer is the viewer's relation to a trip.
type TripViewer struct {
	IsDriver      bool
	BookingID     string
	BookingStatus BookingStatus
}

// CanSeePlate reports whether the plate may be shown to this viewer.
func (v *TripViewer) CanSeePlate() bool {
	return v != nil && (v.IsDriver || v.BookingStatus.ContactVisible())
}

// TripInput is a new trip from the driver.
type TripInput struct {
	DriverID        string
	VehicleID       string
	Stops           []Stop
	DepartsAt       time.Time
	ArrivesAt       time.Time
	SeatsTotal      int
	Price           *float64
	PriceNegotiable bool
	Description     string
	Conditions      string
	Amenities       Amenities
}

// Normalize validates the trip against now and returns the normalized route.
func (in *TripInput) Normalize(now time.Time) error {
	if strings.TrimSpace(in.VehicleID) == "" {
		return invalid("vehicle_id", "required")
	}
	if err := ValidateSchedule(in.DepartsAt, in.ArrivesAt, now); err != nil {
		return err
	}
	stops, err := NormalizeRoute(in.Stops, in.DepartsAt, in.ArrivesAt)
	if err != nil {
		return err
	}
	in.Stops = stops
	if in.SeatsTotal < 1 || in.SeatsTotal > MaxSeats {
		return invalid("seats_total", "range")
	}
	if err := validatePrice(in.Price); err != nil {
		return err
	}
	in.Description = strings.TrimSpace(in.Description)
	in.Conditions = strings.TrimSpace(in.Conditions)
	if utf8.RuneCountInString(in.Description) > 1000 {
		return invalid("description", "length")
	}
	if utf8.RuneCountInString(in.Conditions) > 500 {
		return invalid("conditions", "length")
	}
	return in.Amenities.Normalize()
}

func validatePrice(p *float64) error {
	if p != nil && (*p < 0 || *p > 100000) {
		return invalid("price", "range")
	}
	return nil
}

// TripPatch is a partial trip update by its driver.
type TripPatch struct {
	VehicleID       *string
	DepartsAt       *time.Time
	ArrivesAt       *time.Time
	SeatsTotal      *int
	Price           *float64
	ClearPrice      bool
	PriceNegotiable *bool
	Description     *string
	Conditions      *string
	Amenities       *Amenities
	// MeetingPoints maps stop order to a new meeting point.
	MeetingPoints map[int]string
}

// Normalize validates the fields that do not need the stored trip.
func (p *TripPatch) Normalize() error {
	if p.SeatsTotal != nil && (*p.SeatsTotal < 1 || *p.SeatsTotal > MaxSeats) {
		return invalid("seats_total", "range")
	}
	if err := validatePrice(p.Price); err != nil {
		return err
	}
	if p.Description != nil {
		v := strings.TrimSpace(*p.Description)
		if utf8.RuneCountInString(v) > 1000 {
			return invalid("description", "length")
		}
		p.Description = &v
	}
	if p.Conditions != nil {
		v := strings.TrimSpace(*p.Conditions)
		if utf8.RuneCountInString(v) > 500 {
			return invalid("conditions", "length")
		}
		p.Conditions = &v
	}
	if p.Amenities != nil {
		if err := p.Amenities.Normalize(); err != nil {
			return err
		}
	}
	for order, mp := range p.MeetingPoints {
		mp = strings.TrimSpace(mp)
		if utf8.RuneCountInString(mp) > MaxMeetingPoint {
			return invalid("meeting_points", "length")
		}
		p.MeetingPoints[order] = mp
	}
	if (p.DepartsAt == nil) != (p.ArrivesAt == nil) {
		return invalid("arrives_at", "both_required")
	}
	return nil
}

// ScheduleChange reports whether the patch moves the trip in time.
func (p *TripPatch) ScheduleChange() bool { return p.DepartsAt != nil }

// Location is a welayat, city, etrap, or settlement with names in the three app languages.
type Location struct {
	ID        string
	ParentID  string
	Type      string
	NameTK    string
	NameRU    string
	NameEN    string
	SortOrder int
}

// SearchQuery is a passenger trip search. Empty from/to match any stop.
type SearchQuery struct {
	ViewerID    string
	FromID      string
	ToID        string
	Date        *time.Time // local calendar date in the service time zone
	Seats       int
	TimeFrom    string // HH:MM, local
	TimeTo      string // HH:MM, local
	PriceMin    *float64
	PriceMax    *float64
	AirCond     bool
	PetsAllowed bool
	NoSmoking   bool
	SmokingOK   bool
	ChildSeat   bool
	MinLuggage  string
	MinRating   *float64
	Sort        string
	Page        int
	Limit       int
}

// Normalize validates and fills defaults.
func (q *SearchQuery) Normalize() error {
	if q.Seats == 0 {
		q.Seats = 1
	}
	if q.Seats < 1 || q.Seats > MaxSeats {
		return invalid("seats", "range")
	}
	if q.FromID != "" && q.FromID == q.ToID {
		return invalid("to", "same_as_from")
	}
	for _, t := range []struct{ f, v string }{{"time_from", q.TimeFrom}, {"time_to", q.TimeTo}} {
		if t.v == "" {
			continue
		}
		if _, err := time.Parse("15:04", t.v); err != nil {
			return invalid(t.f, "format")
		}
	}
	switch q.Sort {
	case "":
		q.Sort = "departure"
	case "departure", "price_asc", "price_desc", "rating":
	default:
		return invalid("sort", "unsupported")
	}
	if q.MinLuggage != "" && LuggageRank(q.MinLuggage) == 0 {
		return invalid("luggage", "unsupported")
	}
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Limit < 1 || q.Limit > 50 {
		q.Limit = 20
	}
	return nil
}
