package bonus

import "time"

// PassengerTrip is an accepted booking on an enrolled driver's trip, as far as the passenger's
// locations are concerned. PickupAt is when the passenger is expected to get in.
type PassengerTrip struct {
	TripID    string
	PickupAt  time.Time
	Started   bool
	Completed bool
	StartDone bool
	EndDone   bool
}

// DueCheckin is a location the passenger's phone should send now.
type DueCheckin struct {
	TripID string
	Stage  Stage
}

// Due tells which location the passenger's phone should send when the app is opened at now. A
// start that was missed is not asked for after the trip: the phone would report the destination.
func (t PassengerTrip) Due(now time.Time) (Stage, bool) {
	if t.Completed {
		return StageEnd, !t.EndDone
	}
	return StageStart, !t.StartDone && (t.Started || !now.Before(t.PickupAt))
}

// PassengerCheckins is what the passenger's phone needs to know when the app is opened: the
// locations to send now, and the trips ahead that will ask for one.
type PassengerCheckins struct {
	Due      []DueCheckin
	Upcoming []string
}

// SplitCheckins sorts a passenger's trips into locations due now and trips still ahead.
func SplitCheckins(trips []PassengerTrip, now time.Time) PassengerCheckins {
	out := PassengerCheckins{Due: []DueCheckin{}, Upcoming: []string{}}
	for _, t := range trips {
		if stage, due := t.Due(now); due {
			out.Due = append(out.Due, DueCheckin{TripID: t.TripID, Stage: stage})
		} else if !t.Completed && !t.StartDone {
			out.Upcoming = append(out.Upcoming, t.TripID)
		}
	}
	return out
}
