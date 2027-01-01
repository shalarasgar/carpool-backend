package handlers

// The services the handlers call, as interfaces of exactly the methods they use. Only
// cmd/api/main.go and tests know the concrete service types.

import (
	"context"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/activity"
	"github.com/shalarasgar/carpool-backend/internal/appversion"
	"github.com/shalarasgar/carpool-backend/internal/bonus"
	"github.com/shalarasgar/carpool-backend/internal/broadcast"
	"github.com/shalarasgar/carpool-backend/internal/ride"
	"github.com/shalarasgar/carpool-backend/internal/service"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

// adminService is what the handlers use of service.Admin.
type adminService interface {
	// Overview returns the dashboard figures, with "new today" counted from local midnight.
	Overview(ctx context.Context) (ride.Overview, error)
	// User returns the moderator's card of an account.
	User(ctx context.Context, id string) (ride.AdminUserDetail, error)
	// UserBookings lists an account's bookings as a passenger, as that passenger sees them.
	// scope is "upcoming" or "history".
	UserBookings(ctx context.Context, id, scope string, page, limit int) ([]ride.Booking, bool, error)
	// UserReviews lists the reviews an account received.
	UserReviews(ctx context.Context, id string, page, limit int) ([]ride.Review, bool, error)
	// UserTrips lists the trips an account drives, as that driver sees them. scope is
	// "upcoming" or "history".
	UserTrips(ctx context.Context, id, scope string, page, limit int) ([]ride.Trip, bool, error)
	// Users searches accounts by name or phone.
	Users(ctx context.Context, q ride.UserQuery, page, limit int) ([]ride.AdminUser, bool, error)
}

// analyticsService is what the handlers use of service.Analytics.
type analyticsService interface {
	// Activity covers the last days calendar days, today included. 0 means the default.
	Activity(ctx context.Context, days int) (activity.Report, error)
	// Location is the time zone of the report.
	Location() *time.Location
}

// appVersionsService is what the handlers use of service.AppVersions.
type appVersionsService interface {
	// Check returns the policy of platform and what build should do.
	Check(ctx context.Context, platform string, build int) (appversion.Policy, appversion.Update, error)
	// List returns every platform's policy, fresh from the store.
	List(ctx context.Context) ([]appversion.Policy, error)
	// Save replaces a platform's policy by a, and applies it on this instance at once. It
	// returns the policy before and after.
	Save(ctx context.Context, a staff.Actor, p appversion.Policy) (appversion.Policy, appversion.Policy, error)
}

// adminBonusService is what the panel's handlers use of service.Bonuses.
type adminBonusService interface {
	// Drivers lists the enrolled drivers, active first.
	Drivers(ctx context.Context, q ride.UserQuery, page, limit int) ([]bonus.Driver, bool, error)
	// Driver returns one enrollment.
	Driver(ctx context.Context, id string) (bonus.Driver, error)
	// Enroll adds a driver by phone number.
	Enroll(ctx context.Context, a staff.Actor, phone, note string) (bonus.Driver, error)
	// UpdateDriver changes the note or switches the enrollment on or off.
	UpdateDriver(ctx context.Context, id string, u bonus.DriverUpdate) (bonus.Driver, error)
	// Trips lists a driver's trips with passengers, newest first.
	Trips(ctx context.Context, id string, filter bonus.TripFilter, page, limit int) ([]bonus.TripAwards, bool, error)
	// Passengers sums a driver's passengers, the most frequent first.
	Passengers(ctx context.Context, id string, page, limit int) ([]bonus.Rider, bool, error)
	// Operations lists a driver's payouts and points taken back, newest first.
	Operations(ctx context.Context, id string, page, limit int) ([]bonus.Operation, bool, error)
	// Pay records a payout. repeated is true for a request that was recorded before.
	Pay(ctx context.Context, a staff.Actor, in bonus.PayoutInput) (p bonus.Payout, repeated bool, err error)
	// Confirm counts points that waited for a review. changed is false when they counted already.
	Confirm(ctx context.Context, a staff.Actor, awardID string) (d bonus.Driver, changed bool, err error)
	// Void takes the points of an award back. changed is false when that had been done.
	Void(ctx context.Context, a staff.Actor, awardID, reason string) (d bonus.Driver, changed bool, err error)
}

// bonusService is what the app's handlers use of service.Bonuses.
type bonusService interface {
	// Mine returns the caller's enrollment; ok is false for other users.
	Mine(ctx context.Context, userID string) (d bonus.Driver, ok bool, err error)
	// MyHistory lists the caller's trips with points and payouts, newest first.
	MyHistory(ctx context.Context, userID string, page, limit int) ([]bonus.HistoryItem, bool, error)
	// MyTrip returns one trip of the caller with the points of each passenger.
	MyTrip(ctx context.Context, userID, tripID string) (bonus.TripAwards, error)
	// CheckinState tells whether a trip asks the caller for locations.
	CheckinState(ctx context.Context, userID, tripID string) (bonus.CheckinState, error)
	// PassengerCheckins tells which locations the caller's phone should send now.
	PassengerCheckins(ctx context.Context, userID string) (bonus.PassengerCheckins, error)
	// Checkin records where the caller is at a stage of a trip.
	Checkin(ctx context.Context, userID, tripID string, c bonus.Checkin) error
}

// bookingsService is what the handlers use of service.Bookings.
type bookingsService interface {
	// Approve accepts a pending booking if its seats still fit.
	Approve(ctx context.Context, driverID, id string) (ride.Booking, error)
	// Cancel cancels a booking for its passenger or the trip's driver.
	Cancel(ctx context.Context, actorID, id string) (ride.Booking, error)
	// Contact returns the other participant's phone for an approved booking.
	Contact(ctx context.Context, viewerID, id string) (string, error)
	// ForTrip lists a trip's bookings for its driver.
	ForTrip(ctx context.Context, driverID, tripID string) ([]ride.Booking, error)
	// Get returns a booking to one of its participants.
	Get(ctx context.Context, viewerID, id string) (ride.Booking, error)
	// Inbox lists notifications, newest first.
	Inbox(ctx context.Context, userID string, before *time.Time, limit int) ([]ride.Notification, bool, error)
	// MarkRead marks notifications read. Empty ids marks all.
	MarkRead(ctx context.Context, userID string, ids []string) error
	// Mine lists the passenger's bookings. scope is "upcoming" or "history".
	Mine(ctx context.Context, passengerID, scope string, page, limit int) ([]ride.Booking, bool, error)
	// Reject declines a pending booking.
	Reject(ctx context.Context, driverID, id string) (ride.Booking, error)
	// Request creates a pending booking.
	Request(ctx context.Context, in ride.BookingInput) (ride.Booking, error)
	// Review rates the other participant of a completed booking.
	Review(ctx context.Context, in ride.ReviewInput) (string, error)
	// Reviews lists the reviews a user received.
	Reviews(ctx context.Context, userID string, page, limit int) ([]ride.Review, bool, error)
	// Unread counts unread notifications.
	Unread(ctx context.Context, userID string) (int, error)
}

// broadcastsService is what the handlers use of service.Broadcasts.
type broadcastsService interface {
	// Audience counts who a broadcast to a would reach now.
	Audience(ctx context.Context, a broadcast.Audience) (broadcast.Size, error)
	// Cancel stops a broadcast for good.
	Cancel(ctx context.Context, id string) (broadcast.Broadcast, error)
	// Create saves a draft by a. Nothing is sent until it is launched.
	Create(ctx context.Context, a staff.Actor, d broadcast.Draft) (broadcast.Broadcast, error)
	// Delete removes a draft that was never launched and returns it.
	Delete(ctx context.Context, id string) (broadcast.Broadcast, error)
	// Get returns one broadcast.
	Get(ctx context.Context, id string) (broadcast.Broadcast, error)
	// Launch schedules a draft.
	Launch(ctx context.Context, id string) (broadcast.Broadcast, error)
	// List returns broadcasts, newest first. An empty status lists all.
	List(ctx context.Context, status string, page, limit int) ([]broadcast.Broadcast, bool, error)
	// Locations lists the places staff can target, as the app shows them.
	Locations(ctx context.Context) ([]ride.Location, error)
	// Pause stops a scheduled broadcast until it is resumed.
	Pause(ctx context.Context, id string) (broadcast.Broadcast, error)
	// Resume schedules a paused broadcast from now.
	Resume(ctx context.Context, id string) (broadcast.Broadcast, error)
	// Runs lists a broadcast's runs, newest first.
	Runs(ctx context.Context, id string, page, limit int) ([]broadcast.Run, bool, error)
	// Test puts the broadcast's current texts into the inbox of the account with phone,
	// whatever its audience, schedule or the user's news setting, so staff can see the
	// push on a real phone before launching.
	Test(ctx context.Context, a staff.Actor, id, phone string) (broadcast.Run, error)
	// Update replaces what a broadcast says, to whom and when.
	Update(ctx context.Context, id string, d broadcast.Draft) (broadcast.Broadcast, error)
}

// moderationService is what the handlers use of service.Moderation.
type moderationService interface {
	// Block hides userID and targetID from each other.
	Block(ctx context.Context, userID, targetID string) error
	// Blocked lists the users the caller blocked.
	Blocked(ctx context.Context, userID string) ([]ride.UserSummary, error)
	// Report files a report about another user and returns its id.
	Report(ctx context.Context, in ride.ReportInput) (string, error)
	// Reports lists the moderation queue. Empty filter fields match every report.
	Reports(ctx context.Context, f ride.ReportFilter, page, limit int) ([]ride.Report, bool, error)
	// Resolve closes a report.
	Resolve(ctx context.Context, id string) error
	// SetBlocked bans or reinstates an account.
	SetBlocked(ctx context.Context, userID string, blocked bool) error
	// Unblock removes the caller's block of targetID.
	Unblock(ctx context.Context, userID, targetID string) error
}

// profilesService is what the handlers use of service.Profiles.
type profilesService interface {
	// AddVehicle validates and stores a vehicle for the caller.
	AddVehicle(ctx context.Context, userID string, v ride.Vehicle) (ride.Vehicle, error)
	// ConfirmPhoneChange checks the OTP of the new number and moves the account to it.
	ConfirmPhoneChange(ctx context.Context, userID, phoneRaw, code string) (ride.Profile, error)
	// DeleteAccount erases the caller's account: personal data, vehicles, sessions, and open
	// trips and bookings. It fails with ride.ErrTripInProgress while a trip the caller drives
	// is under way. Photo files are removed after the database change commits; a file that
	// cannot be removed is logged and does not undo the deletion.
	DeleteAccount(ctx context.Context, userID string) error
	// DeleteAccountByPhone erases the account that owns a phone number. An operator uses it
	// for a deletion request received outside the app.
	DeleteAccountByPhone(ctx context.Context, phoneRaw string) error
	// EditVehicle replaces an owned vehicle's fields.
	EditVehicle(ctx context.Context, userID, id string, v ride.Vehicle) (ride.Vehicle, error)
	// Locations returns the active location catalog.
	Locations(ctx context.Context) ([]ride.Location, error)
	// Me returns the caller's own profile, including the phone number.
	Me(ctx context.Context, userID string) (ride.Profile, error)
	// Public returns another user's profile without private fields.
	Public(ctx context.Context, id string) (ride.Profile, error)
	// RemovePhoto clears the profile photo.
	RemovePhoto(ctx context.Context, userID string) (ride.Profile, error)
	// RemoveVehicle soft-deletes an owned vehicle that no live trip uses.
	RemoveVehicle(ctx context.Context, userID, id string) error
	// RequestPhoneChange sends an OTP to the new number through the existing SMS queue.
	RequestPhoneChange(ctx context.Context, userID, phoneRaw, ip, deviceID, locale string) (string, error)
	// SetPhoto stores a new profile photo and removes the previous file.
	SetPhoto(ctx context.Context, userID string, data []byte) (ride.Profile, error)
	// SetVehiclePhoto stores a vehicle photo and removes the previous file.
	SetVehiclePhoto(ctx context.Context, userID, id string, data []byte) (ride.Vehicle, error)
	// Update validates and applies a profile patch.
	Update(ctx context.Context, userID string, patch ride.ProfilePatch) (ride.Profile, error)
	// Vehicles lists the caller's vehicles.
	Vehicles(ctx context.Context, userID string) ([]ride.Vehicle, error)
}

// pushTokensService is what the handlers use of service.PushTokens.
type pushTokensService interface {
	// Register binds token to userID. Registering again refreshes the token's age.
	Register(ctx context.Context, userID, token, platform string) error
	// Unregister removes token from userID, for example on sign-out.
	Unregister(ctx context.Context, userID, token string) error
}

// staffService is what the handlers use of service.Staff.
type staffService interface {
	// AuditLog returns the log, newest first. Admins only.
	AuditLog(ctx context.Context, a staff.Actor, f staff.AuditFilter, page, limit int) ([]staff.Entry, bool, error)
	// ChangeOwnPassword replaces the actor's password after checking the current one, and
	// ends their other sessions. token is the session in use, which stays open.
	ChangeOwnPassword(ctx context.Context, a staff.Actor, token, current, next string) error
	// Create adds an account. Admins only.
	Create(ctx context.Context, a staff.Actor, in service.NewMember) (staff.Member, error)
	// List returns every account. Admins only.
	List(ctx context.Context, a staff.Actor) ([]staff.Member, error)
	// Login checks the credentials and opens a session.
	Login(ctx context.Context, login, password string) (service.StaffSession, error)
	// Logout ends the session of token.
	Logout(ctx context.Context, token string) error
	// Me returns the actor's own account.
	Me(ctx context.Context, a staff.Actor) (staff.Member, error)
	// ResetPassword sets another account's password and ends its sessions. Admins only.
	ResetPassword(ctx context.Context, a staff.Actor, id, password string) error
	// Update renames, changes the role of, disables or re-enables an account. Admins only;
	// nobody changes their own role or access.
	Update(ctx context.Context, a staff.Actor, id string, p staff.Update) (staff.Member, error)
}

// tripsService is what the handlers use of service.Trips.
type tripsService interface {
	// Cancel cancels a trip and its open bookings.
	Cancel(ctx context.Context, driverID, id string) (ride.Trip, error)
	// Complete closes a departed trip.
	Complete(ctx context.Context, driverID, id string) (ride.Trip, error)
	// Get returns a trip for a viewer.
	Get(ctx context.Context, id, viewerID string) (ride.Trip, error)
	// Location is the service time zone used for local dates.
	Location() *time.Location
	// Mine lists the driver's trips. scope is "upcoming" or "history".
	Mine(ctx context.Context, driverID, scope string, page, limit int) ([]ride.Trip, bool, error)
	// Publish validates and creates a trip for the driver.
	Publish(ctx context.Context, in ride.TripInput) (ride.Trip, error)
	// Search finds trips that fit the query.
	Search(ctx context.Context, q ride.SearchQuery) ([]ride.Trip, bool, error)
	// Update applies the driver's patch.
	Update(ctx context.Context, driverID, id string, p ride.TripPatch) (ride.Trip, error)
}
