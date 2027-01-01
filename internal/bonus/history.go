package bonus

import (
	"slices"
	"time"
)

// TripAwards is one trip with the points of its passengers.
type TripAwards struct {
	Trip   Trip
	Awards []Award
}

// Points is what the trip brought: confirmed points only.
func (t TripAwards) Points() int {
	sum := 0
	for _, a := range t.Awards {
		sum += a.Counted()
	}
	return sum
}

// Pending is the points of the trip that wait for a review.
func (t TripAwards) Pending() int {
	sum := 0
	for _, a := range t.Awards {
		sum += a.Pending()
	}
	return sum
}

// Suspicious reports whether any award of the trip is flagged.
func (t TripAwards) Suspicious() bool {
	return slices.ContainsFunc(t.Awards, func(a Award) bool { return len(a.Flags) > 0 })
}

// ByTrip groups awards by trip and keeps their order.
func ByTrip(awards []Award) []TripAwards {
	index := map[string]int{}
	out := []TripAwards{}
	for _, a := range awards {
		i, seen := index[a.Trip.ID]
		if !seen {
			i = len(out)
			index[a.Trip.ID] = i
			out = append(out, TripAwards{Trip: a.Trip})
		}
		out[i].Awards = append(out[i].Awards, a)
	}
	return out
}

// TripFilter narrows a list of trips.
type TripFilter string

// Trip filters.
const (
	TripsAll        TripFilter = ""
	TripsPending    TripFilter = "pending"
	TripsSuspicious TripFilter = "suspicious"
)

// Apply keeps the trips that match the filter. An unknown filter keeps all.
func (f TripFilter) Apply(trips []TripAwards) []TripAwards {
	return slices.DeleteFunc(slices.Clone(trips), func(t TripAwards) bool {
		switch f {
		case TripsPending:
			return t.Pending() == 0
		case TripsSuspicious:
			return !t.Suspicious()
		default:
			return false
		}
	})
}

// Rider is a passenger's whole history with one driver.
type Rider struct {
	Passenger   Passenger
	Trips       int
	Points      int
	Pending     int
	Flagged     int
	FirstTripAt time.Time
	LastTripAt  time.Time
}

// ByPassenger sums awards per passenger, the most frequent first.
func ByPassenger(awards []Award) []Rider {
	index := map[string]int{}
	out := []Rider{}
	for _, a := range awards {
		i, seen := index[a.Passenger.ID]
		if !seen {
			i = len(out)
			index[a.Passenger.ID] = i
			out = append(out, Rider{Passenger: a.Passenger, FirstTripAt: a.Trip.DepartsAt, LastTripAt: a.Trip.DepartsAt})
		}
		out[i].add(a)
	}
	slices.SortStableFunc(out, func(a, b Rider) int {
		if a.Trips != b.Trips {
			return b.Trips - a.Trips
		}
		return b.LastTripAt.Compare(a.LastTripAt)
	})
	return out
}

func (r *Rider) add(a Award) {
	r.Trips++
	r.Points += a.Counted()
	r.Pending += a.Pending()
	if len(a.Flags) > 0 {
		r.Flagged++
	}
	if a.Trip.DepartsAt.Before(r.FirstTripAt) {
		r.FirstTripAt = a.Trip.DepartsAt
	}
	if a.Trip.DepartsAt.After(r.LastTripAt) {
		r.LastTripAt = a.Trip.DepartsAt
	}
}

// HistoryItem is one line of the driver's own history: a trip that brought points, or a
// payout. Exactly one of the two is set.
type HistoryItem struct {
	At     time.Time
	Trip   *TripAwards
	Payout *Payout
}

// History merges trips and payouts, newest first. A trip stands where its points were given.
func History(trips []TripAwards, payouts []Payout) []HistoryItem {
	out := make([]HistoryItem, 0, len(trips)+len(payouts))
	for i := range trips {
		out = append(out, HistoryItem{At: trips[i].Trip.CompletedAt, Trip: &trips[i]})
	}
	for i := range payouts {
		out = append(out, HistoryItem{At: payouts[i].CreatedAt, Payout: &payouts[i]})
	}
	slices.SortStableFunc(out, func(a, b HistoryItem) int { return b.At.Compare(a.At) })
	return out
}

// Operation is something staff did with a driver's points: a payout, or an award taken back.
// Exactly one of the two is set.
type Operation struct {
	At     time.Time
	Payout *Payout
	Void   *Award
}

// Operations merges payouts and taken-back awards, newest first.
func Operations(awards []Award, payouts []Payout) []Operation {
	out := []Operation{}
	for i := range payouts {
		out = append(out, Operation{At: payouts[i].CreatedAt, Payout: &payouts[i]})
	}
	for i := range awards {
		if awards[i].Void != nil {
			out = append(out, Operation{At: awards[i].Void.At, Void: &awards[i]})
		}
	}
	slices.SortStableFunc(out, func(a, b Operation) int { return b.At.Compare(a.At) })
	return out
}

// Page cuts one page out of a list. page counts from 1.
func Page[T any](list []T, page, limit int) (items []T, more bool) {
	from := min((page-1)*limit, len(list))
	to := min(from+limit, len(list))
	return list[from:to], to < len(list)
}
