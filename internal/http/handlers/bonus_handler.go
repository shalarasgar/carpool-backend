package handlers

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/shalarasgar/carpool-backend/internal/bonus"
	httperr "github.com/shalarasgar/carpool-backend/internal/http/errors"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
)

// Bonus serves the points programme to the app: a driver's own points, and the locations
// participants send at the start and the end of a trip that earns them.
type Bonus struct {
	Logger  *slog.Logger
	Service bonusService
}

// Mine serves GET /v1/me/bonus. A user outside the programme gets {"enrolled": false}.
func (h Bonus) Mine(w http.ResponseWriter, r *http.Request) {
	d, ok, err := h.Service.Mine(r.Context(), middleware.UserFrom(r.Context()))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	if !ok {
		httperr.WriteJSON(w, http.StatusOK, map[string]any{"enrolled": false})
		return
	}
	httperr.WriteJSON(w, http.StatusOK, map[string]any{
		"enrolled": true, "active": d.Active, "balance": d.Balance.Available(), "earned": d.Balance.Earned,
		"paid": d.Balance.Paid, "pending": d.Balance.Pending, "points_per_passenger": bonus.PointsPerPassenger,
	})
}

// History serves GET /v1/me/bonus/history?page=&limit=.
func (h Bonus) History(w http.ResponseWriter, r *http.Request) {
	list, more, err := h.Service.MyHistory(r.Context(), middleware.UserFrom(r.Context()),
		queryInt(r, "page", 1), queryInt(r, "limit", 20))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, listResponse[bonusHistoryDTO]{Items: mapList(list, toBonusHistory), HasMore: more})
}

// Trip serves GET /v1/me/bonus/trips/{id}: the trip and the points of each passenger.
func (h Bonus) Trip(w http.ResponseWriter, r *http.Request) {
	t, err := h.Service.MyTrip(r.Context(), middleware.UserFrom(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, map[string]any{"trip": toBonusTrip(t), "passengers": mapList(t.Awards, toBonusRider)})
}

// CheckinState serves GET /v1/trips/{id}/checkin → {required, start_done, end_done}.
func (h Bonus) CheckinState(w http.ResponseWriter, r *http.Request) {
	s, err := h.Service.CheckinState(r.Context(), middleware.UserFrom(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, map[string]any{
		"required": s.Required, "start_done": s.StartDone, "end_done": s.EndDone,
	})
}

// PassengerCheckins serves GET /v1/me/checkins → {due: [{trip_id, stage}], upcoming: [trip_id]}.
func (h Bonus) PassengerCheckins(w http.ResponseWriter, r *http.Request) {
	c, err := h.Service.PassengerCheckins(r.Context(), middleware.UserFrom(r.Context()))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, map[string]any{"due": mapList(c.Due, toDueCheckin), "upcoming": c.Upcoming})
}

type checkinRequest struct {
	Stage      string    `json:"stage"`
	Latitude   *float64  `json:"latitude"`
	Longitude  *float64  `json:"longitude"`
	AccuracyM  float64   `json:"accuracy_m"`
	Mocked     bool      `json:"mocked"`
	RecordedAt time.Time `json:"recorded_at"`
}

// Checkin serves POST /v1/trips/{id}/checkin → 204.
func (h Bonus) Checkin(w http.ResponseWriter, r *http.Request) {
	var body checkinRequest
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Latitude == nil || body.Longitude == nil {
		writeRideErr(w, r, h.Logger, &bonus.FieldError{Field: "latitude", Reason: "required"})
		return
	}
	err := h.Service.Checkin(r.Context(), middleware.UserFrom(r.Context()), chi.URLParam(r, "id"), bonus.Checkin{
		Stage: bonus.Stage(body.Stage), Latitude: *body.Latitude, Longitude: *body.Longitude,
		AccuracyM: body.AccuracyM, Mocked: body.Mocked, RecordedAt: body.RecordedAt,
	})
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
