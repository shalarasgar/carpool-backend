package server

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/shalarasgar/carpool-backend/internal/http/handlers"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
)

// mediaCache is the Cache-Control of uploaded photos.
const mediaCache = "public, max-age=86400"

// mountProduct registers the app's API: locations and media in the open, the rest behind
// the user session, activity counting and the rate limit.
func mountProduct(r chi.Router, deps Deps, logger *slog.Logger) {
	me := handlers.Me{Logger: logger, Profiles: deps.Profiles, DevMode: deps.DevMode}
	trips := handlers.Trips{Logger: logger, Trips: deps.Trips, Bookings: deps.Bookings}

	r.Get("/v1/locations", me.Locations)
	if deps.MediaDir != "" {
		files := http.StripPrefix("/media/", http.FileServer(http.Dir(deps.MediaDir)))
		r.Get("/media/*", func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Cache-Control", mediaCache)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			files.ServeHTTP(w, req)
		})
	}
	r.Route("/v1", func(r chi.Router) {
		r.Use(middleware.UserAuth(deps.JWTSecret, deps.Users))
		if deps.Activity != nil {
			r.Use(middleware.TrackActivity(deps.Activity))
		}
		if deps.Limiter != nil {
			r.Use(middleware.RateLimit(deps.Limiter))
		}
		mountAccount(r, deps, logger, me, trips)
		mountTrips(r, trips)
		mountBonus(r, deps, logger)
	})
}

// mountAccount registers the user's profile, vehicles, inbox, push token, other users'
// pages and moderation.
func mountAccount(r chi.Router, deps Deps, logger *slog.Logger, me handlers.Me, trips handlers.Trips) {
	r.Get("/me", me.Get)
	r.Patch("/me", me.Patch)
	r.Delete("/me", me.Delete)
	r.Post("/me/photo", me.UploadPhoto)
	r.Delete("/me/photo", me.DeletePhoto)
	r.Post("/me/phone/request-otp", me.RequestPhoneChange)
	r.Post("/me/phone/verify", me.ConfirmPhoneChange)
	r.Get("/me/vehicles", me.Vehicles)
	r.Post("/me/vehicles", me.AddVehicle)
	r.Put("/me/vehicles/{id}", me.EditVehicle)
	r.Delete("/me/vehicles/{id}", me.DeleteVehicle)
	r.Post("/me/vehicles/{id}/photo", me.VehiclePhoto)
	r.Get("/me/notifications", trips.Notifications)
	r.Get("/me/notifications/unread-count", trips.UnreadCount)
	r.Post("/me/notifications/read", trips.MarkRead)
	if deps.PushTokens != nil {
		push := handlers.Push{Logger: logger, Tokens: deps.PushTokens}
		r.Put("/me/push-token", push.Register)
		r.Delete("/me/push-token", push.Unregister)
	}
	r.Get("/users/{id}", me.User)
	r.Get("/users/{id}/reviews", trips.UserReviews)
	if deps.Moderation != nil {
		mod := handlers.Moderation{Logger: logger, Service: deps.Moderation}
		r.Get("/me/blocks", mod.Blocked)
		r.Post("/users/{id}/block", mod.Block)
		r.Delete("/users/{id}/block", mod.Unblock)
		r.Post("/reports", mod.Report)
	}
}

// mountTrips registers trips and bookings.
func mountTrips(r chi.Router, trips handlers.Trips) {
	r.Get("/me/trips", trips.MyTrips)
	r.Get("/me/bookings", trips.MyBookings)

	r.Post("/trips", trips.Create)
	r.Get("/trips", trips.Search)
	r.Get("/trips/{id}", trips.Get)
	r.Patch("/trips/{id}", trips.Patch)
	r.Post("/trips/{id}/cancel", trips.Cancel)
	r.Post("/trips/{id}/complete", trips.Complete)
	r.Post("/trips/{id}/bookings", trips.RequestBooking)
	r.Get("/trips/{id}/bookings", trips.TripBookings)

	r.Get("/bookings/{id}", trips.GetBooking)
	r.Post("/bookings/{id}/approve", trips.Approve)
	r.Post("/bookings/{id}/reject", trips.Reject)
	r.Post("/bookings/{id}/cancel", trips.CancelBooking)
	r.Get("/bookings/{id}/contact", trips.Contact)
	r.Post("/bookings/{id}/review", trips.Review)
}

// mountBonus registers the driver's own points and the locations of trips that earn them.
func mountBonus(r chi.Router, deps Deps, logger *slog.Logger) {
	if deps.Bonuses == nil {
		return
	}
	b := handlers.Bonus{Logger: logger, Service: deps.Bonuses}
	r.Get("/me/bonus", b.Mine)
	r.Get("/me/bonus/history", b.History)
	r.Get("/me/bonus/trips/{id}", b.Trip)
	r.Get("/me/checkins", b.PassengerCheckins)
	r.Get("/trips/{id}/checkin", b.CheckinState)
	r.Post("/trips/{id}/checkin", b.Checkin)
}
