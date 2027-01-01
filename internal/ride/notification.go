package ride

import (
	"time"
)

// NotificationType names an inbox event. The client renders the localized text.
type NotificationType string

// Notification types.
const (
	NoteBookingRequested  NotificationType = "booking_requested"
	NoteBookingApproved   NotificationType = "booking_approved"
	NoteBookingRejected   NotificationType = "booking_rejected"
	NoteBookingCancelledP NotificationType = "booking_cancelled_by_passenger"
	NoteBookingCancelledD NotificationType = "booking_cancelled_by_driver"
	NoteBookingExpired    NotificationType = "booking_expired"
	NoteTripCancelled     NotificationType = "trip_cancelled"
	NoteTripUpdated       NotificationType = "trip_updated"
	NoteTripReminder      NotificationType = "trip_reminder"
	NoteTripStarted       NotificationType = "trip_started"
	NoteTripCompleted     NotificationType = "trip_completed"
	NoteReviewReceived    NotificationType = "review_received"
	// NoteNews is a staff broadcast. Unlike the other types its text comes from the
	// server (Title, Body), in the user's language.
	NoteNews NotificationType = "news"
)

// Notification is an inbox row. It carries references, never phone numbers or codes.
type Notification struct {
	ID        string
	UserID    string
	Type      NotificationType
	TripID    string
	BookingID string
	Actor     *UserSummary
	ReadAt    *time.Time
	CreatedAt time.Time
	// Route is a short "first stop -> last stop" summary for rendering. For news it is
	// the route trip search opens with, if any.
	From      *Location
	To        *Location
	DepartsAt *time.Time
	// Title, Body and Target are set for news only. Target names the screen to open.
	Title  string
	Body   string
	Target string
}

// Event is one notification to deliver. DedupeKey makes delivery idempotent per user.
type Event struct {
	UserID    string
	Type      NotificationType
	TripID    string
	BookingID string
	ActorID   string
	DedupeKey string
}

// PushJob is an inbox row claimed for push delivery, with what its text needs in the
// recipient's language and the recipient's device tokens.
type PushJob struct {
	NotificationID string
	Type           NotificationType
	TripID         string
	BookingID      string
	CreatedAt      time.Time
	Locale         string
	From           *Location
	To             *Location
	Actor          *UserSummary
	Tokens         []string
	// News fields: the text in the recipient's language, the screen to open, and the
	// run whose delivery count the push adds to.
	Title          string
	Body           string
	Target         string
	BroadcastRunID string
}
