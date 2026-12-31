// Package server wires the HTTP router and middleware.
package server

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	httperr "github.com/shalarasgar/carpool-backend/internal/http/errors"
	"github.com/shalarasgar/carpool-backend/internal/http/handlers"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
	"github.com/shalarasgar/carpool-backend/internal/service"
)

// Deps are the dependencies of the HTTP server.
type Deps struct {
	Logger     *slog.Logger
	Health     *service.Health
	Auth       *service.Auth
	Gateway    *service.Gateway
	AdminToken string
	DevMode    bool
	// TrustProxy takes the client address from X-Forwarded-For. Set it only
	// when the API is reachable through a reverse proxy and nothing else.
	TrustProxy bool

	// Product API. When Profiles is nil the product routes are not mounted.
	JWTSecret string
	Users     middleware.UserChecker
	Profiles  *service.Profiles
	Trips     *service.Trips
	Bookings  *service.Bookings
	// PushTokens mounts device registration. Nil leaves the routes out.
	PushTokens *service.PushTokens
	// Moderation mounts blocks and reports, and their admin routes. Nil leaves them out.
	Moderation *service.Moderation
	// Admin mounts the admin panel's dashboard and account pages. Nil leaves them out.
	Admin *service.Admin
	// AppVersions mounts the public update check, the 426 gate for builds that must
	// update, and its admin page (admin role). Nil leaves all three out.
	AppVersions *service.AppVersions
	// Broadcasts mounts the admin news broadcasts (admin role). Nil leaves them out.
	Broadcasts *service.Broadcasts
	// Bonuses mounts the drivers' points programme: its admin pages (admin role), the
	// driver's own points and the trip locations. Nil leaves them out.
	Bonuses *service.Bonuses
	// Analytics mounts the admin activity report. Nil leaves it out.
	Analytics *service.Analytics
	// Staff mounts panel sign-in, staff accounts and the audit log, and admits staff
	// sessions next to AdminToken. Nil leaves only AdminToken.
	Staff *service.Staff
	// StaffLoginLimiter caps sign-in attempts per client address. Nil uses 10 per 15 min.
	StaffLoginLimiter middleware.Limiter
	// Activity counts the users of authenticated requests (counts only). Nil counts nothing.
	Activity middleware.ActivityRecorder
	Limiter  middleware.Limiter
	MediaDir string
}

// NewRouter returns the application router.
func NewRouter(deps Deps) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	r := chi.NewRouter()
	if deps.TrustProxy {
		r.Use(middleware.ForwardedFor)
	}
	r.Use(middleware.RequestID)
	r.Use(middleware.Logger(logger))
	r.Use(middleware.Recover(logger))
	if deps.AppVersions != nil {
		r.Use(middleware.AppVersionGate(deps.AppVersions))
	}
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		httperr.Write(w, http.StatusNotFound, "NOT_FOUND", "Resource not found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		httperr.Write(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
	})

	mountPublic(r, deps, logger)
	if deps.hasAdmin() {
		r.Route("/admin/v1", func(r chi.Router) { mountAdminAPI(r, deps, logger) })
	}
	if deps.Profiles != nil {
		mountProduct(r, deps, logger)
	}
	return r
}

// mountPublic registers the routes without a user session: health, sign-in, the update
// check and the SMS gateway's own API.
func mountPublic(r chi.Router, deps Deps, logger *slog.Logger) {
	if deps.AppVersions != nil {
		// No session: the app asks before sign-in, and a blocked build must still get the answer.
		av := handlers.AppVersion{Logger: logger, Service: deps.AppVersions}
		r.Get("/v1/app/version", av.Check)
	}
	health := handlers.Health{Logger: logger, Checker: deps.Health}
	r.Get("/healthz", health.Live)
	r.Get("/readyz", health.Ready)

	if deps.Auth != nil {
		authH := handlers.Auth{Logger: logger, Service: deps.Auth, DevMode: deps.DevMode}
		r.Post("/v1/auth/request-otp", authH.RequestOTP)
		r.Post("/v1/auth/verify-otp", authH.VerifyOTP)
		r.Post("/v1/auth/refresh", authH.Refresh)
		r.Post("/v1/auth/logout", authH.Logout)
	}
	if deps.Gateway != nil {
		gw := handlers.Gateway{Logger: logger, Service: deps.Gateway}
		r.Route("/gateway/v1", func(r chi.Router) {
			r.Use(middleware.GatewayAuth(deps.Gateway))
			r.Get("/pending", gw.Pending)
			r.Post("/report", gw.Report)
			r.Post("/sending", gw.Sending)
			r.Post("/heartbeat", gw.Heartbeat)
		})
	}
}

// hasAdmin reports whether any admin service is set, so /admin/v1 is mounted.
func (d Deps) hasAdmin() bool {
	return d.Gateway != nil || d.Moderation != nil || d.Admin != nil || d.Analytics != nil || d.Staff != nil ||
		d.Broadcasts != nil || d.AppVersions != nil || d.Bonuses != nil
}
