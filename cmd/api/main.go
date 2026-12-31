package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // APP_TIMEZONE must resolve on hosts and images without a zoneinfo database

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/shalarasgar/carpool-backend/internal/config"
	server "github.com/shalarasgar/carpool-backend/internal/http"
	"github.com/shalarasgar/carpool-backend/internal/http/middleware"
	"github.com/shalarasgar/carpool-backend/internal/jobs"
	"github.com/shalarasgar/carpool-backend/internal/media"
	appmigrate "github.com/shalarasgar/carpool-backend/internal/migrate"
	"github.com/shalarasgar/carpool-backend/internal/push"
	"github.com/shalarasgar/carpool-backend/internal/service"
	"github.com/shalarasgar/carpool-backend/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("load .env: %w", err)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	logger.Info("starting", "config", cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cfg.MigrateOnStart {
		logger.Info("applying migrations")
		if err := appmigrate.Up(cfg.DatabaseURL); err != nil {
			return err
		}
	}
	pool, err := store.NewPool(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()

	appDB := store.NewAppDB(pool)
	svc, err := startServices(ctx, cfg, appDB, logger)
	if err != nil {
		return err
	}
	if err := startPush(ctx, cfg, appDB, logger); err != nil {
		return err
	}
	router := server.NewRouter(routerDeps(cfg, pool, appDB, svc, logger))
	return serve(ctx, cfg, router, svc.activity, logger)
}

// services are the services with background jobs, started by startServices.
type services struct {
	loc        *time.Location
	auth       *service.Auth
	gateway    *service.Gateway
	trips      *service.Trips
	activity   *service.Activity
	staff      *service.Staff
	broadcasts *service.Broadcasts
	bonuses    *service.Bonuses
}

// startServices builds the services that run jobs and starts each job; they stop with ctx.
func startServices(ctx context.Context, cfg config.Config, appDB *store.AppDB, logger *slog.Logger) (services, error) {
	// Validated by config, so this cannot fail on a started server.
	appLoc, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		return services{}, err
	}
	s := services{
		loc:     appLoc,
		auth:    newAuth(cfg, appDB, logger),
		gateway: newGateway(cfg, appDB, logger),
		trips: service.NewTrips(appDB, service.TripConfig{
			OverlapBuffer: cfg.TripOverlapBuffer,
			TimeZone:      cfg.TimeZone,
			CompleteGrace: cfg.TripCompleteGrace,
			RemindBefore:  cfg.TripRemindBefore,
		}, logger),
		// Distinct users per hour and day, counts only. Written every minute and on shutdown.
		activity: service.NewActivity(appDB, appLoc),
		// Panel accounts. Expired sessions are swept hourly.
		staff: service.NewStaff(appDB, logger.With("component", "staff")),
		// News broadcasts are written into inboxes on schedule; push, when enabled, delivers them.
		broadcasts: service.NewBroadcasts(appDB, appLoc, cfg.MobilePrefixes(), logger.With("component", "broadcasts")),
		// The points programme. Trip locations past their retention are erased hourly.
		bonuses: service.NewBonuses(appDB, cfg.MobilePrefixes()),
	}
	go jobs.NewReaper(s.gateway, 15*time.Second, logger).Run(ctx)
	go jobs.NewReaper(s.trips, time.Minute, logger.With("job", "trip_lifecycle")).Run(ctx)
	go jobs.NewReaper(s.activity, time.Minute, logger.With("job", "activity")).Run(ctx)
	go jobs.NewReaper(s.staff, time.Hour, logger.With("job", "staff_sessions")).Run(ctx)
	go jobs.NewReaper(s.broadcasts, 30*time.Second, logger.With("job", "broadcasts")).Run(ctx)
	go jobs.NewReaper(s.bonuses, time.Hour, logger.With("job", "trip_locations")).Run(ctx)
	return s, nil
}

func newAuth(cfg config.Config, appDB *store.AppDB, logger *slog.Logger) *service.Auth {
	reviewPhone, reviewCode := cfg.ReviewLogin()
	return service.NewAuth(appDB, service.AuthConfig{
		AppName:         cfg.AppName,
		OTPSecret:       cfg.OTPHMACSecret,
		JWTSecret:       cfg.JWTSecret,
		Prefixes:        cfg.MobilePrefixes(),
		OTPTTL:          cfg.OTPTTL,
		MaxAttempts:     cfg.OTPMaxAttempts,
		PhoneInterval:   cfg.OTPPhoneInterval,
		PhoneDailyMax:   cfg.OTPPhoneDailyMax,
		IPHourlyMax:     cfg.OTPIPHourlyMax,
		DeviceHourlyMax: cfg.OTPDeviceHourlyMax,
		AccessTTL:       cfg.AccessTokenTTL,
		RefreshTTL:      cfg.RefreshTokenTTL,
		ReturnDevCode:   cfg.DevMode,
		TestPhones:      cfg.TestPhones(),
		ReviewPhone:     reviewPhone,
		ReviewCode:      reviewCode,
	}, logger)
}

func newGateway(cfg config.Config, appDB *store.AppDB, logger *slog.Logger) *service.Gateway {
	return service.NewGateway(appDB, service.GatewayConfig{
		Lease:         cfg.SMSLease,
		SendingLease:  cfg.SMSSendingLease,
		MaxAttempts:   cfg.SMSMaxAttempts,
		MessageMaxAge: cfg.OTPTTL,
		RatePerMinute: cfg.GatewayRatePerMin,
	}, logger)
}

// startPush starts the FCM dispatcher when credentials are configured.
func startPush(ctx context.Context, cfg config.Config, appDB *store.AppDB, logger *slog.Logger) error {
	if !cfg.PushEnabled() {
		logger.Info("push notifications disabled: FCM_CREDENTIALS_FILE is not set")
		return nil
	}
	fcm, err := push.LoadFCM(cfg.FCMCredentialsFile)
	if err != nil {
		return err
	}
	dispatcher := push.NewDispatcher(appDB, fcm, push.Config{
		Title:    cfg.AppName,
		MaxAge:   cfg.PushMaxAge,
		TokenTTL: cfg.PushTokenTTL,
	}, logger.With("job", "push"))
	go jobs.NewReaper(dispatcher, cfg.PushInterval, logger.With("job", "push")).Run(ctx)
	logger.Info("push notifications enabled", "firebase_project", fcm.ProjectID())
	return nil
}

func routerDeps(cfg config.Config, pool *pgxpool.Pool, appDB *store.AppDB, s services, logger *slog.Logger) server.Deps {
	return server.Deps{
		Logger:      logger,
		Health:      service.NewHealth(store.NewReadiness(pool), logger),
		Auth:        s.auth,
		Gateway:     s.gateway,
		AdminToken:  cfg.AdminToken,
		DevMode:     cfg.DevMode,
		TrustProxy:  cfg.TrustProxy,
		JWTSecret:   cfg.JWTSecret,
		Users:       appDB,
		Profiles:    service.NewProfiles(appDB, media.Disk{Dir: cfg.MediaDir}, s.auth, logger),
		Trips:       s.trips,
		Bookings:    service.NewBookings(appDB),
		PushTokens:  service.NewPushTokens(appDB),
		Moderation:  service.NewModeration(appDB),
		Admin:       service.NewAdmin(appDB, s.loc),
		Analytics:   service.NewAnalytics(appDB, s.loc),
		Broadcasts:  s.broadcasts,
		Bonuses:     s.bonuses,
		AppVersions: service.NewAppVersions(appDB, logger.With("component", "app_versions")),
		Staff:       s.staff,
		Activity:    s.activity,
		Limiter:     &middleware.WindowLimiter{Max: cfg.APIRatePerMin, Window: time.Minute},
		MediaDir:    cfg.MediaDir,
	}
}

// serve runs the HTTP server until it fails or ctx ends, then shuts it down gracefully and
// flushes the last activity counts.
func serve(ctx context.Context, cfg config.Config, router http.Handler, activity *service.Activity, logger *slog.Logger) error {
	srv := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           router,
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
		ReadTimeout:       cfg.HTTPReadTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
		MaxHeaderBytes:    1 << 20,
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Addr())
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	// The last counts since the previous minute's flush.
	if err := activity.Maintain(shutdownCtx); err != nil {
		logger.Error("activity flush failed", "err", err)
	}
	return nil
}
