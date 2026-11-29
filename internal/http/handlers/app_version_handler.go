package handlers

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/shalarasgar/carpool-backend/internal/appversion"
	httperr "github.com/shalarasgar/carpool-backend/internal/http/errors"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
	"github.com/shalarasgar/carpool-backend/internal/service"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

// AppVersion serves the app update policy: the public check the app makes at start,
// and the admin page that sets it.
type AppVersion struct {
	Logger  *slog.Logger
	Service *service.AppVersions
	Audit   AuditRecorder
}

func writeAppVersionErr(w http.ResponseWriter, logger *slog.Logger, err error) {
	var field *appversion.FieldError
	switch {
	case errors.As(err, &field):
		httperr.WriteJSON(w, http.StatusUnprocessableEntity, httperr.Envelope{Error: httperr.Body{
			Code: "VALIDATION_ERROR", Message: "Invalid " + field.Field,
			Field: field.Field, Details: map[string]string{"reason": field.Reason},
		}})
	case errors.Is(err, appversion.ErrNotFound):
		httperr.Write(w, http.StatusNotFound, "NOT_FOUND", "Resource not found")
	default:
		if logger != nil {
			logger.Error("app version request failed", "err", err)
		}
		httperr.Write(w, http.StatusInternalServerError, "INTERNAL", "Internal server error")
	}
}

// Check serves GET /v1/app/version?platform=android&build=12 without a session:
// {platform, build, latest_build, min_build, update (none|optional|required),
// store_url, message}. message is in the Accept-Language, empty for the app's own text.
func (h AppVersion) Check(w http.ResponseWriter, r *http.Request) {
	platform := r.URL.Query().Get("platform")
	build := queryInt(r, "build", 0)
	p, update, err := h.Service.Check(r.Context(), platform, build)
	if err != nil {
		writeAppVersionErr(w, h.Logger, err)
		return
	}
	// Clients poll this at every start; a minute of caching is harmless.
	w.Header().Set("Cache-Control", "private, max-age=60")
	httperr.WriteJSON(w, http.StatusOK, map[string]any{
		"platform": string(p.Platform), "build": build, "latest_build": p.LatestBuild, "min_build": p.MinBuild,
		"update": string(update), "store_url": p.StoreURL, "message": p.Message(locale(r)),
	})
}

type appVersionDTO struct {
	Platform    string    `json:"platform"`
	LatestBuild int       `json:"latest_build"`
	MinBuild    int       `json:"min_build"`
	StoreURL    string    `json:"store_url"`
	MessageTK   string    `json:"message_tk"`
	MessageRU   string    `json:"message_ru"`
	MessageEN   string    `json:"message_en"`
	UpdatedAt   time.Time `json:"updated_at"`
	UpdatedBy   string    `json:"updated_by,omitempty"`
}

func toAppVersion(p appversion.Policy) appVersionDTO {
	return appVersionDTO{Platform: string(p.Platform), LatestBuild: p.LatestBuild, MinBuild: p.MinBuild,
		StoreURL: p.StoreURL, MessageTK: p.MessageTK, MessageRU: p.MessageRU, MessageEN: p.MessageEN,
		UpdatedAt: p.UpdatedAt, UpdatedBy: p.UpdatedBy}
}

// List serves GET /admin/v1/app-versions → {items}.
func (h AppVersion) List(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.List(r.Context())
	if err != nil {
		writeAppVersionErr(w, h.Logger, err)
		return
	}
	httperr.WriteJSON(w, http.StatusOK, map[string]any{"items": mapList(list, toAppVersion)})
}

// Save serves PUT /admin/v1/app-versions/{platform}:
// {latest_build, min_build, store_url, message_tk, message_ru, message_en} → policy.
func (h AppVersion) Save(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LatestBuild int    `json:"latest_build"`
		MinBuild    int    `json:"min_build"`
		StoreURL    string `json:"store_url"`
		MessageTK   string `json:"message_tk"`
		MessageRU   string `json:"message_ru"`
		MessageEN   string `json:"message_en"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	platform := appversion.Platform(chi.URLParam(r, "platform"))
	if !platform.Valid() {
		writeAppVersionErr(w, h.Logger, appversion.ErrNotFound)
		return
	}
	before, after, err := h.Service.Save(r.Context(), middleware.StaffFrom(r.Context()), appversion.Policy{
		Platform: platform, LatestBuild: body.LatestBuild, MinBuild: body.MinBuild, StoreURL: body.StoreURL,
		MessageTK: body.MessageTK, MessageRU: body.MessageRU, MessageEN: body.MessageEN,
	})
	if err != nil {
		writeAppVersionErr(w, h.Logger, err)
		return
	}
	audit(h.Audit, r, staff.Entry{Action: staff.ActionAppVersionUpdate, Target: string(platform),
		Note: fmt.Sprintf("%s: min %d → %d, latest %d → %d", platform, before.MinBuild, after.MinBuild,
			before.LatestBuild, after.LatestBuild)})
	httperr.WriteJSON(w, http.StatusOK, toAppVersion(after))
}
