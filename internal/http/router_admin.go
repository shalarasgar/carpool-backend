package server

import (
	"log/slog"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/shalarasgar/carpool-backend/internal/http/handlers"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
)

// Sign-in attempts per client address when Deps.StaffLoginLimiter is nil.
const (
	staffLoginMax    = 10
	staffLoginWindow = 15 * time.Minute
)

// mountAdminAPI registers /admin/v1: the panel sign-in, then the pages behind StaffAuth.
func mountAdminAPI(r chi.Router, deps Deps, logger *slog.Logger) {
	// Interfaces stay nil (not typed nil) when there is no staff service.
	var sessions middleware.StaffAuthenticator
	var rec handlers.AuditRecorder
	if deps.Staff != nil {
		sessions, rec = deps.Staff, deps.Staff
		limiter := deps.StaffLoginLimiter
		if limiter == nil {
			limiter = &middleware.WindowLimiter{Max: staffLoginMax, Window: staffLoginWindow}
		}
		h := handlers.StaffHandler{Logger: logger, Service: deps.Staff}
		r.With(middleware.LimitByIP(limiter)).Post("/auth/login", h.Login)
	}
	r.Group(func(r chi.Router) {
		r.Use(middleware.StaffAuth(deps.AdminToken, sessions))
		mountAdmin(r, deps, logger, rec)
	})
}

// mountAdmin registers the panel routes. Moderators get the read pages, reports and
// bans; account deletion, gateways, staff, the audit log, broadcasts, the app update policy
// and the points programme need the admin role.
func mountAdmin(r chi.Router, deps Deps, logger *slog.Logger, rec handlers.AuditRecorder) {
	if deps.Staff != nil {
		h := handlers.StaffHandler{Logger: logger, Service: deps.Staff}
		r.Post("/auth/logout", h.Logout)
		r.Get("/me", h.Me)
		r.Post("/me/password", h.ChangePassword)
	}
	users := handlers.AdminUsers{Logger: logger, Moderation: deps.Moderation, Profiles: deps.Profiles, Audit: rec}
	if deps.Moderation != nil {
		r.Get("/reports", users.Reports)
		r.Post("/reports/{id}/resolve", users.ResolveReport)
		r.Post("/users/{id}/block", users.BlockUser)
		r.Post("/users/{id}/unblock", users.UnblockUser)
	}
	if deps.Admin != nil {
		panel := handlers.AdminPanel{Logger: logger, Service: deps.Admin}
		r.Get("/overview", panel.Overview)
		r.Get("/users", panel.Users)
		r.Get("/users/{id}", panel.User)
		r.Get("/users/{id}/trips", panel.UserTrips)
		r.Get("/users/{id}/bookings", panel.UserBookings)
		r.Get("/users/{id}/reviews", panel.UserReviews)
	}
	if deps.Analytics != nil {
		stats := handlers.Analytics{Logger: logger, Service: deps.Analytics}
		r.Get("/analytics/activity", stats.Activity)
	}
	r.Group(func(r chi.Router) {
		r.Use(middleware.RequireAdmin)
		if deps.Moderation != nil && deps.Profiles != nil {
			r.Post("/users/delete", users.DeleteAccount)
		}
		mountAdminTeam(r, deps, logger, rec)
		mountAdminNews(r, deps, logger, rec)
		mountAdminBonus(r, deps, logger, rec)
	})
}

// mountAdminTeam registers the admin-only SMS gateways, staff accounts and audit log.
func mountAdminTeam(r chi.Router, deps Deps, logger *slog.Logger, rec handlers.AuditRecorder) {
	if deps.Gateway != nil {
		admin := handlers.Admin{Logger: logger, Service: deps.Gateway, Audit: rec}
		r.Post("/gateways", admin.CreateGateway)
		r.Get("/gateways", admin.ListGateways)
		r.Post("/gateways/{id}/revoke", admin.RevokeGateway)
		r.Get("/sms/stats", admin.Stats)
	}
	if deps.Staff != nil {
		h := handlers.StaffHandler{Logger: logger, Service: deps.Staff}
		r.Get("/staff", h.List)
		r.Post("/staff", h.Create)
		r.Patch("/staff/{id}", h.Update)
		r.Post("/staff/{id}/password", h.ResetPassword)
		r.Get("/audit", h.Audit)
	}
}

// mountAdminNews registers the admin-only app update policy and news broadcasts.
func mountAdminNews(r chi.Router, deps Deps, logger *slog.Logger, rec handlers.AuditRecorder) {
	if deps.AppVersions != nil {
		av := handlers.AppVersion{Logger: logger, Service: deps.AppVersions, Audit: rec}
		r.Get("/app-versions", av.List)
		r.Put("/app-versions/{platform}", av.Save)
	}
	if deps.Broadcasts == nil {
		return
	}
	b := handlers.AdminBroadcasts{Logger: logger, Service: deps.Broadcasts, Audit: rec}
	r.Get("/locations", b.Locations)
	r.Get("/broadcasts", b.List)
	r.Post("/broadcasts", b.Create)
	r.Post("/broadcasts/audience", b.Audience)
	r.Get("/broadcasts/{id}", b.Get)
	r.Put("/broadcasts/{id}", b.Update)
	r.Delete("/broadcasts/{id}", b.Delete)
	r.Post("/broadcasts/{id}/launch", b.Launch())
	r.Post("/broadcasts/{id}/pause", b.Pause())
	r.Post("/broadcasts/{id}/resume", b.Resume())
	r.Post("/broadcasts/{id}/cancel", b.Cancel())
	r.Post("/broadcasts/{id}/test", b.Test)
	r.Get("/broadcasts/{id}/runs", b.Runs)
}

// mountAdminBonus registers the admin-only points programme of drivers.
func mountAdminBonus(r chi.Router, deps Deps, logger *slog.Logger, rec handlers.AuditRecorder) {
	if deps.Bonuses == nil {
		return
	}
	b := handlers.AdminBonus{Logger: logger, Service: deps.Bonuses, Audit: rec}
	r.Get("/bonus/drivers", b.Drivers)
	r.Post("/bonus/drivers", b.Enroll)
	r.Get("/bonus/drivers/{id}", b.Driver)
	r.Patch("/bonus/drivers/{id}", b.UpdateDriver)
	r.Get("/bonus/drivers/{id}/trips", b.Trips)
	r.Get("/bonus/drivers/{id}/passengers", b.Passengers)
	r.Get("/bonus/drivers/{id}/operations", b.Operations)
	r.Post("/bonus/drivers/{id}/payouts", b.Pay)
	r.Post("/bonus/awards/{id}/confirm", b.Confirm)
	r.Post("/bonus/awards/{id}/void", b.Void)
}
