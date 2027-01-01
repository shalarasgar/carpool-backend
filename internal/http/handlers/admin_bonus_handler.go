package handlers

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/shalarasgar/carpool-backend/internal/bonus"
	httperr "github.com/shalarasgar/carpool-backend/internal/http/errors"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
	"github.com/shalarasgar/carpool-backend/internal/ride"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

// AdminBonus serves the panel's points programme. Every route needs the admin role.
type AdminBonus struct {
	Logger  *slog.Logger
	Service adminBonusService
	Audit   AuditRecorder
}

// Drivers serves GET /admin/v1/bonus/drivers?q=&page=&limit=.
func (h AdminBonus) Drivers(w http.ResponseWriter, r *http.Request) {
	list, more, err := h.Service.Drivers(r.Context(), ride.UserQuery{Text: r.URL.Query().Get("q")},
		queryInt(r, "page", 1), queryInt(r, "limit", 20))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, listResponse[bonusDriverDTO]{Items: mapList(list, toBonusDriver), HasMore: more})
}

// Driver serves GET /admin/v1/bonus/drivers/{id}.
func (h AdminBonus) Driver(w http.ResponseWriter, r *http.Request) {
	d, err := h.Service.Driver(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, toBonusDriver(d))
}

// Enroll serves POST /admin/v1/bonus/drivers: {phone, note?} → 201 driver.
func (h AdminBonus) Enroll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone string `json:"phone"`
		Note  string `json:"note"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	d, err := h.Service.Enroll(r.Context(), middleware.StaffFrom(r.Context()), body.Phone, body.Note)
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	audit(h.Audit, r, staff.Entry{Action: staff.ActionBonusEnroll, TargetUserID: d.UserID, Target: d.ID})
	httperr.WriteJSON(w, http.StatusCreated, toBonusDriver(d))
}

// UpdateDriver serves PATCH /admin/v1/bonus/drivers/{id}: {note?, active?} → driver.
func (h AdminBonus) UpdateDriver(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note   *string `json:"note"`
		Active *bool   `json:"active"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	d, err := h.Service.UpdateDriver(r.Context(), chi.URLParam(r, "id"), bonus.DriverUpdate{Note: body.Note, Active: body.Active})
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	audit(h.Audit, r, staff.Entry{Action: staff.ActionBonusUpdate, TargetUserID: d.UserID, Target: d.ID,
		Note: fmt.Sprintf("active: %t", d.Active)})
	httperr.WriteJSON(w, http.StatusOK, toBonusDriver(d))
}

// Trips serves GET /admin/v1/bonus/drivers/{id}/trips?filter=pending|suspicious&page=&limit=.
func (h AdminBonus) Trips(w http.ResponseWriter, r *http.Request) {
	list, more, err := h.Service.Trips(r.Context(), chi.URLParam(r, "id"), bonus.TripFilter(r.URL.Query().Get("filter")),
		queryInt(r, "page", 1), queryInt(r, "limit", 20))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, listResponse[adminBonusTripDTO]{Items: mapList(list, toAdminBonusTrip), HasMore: more})
}

// Passengers serves GET /admin/v1/bonus/drivers/{id}/passengers?page=&limit=.
func (h AdminBonus) Passengers(w http.ResponseWriter, r *http.Request) {
	list, more, err := h.Service.Passengers(r.Context(), chi.URLParam(r, "id"), queryInt(r, "page", 1), queryInt(r, "limit", 20))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, listResponse[bonusRiderSumDTO]{Items: mapList(list, toBonusRiderSum), HasMore: more})
}

// Operations serves GET /admin/v1/bonus/drivers/{id}/operations?page=&limit=.
func (h AdminBonus) Operations(w http.ResponseWriter, r *http.Request) {
	list, more, err := h.Service.Operations(r.Context(), chi.URLParam(r, "id"), queryInt(r, "page", 1), queryInt(r, "limit", 20))
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, listResponse[bonusOperationDTO]{Items: mapList(list, toBonusOperation), HasMore: more})
}

// Pay serves POST /admin/v1/bonus/drivers/{id}/payouts: {points, request_id} → payout. It
// answers 201, or 200 when the request id was recorded before.
func (h AdminBonus) Pay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Points    int    `json:"points"`
		RequestID string `json:"request_id"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	id := chi.URLParam(r, "id")
	p, repeated, err := h.Service.Pay(r.Context(), middleware.StaffFrom(r.Context()),
		bonus.PayoutInput{DriverID: id, RequestID: body.RequestID, Points: body.Points})
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	if repeated {
		httperr.WriteJSON(w, http.StatusOK, toBonusPayout(p))
		return
	}
	audit(h.Audit, r, staff.Entry{Action: staff.ActionBonusPayout, Target: id,
		Note: fmt.Sprintf("%d points, %d %s", p.Points, p.Amount, p.Currency)})
	httperr.WriteJSON(w, http.StatusCreated, toBonusPayout(p))
}

// Confirm serves POST /admin/v1/bonus/awards/{id}/confirm → driver with the new balance.
func (h AdminBonus) Confirm(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	d, changed, err := h.Service.Confirm(r.Context(), middleware.StaffFrom(r.Context()), id)
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	if changed {
		audit(h.Audit, r, staff.Entry{Action: staff.ActionBonusConfirm, TargetUserID: d.UserID, Target: id})
	}
	httperr.WriteJSON(w, http.StatusOK, toBonusDriver(d))
}

// Void serves POST /admin/v1/bonus/awards/{id}/void: {reason} → driver with the new balance.
func (h AdminBonus) Void(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	id := chi.URLParam(r, "id")
	d, changed, err := h.Service.Void(r.Context(), middleware.StaffFrom(r.Context()), id, body.Reason)
	if err != nil {
		writeRideErr(w, r, h.Logger, err)
		return
	}
	if changed {
		audit(h.Audit, r, staff.Entry{Action: staff.ActionBonusVoid, TargetUserID: d.UserID, Target: id, Note: body.Reason})
	}
	httperr.WriteJSON(w, http.StatusOK, toBonusDriver(d))
}
