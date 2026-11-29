package ride

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Profile is a user account. One account both drives and travels as a passenger.
type Profile struct {
	ID               string
	Phone            string
	FirstName        string
	LastName         string
	Bio              string
	PhotoURL         string
	Locale           string
	RatingAvg        float64
	RatingCount      int
	TripsAsDriver    int
	TripsAsPassenger int
	CreatedAt        time.Time
	// NewsPush is the owner's choice to receive staff news broadcasts.
	NewsPush bool
}

// Complete reports whether the mandatory profile fields are set.
func (p Profile) Complete() bool { return p.FirstName != "" && p.LastName != "" }

// ProfilePatch is a partial profile update. Nil fields are left unchanged.
type ProfilePatch struct {
	FirstName *string
	LastName  *string
	Bio       *string
	Locale    *string
	NewsPush  *bool
}

// Normalize trims the patch and validates it.
func (p *ProfilePatch) Normalize() error {
	if p.FirstName != nil {
		v := strings.TrimSpace(*p.FirstName)
		if v == "" || utf8.RuneCountInString(v) > 50 {
			return invalid("first_name", "length")
		}
		p.FirstName = &v
	}
	if p.LastName != nil {
		v := strings.TrimSpace(*p.LastName)
		if v == "" || utf8.RuneCountInString(v) > 50 {
			return invalid("last_name", "length")
		}
		p.LastName = &v
	}
	if p.Bio != nil {
		v := strings.TrimSpace(*p.Bio)
		if utf8.RuneCountInString(v) > 500 {
			return invalid("bio", "length")
		}
		p.Bio = &v
	}
	if p.Locale != nil && *p.Locale != "tk" && *p.Locale != "ru" && *p.Locale != "en" {
		return invalid("locale", "unsupported")
	}
	return nil
}

// UserSummary is the public face of a user next to a trip or booking. It never has a phone.
type UserSummary struct {
	ID            string
	FirstName     string
	LastName      string
	PhotoURL      string
	RatingAvg     float64
	RatingCount   int
	TripsAsDriver int
	// Deleted marks an erased account. Its name and photo are empty; clients show a
	// placeholder such as "Deleted user".
	Deleted bool
}

// Vehicle is a car owned by a user. PassengerSeats excludes the driver's seat.
type Vehicle struct {
	ID             string
	UserID         string
	Brand          string
	Model          string
	Color          string
	Plate          string
	Year           *int
	Type           string
	PassengerSeats *int
	PhotoURL       string
	CreatedAt      time.Time
}

var vehicleTypes = map[string]bool{
	"": true, "sedan": true, "hatchback": true, "wagon": true, "suv": true, "minivan": true, "minibus": true, "other": true,
}

// Normalize trims the vehicle fields and validates them.
func (v *Vehicle) Normalize() error {
	v.Brand = strings.TrimSpace(v.Brand)
	v.Model = strings.TrimSpace(v.Model)
	v.Color = strings.TrimSpace(v.Color)
	v.Plate = strings.ToUpper(strings.Join(strings.Fields(v.Plate), " "))
	checks := []struct {
		field, value string
		max          int
	}{{"brand", v.Brand, 40}, {"model", v.Model, 40}, {"color", v.Color, 30}, {"plate", v.Plate, 20}}
	for _, c := range checks {
		if c.value == "" || utf8.RuneCountInString(c.value) > c.max {
			return invalid(c.field, "length")
		}
	}
	if v.Year != nil && (*v.Year < 1950 || *v.Year > 2100) {
		return invalid("year", "range")
	}
	if !vehicleTypes[v.Type] {
		return invalid("vehicle_type", "unsupported")
	}
	if v.PassengerSeats != nil && (*v.PassengerSeats < 1 || *v.PassengerSeats > MaxSeats) {
		return invalid("passenger_seats", "range")
	}
	return nil
}
