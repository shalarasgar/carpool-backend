package handlers

import (
	"time"

	"github.com/shalarasgar/carpool-backend/internal/bonus"
)

func toPlace(p bonus.Place) locationDTO {
	return locationDTO{ID: p.ID, NameTK: p.NameTK, NameRU: p.NameRU, NameEN: p.NameEN}
}

type bonusDriverDTO struct {
	ID         string    `json:"id"`
	Phone      string    `json:"phone,omitempty"`
	UserID     string    `json:"user_id,omitempty"`
	FirstName  string    `json:"first_name"`
	LastName   string    `json:"last_name"`
	PhotoURL   string    `json:"photo_url,omitempty"`
	Note       string    `json:"note"`
	Active     bool      `json:"active"`
	Deleted    bool      `json:"deleted"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	Trips      int       `json:"trips"`
	Passengers int       `json:"passengers"`
	Balance    int       `json:"balance"`
	Earned     int       `json:"earned"`
	Paid       int       `json:"paid"`
	Pending    int       `json:"pending"`
}

func toBonusDriver(d bonus.Driver) bonusDriverDTO {
	return bonusDriverDTO{ID: d.ID, Phone: d.Phone, UserID: d.UserID, FirstName: d.FirstName, LastName: d.LastName,
		PhotoURL: d.PhotoURL, Note: d.Note, Active: d.Active, Deleted: d.Deleted, CreatedBy: d.CreatedBy,
		CreatedAt: d.CreatedAt, Trips: d.Trips, Passengers: d.Passengers, Balance: d.Balance.Available(),
		Earned: d.Balance.Earned, Paid: d.Balance.Paid, Pending: d.Balance.Pending}
}

type bonusVoidDTO struct {
	Reason string    `json:"reason"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
}

type bonusCheckinDTO struct {
	Latitude   float64   `json:"latitude"`
	Longitude  float64   `json:"longitude"`
	AccuracyM  float64   `json:"accuracy_m"`
	Mocked     bool      `json:"mocked"`
	RecordedAt time.Time `json:"recorded_at"`
}

func toBonusCheckin(c *bonus.Checkin) *bonusCheckinDTO {
	if c == nil {
		return nil
	}
	return &bonusCheckinDTO{Latitude: c.Latitude, Longitude: c.Longitude, AccuracyM: c.AccuracyM,
		Mocked: c.Mocked, RecordedAt: c.RecordedAt}
}

type bonusTrackDTO struct {
	Start      *bonusCheckinDTO `json:"start,omitempty"`
	End        *bonusCheckinDTO `json:"end,omitempty"`
	DistanceKm *float64         `json:"distance_km,omitempty"`
}

func toBonusTrack(t bonus.Track) bonusTrackDTO {
	d := bonusTrackDTO{Start: toBonusCheckin(t.Start), End: toBonusCheckin(t.End)}
	if km, ok := t.DistanceKm(); ok {
		d.DistanceKm = &km
	}
	return d
}

// bonusPassengerDTO is a passenger as staff see them; the driver gets bonusRiderDTO.
type bonusPassengerDTO struct {
	ID        string `json:"id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	PhotoURL  string `json:"photo_url,omitempty"`
	Phone     string `json:"phone,omitempty"`
	Deleted   bool   `json:"deleted"`
}

func toBonusPassenger(p bonus.Passenger) bonusPassengerDTO {
	return bonusPassengerDTO{ID: p.ID, FirstName: p.FirstName, LastName: p.LastName, PhotoURL: p.PhotoURL,
		Phone: p.Phone, Deleted: p.Deleted}
}

type bonusAwardDTO struct {
	ID        string            `json:"id"`
	Passenger bonusPassengerDTO `json:"passenger"`
	Seats     int               `json:"seats"`
	Points    int               `json:"points"`
	Status    bonus.Status      `json:"status"`
	Ordinal   int               `json:"ordinal"`
	Flags     []bonus.Flag      `json:"flags"`
	Track     bonusTrackDTO     `json:"track"`
	Void      *bonusVoidDTO     `json:"void,omitempty"`
}

func toBonusAward(a bonus.Award) bonusAwardDTO {
	d := bonusAwardDTO{ID: a.ID, Passenger: toBonusPassenger(a.Passenger), Seats: a.Seats, Points: a.Points, Status: a.Status(),
		Ordinal: a.Ordinal, Flags: a.Flags, Track: toBonusTrack(a.Passenger.Track)}
	if d.Flags == nil {
		d.Flags = []bonus.Flag{}
	}
	if a.Void != nil {
		d.Void = &bonusVoidDTO{Reason: a.Void.Reason, By: a.Void.By, At: a.Void.At}
	}
	return d
}

type bonusTripDTO struct {
	ID          string      `json:"id"`
	From        locationDTO `json:"from"`
	To          locationDTO `json:"to"`
	DepartsAt   time.Time   `json:"departs_at"`
	ArrivesAt   time.Time   `json:"arrives_at"`
	CompletedAt time.Time   `json:"completed_at"`
	Passengers  int         `json:"passengers"`
	Points      int         `json:"points"`
	Pending     int         `json:"pending"`
}

func toBonusTrip(t bonus.TripAwards) bonusTripDTO {
	return bonusTripDTO{ID: t.Trip.ID, From: toPlace(t.Trip.From), To: toPlace(t.Trip.To), DepartsAt: t.Trip.DepartsAt,
		ArrivesAt: t.Trip.ArrivesAt, CompletedAt: t.Trip.CompletedAt, Passengers: len(t.Awards), Points: t.Points(),
		Pending: t.Pending()}
}

type adminBonusTripDTO struct {
	bonusTripDTO
	DriverTrack bonusTrackDTO   `json:"driver_track"`
	Awards      []bonusAwardDTO `json:"awards"`
}

func toAdminBonusTrip(t bonus.TripAwards) adminBonusTripDTO {
	return adminBonusTripDTO{bonusTripDTO: toBonusTrip(t), DriverTrack: toBonusTrack(t.Trip.Driver),
		Awards: mapList(t.Awards, toBonusAward)}
}

type bonusRiderSumDTO struct {
	Passenger   bonusPassengerDTO `json:"passenger"`
	Trips       int               `json:"trips"`
	Points      int               `json:"points"`
	Pending     int               `json:"pending"`
	Flagged     int               `json:"flagged"`
	FirstTripAt time.Time         `json:"first_trip_at"`
	LastTripAt  time.Time         `json:"last_trip_at"`
}

func toBonusRiderSum(r bonus.Rider) bonusRiderSumDTO {
	return bonusRiderSumDTO{Passenger: toBonusPassenger(r.Passenger), Trips: r.Trips, Points: r.Points,
		Pending: r.Pending, Flagged: r.Flagged, FirstTripAt: r.FirstTripAt, LastTripAt: r.LastTripAt}
}

// bonusPayoutDTO leaves PaidBy out for the driver.
type bonusPayoutDTO struct {
	ID        string    `json:"id"`
	Points    int       `json:"points"`
	Amount    int       `json:"amount"`
	Currency  string    `json:"currency"`
	PaidBy    string    `json:"paid_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func toBonusPayout(p bonus.Payout) bonusPayoutDTO {
	return bonusPayoutDTO{ID: p.ID, Points: p.Points, Amount: p.Amount, Currency: p.Currency, PaidBy: p.PaidBy,
		CreatedAt: p.CreatedAt}
}

// bonusOperationDTO is a payout, or a taken-back award with its trip.
type bonusOperationDTO struct {
	Type   string          `json:"type"`
	At     time.Time       `json:"at"`
	Payout *bonusPayoutDTO `json:"payout,omitempty"`
	Award  *bonusAwardDTO  `json:"award,omitempty"`
	Trip   *bonusTripDTO   `json:"trip,omitempty"`
}

func toBonusOperation(o bonus.Operation) bonusOperationDTO {
	if o.Payout != nil {
		p := toBonusPayout(*o.Payout)
		return bonusOperationDTO{Type: "payout", At: o.At, Payout: &p}
	}
	a := toBonusAward(*o.Void)
	t := toBonusTrip(bonus.TripAwards{Trip: o.Void.Trip, Awards: []bonus.Award{*o.Void}})
	return bonusOperationDTO{Type: "void", At: o.At, Award: &a, Trip: &t}
}

// bonusHistoryDTO is one line of the driver's own history.
type bonusHistoryDTO struct {
	Type   string          `json:"type"`
	At     time.Time       `json:"at"`
	Trip   *bonusTripDTO   `json:"trip,omitempty"`
	Payout *bonusPayoutDTO `json:"payout,omitempty"`
}

func toBonusHistory(h bonus.HistoryItem) bonusHistoryDTO {
	if h.Trip != nil {
		t := toBonusTrip(*h.Trip)
		return bonusHistoryDTO{Type: "trip", At: h.At, Trip: &t}
	}
	p := toBonusPayout(*h.Payout)
	p.PaidBy = ""
	return bonusHistoryDTO{Type: "payout", At: h.At, Payout: &p}
}

// bonusRiderDTO is a passenger as the driver sees them: no phone, no flags.
type bonusRiderDTO struct {
	ID         string `json:"id"`
	FirstName  string `json:"first_name"`
	LastName   string `json:"last_name"`
	PhotoURL   string `json:"photo_url,omitempty"`
	Deleted    bool   `json:"deleted"`
	Seats      int    `json:"seats"`
	Points     int    `json:"points"`
	Pending    int    `json:"pending"`
	VoidReason string `json:"void_reason,omitempty"`
}

func toBonusRider(a bonus.Award) bonusRiderDTO {
	d := bonusRiderDTO{ID: a.Passenger.ID, FirstName: a.Passenger.FirstName, LastName: a.Passenger.LastName,
		PhotoURL: a.Passenger.PhotoURL, Deleted: a.Passenger.Deleted, Seats: a.Seats, Points: a.Counted(),
		Pending: a.Pending()}
	if a.Void != nil {
		d.VoidReason = a.Void.Reason
	}
	return d
}

type dueCheckinDTO struct {
	TripID string      `json:"trip_id"`
	Stage  bonus.Stage `json:"stage"`
}

func toDueCheckin(c bonus.DueCheckin) dueCheckinDTO { return dueCheckinDTO(c) }
