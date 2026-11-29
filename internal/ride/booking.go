package ride

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Booking is a passenger request for seats on part of a trip.
type Booking struct {
	ID           string
	TripID       string
	Status       BookingStatus
	Seats        int
	PickupOrder  int
	DropoffOrder int
	Luggage      string
	Message      string
	CreatedAt    time.Time
	DecidedAt    *time.Time
	CancelledAt  *time.Time
	CompletedAt  *time.Time
	Passenger    UserSummary
	Trip         *Trip
	// ContactPhone is the other participant's phone. It is set only when the viewer
	// participates in the booking and the status allows contact.
	ContactPhone string
	// Reviewed is true when the viewer already reviewed this booking.
	Reviewed bool
}

// BookingInput is a new seat request.
type BookingInput struct {
	PassengerID  string
	TripID       string
	PickupOrder  int
	DropoffOrder int
	Seats        int
	Luggage      string
	Message      string
}

// Normalize validates the request fields that do not need the trip.
func (in *BookingInput) Normalize() error {
	if in.Seats < 1 || in.Seats > MaxSeats {
		return invalid("seats", "range")
	}
	if !ValidLuggage(in.Luggage) {
		return invalid("luggage", "unsupported")
	}
	if in.Luggage == "" {
		in.Luggage = Unspecified
	}
	in.Message = strings.TrimSpace(in.Message)
	if utf8.RuneCountInString(in.Message) > 500 {
		return invalid("message", "length")
	}
	return nil
}

// Review is a rating left after a completed booking.
type Review struct {
	ID        string
	BookingID string
	TripID    string
	Author    UserSummary
	ToUserID  string
	Rating    int
	Comment   string
	// AuthorRole is "passenger" when a passenger rated the driver, "driver" otherwise.
	AuthorRole string
	CreatedAt  time.Time
}

// ReviewInput is a new review.
type ReviewInput struct {
	BookingID string
	AuthorID  string
	Rating    int
	Comment   string
}

// Normalize validates the review fields.
func (in *ReviewInput) Normalize() error {
	if in.Rating < 1 || in.Rating > 5 {
		return invalid("rating", "range")
	}
	in.Comment = strings.TrimSpace(in.Comment)
	if utf8.RuneCountInString(in.Comment) > 1000 {
		return invalid("comment", "length")
	}
	return nil
}
