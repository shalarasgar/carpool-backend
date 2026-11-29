package handlers

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/shalarasgar/carpool-backend/internal/broadcast"
	httperr "github.com/shalarasgar/carpool-backend/internal/http/errors"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
	"github.com/shalarasgar/carpool-backend/internal/service"
	"github.com/shalarasgar/carpool-backend/internal/smsqueue"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

// AdminBroadcasts serves the panel's news broadcasts. Every route needs the admin role.
type AdminBroadcasts struct {
	Logger  *slog.Logger
	Service *service.Broadcasts
	Audit   AuditRecorder
}

// broadcastRequest is the editable part of a broadcast. time_of_day is "HH:MM" in the
// app's time zone; repeat_days are ISO weekdays (1 Monday ... 7 Sunday), empty for a
// one-off. send_late defaults to true.
type broadcastRequest struct {
	TitleTK      string     `json:"title_tk"`
	BodyTK       string     `json:"body_tk"`
	TitleRU      string     `json:"title_ru"`
	BodyRU       string     `json:"body_ru"`
	TitleEN      string     `json:"title_en"`
	BodyEN       string     `json:"body_en"`
	Segment      string     `json:"segment"`
	LocationID   string     `json:"location_id"`
	InactiveDays int        `json:"inactive_days"`
	Target       string     `json:"target"`
	TargetFromID string     `json:"target_from_id"`
	TargetToID   string     `json:"target_to_id"`
	RepeatDays   []int      `json:"repeat_days"`
	SendAt       *time.Time `json:"send_at"`
	TimeOfDay    string     `json:"time_of_day"`
	EndsAt       *time.Time `json:"ends_at"`
	SendLate     *bool      `json:"send_late"`
	// CapHours defaults to broadcast.DefaultCapHours; 0 turns the cap off.
	CapHours *int `json:"cap_hours"`
}

func capHours(v *int) int {
	if v == nil {
		return broadcast.DefaultCapHours
	}
	return *v
}

func (b broadcastRequest) draft() (broadcast.Draft, error) {
	days, ok := broadcast.WeekdaysOf(b.RepeatDays)
	if !ok {
		return broadcast.Draft{}, &broadcast.FieldError{Field: "repeat_days", Reason: "unknown"}
	}
	minutes := 0
	if days != 0 {
		var h, m int
		if _, err := fmt.Sscanf(b.TimeOfDay, "%d:%d", &h, &m); err != nil || len(b.TimeOfDay) != 5 ||
			h < 0 || h > 23 || m < 0 || m > 59 {
			return broadcast.Draft{}, &broadcast.FieldError{Field: "time_of_day", Reason: "format"}
		}
		minutes = h*60 + m
	}
	sendLate := b.SendLate == nil || *b.SendLate
	return broadcast.Draft{
		Texts: broadcast.Texts{TitleTK: b.TitleTK, BodyTK: b.BodyTK, TitleRU: b.TitleRU, BodyRU: b.BodyRU,
			TitleEN: b.TitleEN, BodyEN: b.BodyEN},
		Audience: broadcast.Audience{Segment: broadcast.Segment(b.Segment), LocationID: b.LocationID,
			InactiveDays: b.InactiveDays, CapHours: capHours(b.CapHours)},
		Target:       broadcast.Target(b.Target),
		TargetFromID: b.TargetFromID,
		TargetToID:   b.TargetToID,
		Schedule:     broadcast.Schedule{Days: days, SendAt: b.SendAt, TimeOfDay: minutes, EndsAt: b.EndsAt},
		SendLate:     sendLate,
	}, nil
}

type broadcastRunDTO struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"`
	ScheduledFor time.Time `json:"scheduled_for"`
	RanAt        time.Time `json:"ran_at"`
	SkippedRuns  int       `json:"skipped_runs"`
	Recipients   int       `json:"recipients"`
	Delivered    int       `json:"delivered"`
	Viewed       int       `json:"viewed"`
	TestedBy     string    `json:"tested_by,omitempty"`
}

func toBroadcastRun(r broadcast.Run) broadcastRunDTO {
	return broadcastRunDTO{ID: r.ID, Status: string(r.Status), ScheduledFor: r.ScheduledFor, RanAt: r.RanAt,
		SkippedRuns: r.SkippedRuns, Recipients: r.Recipients, Delivered: r.Delivered, Viewed: r.Viewed, TestedBy: r.TestedBy}
}

type broadcastDTO struct {
	ID            string           `json:"id"`
	Status        string           `json:"status"`
	TitleTK       string           `json:"title_tk"`
	BodyTK        string           `json:"body_tk"`
	TitleRU       string           `json:"title_ru"`
	BodyRU        string           `json:"body_ru"`
	TitleEN       string           `json:"title_en"`
	BodyEN        string           `json:"body_en"`
	Segment       string           `json:"segment"`
	LocationID    string           `json:"location_id,omitempty"`
	InactiveDays  int              `json:"inactive_days,omitempty"`
	CapHours      int              `json:"cap_hours"`
	Target        string           `json:"target"`
	TargetFromID  string           `json:"target_from_id,omitempty"`
	TargetToID    string           `json:"target_to_id,omitempty"`
	RepeatDays    []int            `json:"repeat_days"`
	SendAt        *time.Time       `json:"send_at"`
	TimeOfDay     string           `json:"time_of_day,omitempty"`
	EndsAt        *time.Time       `json:"ends_at"`
	SendLate      bool             `json:"send_late"`
	NextRunAt     *time.Time       `json:"next_run_at"`
	CreatedByName string           `json:"created_by_name"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
	LastRun       *broadcastRunDTO `json:"last_run"`
}

func toBroadcast(b broadcast.Broadcast) broadcastDTO {
	d := broadcastDTO{ID: b.ID, Status: string(b.Status),
		TitleTK: b.Texts.TitleTK, BodyTK: b.Texts.BodyTK, TitleRU: b.Texts.TitleRU, BodyRU: b.Texts.BodyRU,
		TitleEN: b.Texts.TitleEN, BodyEN: b.Texts.BodyEN,
		Segment: string(b.Audience.Segment), LocationID: b.Audience.LocationID, InactiveDays: b.Audience.InactiveDays,
		CapHours: b.Audience.CapHours,
		Target:   string(b.Target), TargetFromID: b.TargetFromID, TargetToID: b.TargetToID,
		RepeatDays: b.Schedule.Days.ISO(), SendAt: b.Schedule.SendAt, EndsAt: b.Schedule.EndsAt,
		SendLate: b.SendLate, NextRunAt: b.NextRunAt, CreatedByName: b.CreatedByName,
		CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt}
	if b.Schedule.Recurring() {
		d.TimeOfDay = fmt.Sprintf("%02d:%02d", b.Schedule.TimeOfDay/60, b.Schedule.TimeOfDay%60)
	}
	if b.LastRun != nil {
		r := toBroadcastRun(*b.LastRun)
		d.LastRun = &r
	}
	return d
}

func writeBroadcastErr(w http.ResponseWriter, logger *slog.Logger, err error) {
	var field *broadcast.FieldError
	switch {
	case errors.As(err, &field):
		httperr.WriteJSON(w, http.StatusUnprocessableEntity, httperr.Envelope{Error: httperr.Body{
			Code: "VALIDATION_ERROR", Message: "Invalid " + field.Field,
			Field: field.Field, Details: map[string]string{"reason": field.Reason},
		}})
	case errors.Is(err, broadcast.ErrNotFound):
		httperr.Write(w, http.StatusNotFound, "NOT_FOUND", "Resource not found")
	case errors.Is(err, broadcast.ErrUserNotFound):
		httperr.Write(w, http.StatusNotFound, "USER_NOT_FOUND", "No account uses this phone number")
	case errors.Is(err, broadcast.ErrState):
		httperr.Write(w, http.StatusConflict, "BROADCAST_STATE", "The broadcast's status does not allow this")
	default:
		if logger != nil {
			logger.Error("broadcast request failed", "err", err)
		}
		httperr.Write(w, http.StatusInternalServerError, "INTERNAL", "Internal server error")
	}
}

func (h AdminBroadcasts) record(r *http.Request, action string, b broadcast.Broadcast) {
	audit(h.Audit, r, staff.Entry{Action: action, Target: b.ID, Note: b.Texts.TitleTK})
}

// List: ?status=&page=&limit= → {items, has_more}, newest first.
func (h AdminBroadcasts) List(w http.ResponseWriter, r *http.Request) {
	list, more, err := h.Service.List(r.Context(), r.URL.Query().Get("status"), queryInt(r, "page", 1), queryInt(r, "limit", 20))
	if err != nil {
		writeBroadcastErr(w, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, listResponse[broadcastDTO]{Items: mapList(list, toBroadcast), HasMore: more})
}

// Get returns one broadcast.
func (h AdminBroadcasts) Get(w http.ResponseWriter, r *http.Request) {
	b, err := h.Service.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeBroadcastErr(w, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, toBroadcast(b))
}

// Create: broadcastRequest → 201 draft.
func (h AdminBroadcasts) Create(w http.ResponseWriter, r *http.Request) {
	var body broadcastRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	d, err := body.draft()
	if err == nil {
		var b broadcast.Broadcast
		if b, err = h.Service.Create(r.Context(), middleware.StaffFrom(r.Context()), d); err == nil {
			h.record(r, staff.ActionBroadcastCreate, b)
			httperr.WriteJSON(w, http.StatusCreated, toBroadcast(b))
			return
		}
	}
	writeBroadcastErr(w, h.Logger, err)
}

// Update: broadcastRequest → broadcast. A scheduled broadcast is rescheduled.
func (h AdminBroadcasts) Update(w http.ResponseWriter, r *http.Request) {
	var body broadcastRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	d, err := body.draft()
	if err == nil {
		var b broadcast.Broadcast
		if b, err = h.Service.Update(r.Context(), chi.URLParam(r, "id"), d); err == nil {
			h.record(r, staff.ActionBroadcastUpdate, b)
			httperr.WriteJSON(w, http.StatusOK, toBroadcast(b))
			return
		}
	}
	writeBroadcastErr(w, h.Logger, err)
}

func (h AdminBroadcasts) transition(action string,
	f func(*service.Broadcasts, *http.Request, string) (broadcast.Broadcast, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := f(h.Service, r, chi.URLParam(r, "id"))
		if err != nil {
			writeBroadcastErr(w, h.Logger, err)
			return
		}
		h.record(r, action, b)
		httperr.WriteJSON(w, http.StatusOK, toBroadcast(b))
	}
}

// Launch schedules a draft → broadcast.
func (h AdminBroadcasts) Launch() http.HandlerFunc {
	return h.transition(staff.ActionBroadcastLaunch, func(s *service.Broadcasts, r *http.Request, id string) (broadcast.Broadcast, error) {
		return s.Launch(r.Context(), id)
	})
}

// Pause stops a scheduled broadcast → broadcast.
func (h AdminBroadcasts) Pause() http.HandlerFunc {
	return h.transition(staff.ActionBroadcastPause, func(s *service.Broadcasts, r *http.Request, id string) (broadcast.Broadcast, error) {
		return s.Pause(r.Context(), id)
	})
}

// Resume schedules a paused broadcast from now → broadcast.
func (h AdminBroadcasts) Resume() http.HandlerFunc {
	return h.transition(staff.ActionBroadcastResume, func(s *service.Broadcasts, r *http.Request, id string) (broadcast.Broadcast, error) {
		return s.Resume(r.Context(), id)
	})
}

// Cancel stops a broadcast for good → broadcast.
func (h AdminBroadcasts) Cancel() http.HandlerFunc {
	return h.transition(staff.ActionBroadcastCancel, func(s *service.Broadcasts, r *http.Request, id string) (broadcast.Broadcast, error) {
		return s.Cancel(r.Context(), id)
	})
}

// Delete removes a draft → 204.
func (h AdminBroadcasts) Delete(w http.ResponseWriter, r *http.Request) {
	b, err := h.Service.Delete(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeBroadcastErr(w, h.Logger, err)
		return
	}
	h.record(r, staff.ActionBroadcastDelete, b)
	w.WriteHeader(http.StatusNoContent)
}

// Runs: ?page=&limit= → {items, has_more}, newest first, test sends included.
func (h AdminBroadcasts) Runs(w http.ResponseWriter, r *http.Request) {
	list, more, err := h.Service.Runs(r.Context(), chi.URLParam(r, "id"), queryInt(r, "page", 1), queryInt(r, "limit", 20))
	if err != nil {
		writeBroadcastErr(w, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, listResponse[broadcastRunDTO]{Items: mapList(list, toBroadcastRun), HasMore: more})
}

// Audience: {segment, location_id?, inactive_days?, cap_hours?} → {recipients, with_push, limited}.
func (h AdminBroadcasts) Audience(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Segment      string `json:"segment"`
		LocationID   string `json:"location_id"`
		InactiveDays int    `json:"inactive_days"`
		CapHours     *int   `json:"cap_hours"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	s, err := h.Service.Audience(r.Context(), broadcast.Audience{Segment: broadcast.Segment(body.Segment),
		LocationID: body.LocationID, InactiveDays: body.InactiveDays, CapHours: capHours(body.CapHours)})
	if err != nil {
		writeBroadcastErr(w, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, map[string]int{"recipients": s.Recipients, "with_push": s.WithPush, "limited": s.Limited})
}

// Test: {phone} → 201 run. The number is masked in the audit log.
func (h AdminBroadcasts) Test(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone string `json:"phone"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	id := chi.URLParam(r, "id")
	run, err := h.Service.Test(r.Context(), middleware.StaffFrom(r.Context()), id, body.Phone)
	if err != nil {
		writeBroadcastErr(w, h.Logger, err)
		return
	}
	audit(h.Audit, r, staff.Entry{Action: staff.ActionBroadcastTest, Target: id, Note: smsqueue.MaskPhone(body.Phone)})
	httperr.WriteJSON(w, http.StatusCreated, toBroadcastRun(run))
}

// Locations lists the places a broadcast can target.
func (h AdminBroadcasts) Locations(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.Locations(r.Context())
	if err != nil {
		writeBroadcastErr(w, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, map[string]any{"items": mapList(list, toLocation)})
}
