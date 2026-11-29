package service

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/appversion"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

// AppVersionStore keeps the app update policy.
type AppVersionStore interface {
	AppVersions(ctx context.Context) ([]appversion.Policy, error)
	SaveAppVersion(ctx context.Context, p appversion.Policy, by string, now time.Time) (appversion.Policy, appversion.Policy, error)
}

// appVersionTTL is how long a policy is served from memory. A change made on another
// server instance reaches this one within it; one made here applies at once.
const appVersionTTL = 30 * time.Second

// AppVersions serves the mobile app update policy. Every API request of the app is
// checked against it, so it is cached in memory.
type AppVersions struct {
	store  AppVersionStore
	logger *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	cache    map[appversion.Platform]appversion.Policy
	loadedAt time.Time
}

// NewAppVersions returns the service.
func NewAppVersions(store AppVersionStore, logger *slog.Logger) *AppVersions {
	if logger == nil {
		logger = slog.Default()
	}
	return &AppVersions{store: store, logger: logger, now: time.Now}
}

func (s *AppVersions) policies(ctx context.Context) (map[appversion.Platform]appversion.Policy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache != nil && s.now().Sub(s.loadedAt) < appVersionTTL {
		return s.cache, nil
	}
	list, err := s.store.AppVersions(ctx)
	if err != nil {
		// A stale policy beats none; with none, nobody is blocked.
		if s.cache != nil {
			return s.cache, nil
		}
		return nil, err
	}
	m := make(map[appversion.Platform]appversion.Policy, len(list))
	for _, p := range list {
		m[p.Platform] = p
	}
	s.cache, s.loadedAt = m, s.now()
	return m, nil
}

// Check returns the policy of platform and what build should do.
func (s *AppVersions) Check(ctx context.Context, platform string, build int) (appversion.Policy, appversion.Update, error) {
	p := appversion.Platform(platform)
	if !p.Valid() {
		return appversion.Policy{}, "", &appversion.FieldError{Field: "platform", Reason: "unknown"}
	}
	all, err := s.policies(ctx)
	if err != nil {
		return appversion.Policy{}, "", err
	}
	policy, ok := all[p]
	if !ok {
		return appversion.Policy{Platform: p}, appversion.UpdateNone, nil
	}
	return policy, policy.For(build), nil
}

// Blocked reports whether build on platform must update before using the API. It
// fails open: an unknown platform or an unreadable policy blocks nobody.
func (s *AppVersions) Blocked(ctx context.Context, platform string, build int) (appversion.Policy, bool) {
	p, u, err := s.Check(ctx, platform, build)
	if err != nil {
		return appversion.Policy{}, false
	}
	return p, u == appversion.UpdateRequired
}

// List returns every platform's policy, fresh from the store.
func (s *AppVersions) List(ctx context.Context) ([]appversion.Policy, error) {
	return s.store.AppVersions(ctx)
}

// Save replaces a platform's policy by a, and applies it on this instance at once. It
// returns the policy before and after.
func (s *AppVersions) Save(ctx context.Context, a staff.Actor, p appversion.Policy) (appversion.Policy, appversion.Policy, error) {
	if err := p.Normalize(); err != nil {
		return appversion.Policy{}, appversion.Policy{}, err
	}
	before, after, err := s.store.SaveAppVersion(ctx, p, a.Name, s.now())
	if err != nil {
		return before, after, err
	}
	s.mu.Lock()
	s.cache = nil
	s.mu.Unlock()
	return before, after, nil
}
