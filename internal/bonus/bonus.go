// Package bonus holds the points programme for drivers who advertise the app: who earns
// points, how they are paid out, and what makes a trip look invented. It has no database or
// HTTP code.
package bonus

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// PointsPerPassenger is what a completed trip earns for each passenger, however many
	// seats the passenger booked.
	PointsPerPassenger = 10
	// PayoutStep is the smallest payout; every payout is a multiple of it.
	PayoutStep = 40
	// ManatPerPoint converts points into money.
	ManatPerPoint = 1
	// Currency is the currency of payouts.
	Currency = "TMT"
	// MaxText limits a driver's note and the reason for taking points back.
	MaxText = 200
)

var (
	// ErrNotFound means the driver, trip or award does not exist in the programme.
	ErrNotFound = errors.New("bonus: not found")
	// ErrAlreadyEnrolled means the number or its account is in the programme already.
	ErrAlreadyEnrolled = errors.New("bonus: driver already enrolled")
	// ErrInsufficientPoints means the payout is larger than the balance.
	ErrInsufficientPoints = errors.New("bonus: not enough points")
	// ErrPointsPaid means the points were paid out already, so they cannot be taken back.
	ErrPointsPaid = errors.New("bonus: points already paid out")
	// ErrRequestReused means a payout request id was used for a different payout.
	ErrRequestReused = errors.New("bonus: request id reused")
	// ErrCheckinClosed means the trip does not accept a location for this stage now.
	ErrCheckinClosed = errors.New("bonus: check-in closed")
	// ErrValidation matches every FieldError.
	ErrValidation = errors.New("bonus: validation")
)

// FieldError is a rejected input field. errors.Is(err, ErrValidation) is true.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }

// Is makes a FieldError match ErrValidation.
func (e *FieldError) Is(target error) bool { return target == ErrValidation }

// Balance is a driver's points. Earned leaves out points taken back.
type Balance struct {
	Earned int
	Paid   int
}

// Available is what the driver has now.
func (b Balance) Available() int { return b.Earned - b.Paid }

// Payable is the largest payout the balance allows.
func (b Balance) Payable() int {
	if b.Available() < PayoutStep {
		return 0
	}
	return b.Available() / PayoutStep * PayoutStep
}

// CheckPayout tells whether points can be paid out of the balance.
func (b Balance) CheckPayout(points int) error {
	if points < PayoutStep || points%PayoutStep != 0 {
		return &FieldError{Field: "points", Reason: "step"}
	}
	if points > b.Available() {
		return ErrInsufficientPoints
	}
	return nil
}

// CheckVoid tells whether an award of points can be taken back. Points that were paid out
// already stay: the balance never goes below zero.
func (b Balance) CheckVoid(points int) error {
	if points > b.Available() {
		return ErrPointsPaid
	}
	return nil
}

// Driver is an enrolled driver. UserID and the name are empty until an account owns the
// number; from then on Phone is the account's current number.
type Driver struct {
	ID         string
	Phone      string
	UserID     string
	FirstName  string
	LastName   string
	PhotoURL   string
	Note       string
	Active     bool
	Deleted    bool
	CreatedBy  string
	CreatedAt  time.Time
	Trips      int
	Passengers int
	Balance    Balance
}

// DriverUpdate changes an enrollment. Nil fields stay as they are.
type DriverUpdate struct {
	Note   *string
	Active *bool
}

// Normalize trims and checks the update.
func (u *DriverUpdate) Normalize() error {
	if u.Note == nil {
		return nil
	}
	note, err := NormalizeNote(*u.Note)
	u.Note = &note
	return err
}

// NormalizeNote trims a driver's note and checks its length. It may be empty.
func NormalizeNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > MaxText {
		return note, &FieldError{Field: "note", Reason: "too_long"}
	}
	return note, nil
}

// NormalizeReason trims the reason for taking points back. It is required: the driver sees it.
func NormalizeReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", &FieldError{Field: "reason", Reason: "required"}
	}
	if utf8.RuneCountInString(reason) > MaxText {
		return "", &FieldError{Field: "reason", Reason: "too_long"}
	}
	return reason, nil
}

// PayoutInput asks for a payout. RequestID makes a retry harmless.
type PayoutInput struct {
	DriverID  string
	RequestID string
	Points    int
	PaidBy    string
}

// Payout is money handed over for points.
type Payout struct {
	ID        string
	Points    int
	Amount    int
	Currency  string
	PaidBy    string
	CreatedAt time.Time
}
