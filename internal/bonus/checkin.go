package bonus

import (
	"math"
	"time"
)

// Stage is the moment of a trip a location belongs to.
type Stage string

// Stages of a trip.
const (
	StageStart Stage = "start"
	StageEnd   Stage = "end"
)

const (
	// checkinOpens is how long before departure the start can be confirmed.
	checkinOpens = 2 * time.Hour
	// CheckinCloses is how long after the planned arrival a location is still accepted; a
	// phone without internet sends it late.
	CheckinCloses = 72 * time.Hour
	// clockSkew is how far ahead of the server a phone's clock may run.
	clockSkew = 10 * time.Minute
	// CheckinRetention is how long locations are kept: long enough to review a payout.
	CheckinRetention = 90 * 24 * time.Hour
)

const earthRadiusKm = 6371.0

// Checkin is where a participant was at a stage of a trip.
type Checkin struct {
	Stage      Stage
	Latitude   float64
	Longitude  float64
	AccuracyM  float64
	Mocked     bool
	RecordedAt time.Time
}

// Validate checks the values a phone sent.
func (c Checkin) Validate() error {
	if c.Stage != StageStart && c.Stage != StageEnd {
		return &FieldError{Field: "stage", Reason: "unknown"}
	}
	if math.IsNaN(c.Latitude) || c.Latitude < -90 || c.Latitude > 90 {
		return &FieldError{Field: "latitude", Reason: "range"}
	}
	if math.IsNaN(c.Longitude) || c.Longitude < -180 || c.Longitude > 180 {
		return &FieldError{Field: "longitude", Reason: "range"}
	}
	if math.IsNaN(c.AccuracyM) || c.AccuracyM < 0 {
		return &FieldError{Field: "accuracy_m", Reason: "range"}
	}
	return nil
}

// CheckTime tells whether the location was taken while its stage was open. The start opens
// shortly before departure, the end at departure.
func (c Checkin) CheckTime(departsAt, arrivesAt, now time.Time) error {
	opens := departsAt
	if c.Stage == StageStart {
		opens = departsAt.Add(-checkinOpens)
	}
	if c.RecordedAt.Before(opens) || c.RecordedAt.After(now.Add(clockSkew)) || now.After(arrivesAt.Add(CheckinCloses)) {
		return ErrCheckinClosed
	}
	return nil
}

// distanceKm is the great-circle distance between two locations.
func distanceKm(a, b Checkin) float64 {
	rad := func(deg float64) float64 { return deg * math.Pi / 180 }
	dLat, dLng := rad(b.Latitude-a.Latitude), rad(b.Longitude-a.Longitude)
	h := math.Pow(math.Sin(dLat/2), 2) +
		math.Cos(rad(a.Latitude))*math.Cos(rad(b.Latitude))*math.Pow(math.Sin(dLng/2), 2)
	return 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(h)))
}

// accuracyKm is the radius the phone was sure of, capped.
func (c Checkin) accuracyKm() float64 { return min(c.AccuracyM/1000, maxAccuracyKm) }

// Track is a participant's two locations on one trip. A missing one is nil.
type Track struct {
	Start *Checkin
	End   *Checkin
}

// Complete reports whether both locations arrived.
func (t Track) Complete() bool { return t.Start != nil && t.End != nil }

// DistanceKm is how far apart the start and the end are; ok is false when one is missing.
func (t Track) DistanceKm() (km float64, ok bool) {
	if !t.Complete() {
		return 0, false
	}
	return distanceKm(*t.Start, *t.End), true
}

func (t Track) mocked() bool {
	return (t.Start != nil && t.Start.Mocked) || (t.End != nil && t.End.Mocked)
}

// CheckinState is what the app shows on a trip: whether locations are asked for, and which
// the viewer has sent.
type CheckinState struct {
	Required  bool
	StartDone bool
	EndDone   bool
}
