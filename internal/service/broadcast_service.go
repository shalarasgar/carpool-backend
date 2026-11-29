package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/shalarasgar/carpool-backend/internal/auth"
	"github.com/shalarasgar/carpool-backend/internal/broadcast"
	"github.com/shalarasgar/carpool-backend/internal/ride"
	"github.com/shalarasgar/carpool-backend/internal/staff"
)

// BroadcastStore keeps broadcasts and their runs, and fans a run out into inboxes.
type BroadcastStore interface {
	CreateBroadcast(ctx context.Context, b broadcast.Broadcast, createdBy string) (broadcast.Broadcast, error)
	Broadcast(ctx context.Context, id string) (broadcast.Broadcast, error)
	Broadcasts(ctx context.Context, status broadcast.Status, page, limit int) ([]broadcast.Broadcast, bool, error)
	ChangeBroadcast(ctx context.Context, id string,
		change func(broadcast.Broadcast) (broadcast.Broadcast, error)) (broadcast.Broadcast, broadcast.Broadcast, error)
	DeleteBroadcast(ctx context.Context, id string) (broadcast.Broadcast, error)
	BroadcastRuns(ctx context.Context, id string, page, limit int) ([]broadcast.Run, bool, error)
	AudienceSize(ctx context.Context, a broadcast.Audience, now time.Time) (broadcast.Size, error)
	RunDueBroadcast(ctx context.Context, now time.Time,
		decide func(broadcast.Broadcast) broadcast.Step) (broadcast.Run, bool, error)
	SendTestBroadcast(ctx context.Context, id, userID, testedBy string, now time.Time) (broadcast.Run, error)
	UserIDByPhone(ctx context.Context, phone string) (string, error)
	Locations(ctx context.Context) ([]ride.Location, error)
}

// Broadcasts manages news broadcasts for the admin panel and runs them on schedule
// (as a jobs.Maintainer). Schedules are read in the app's time zone.
type Broadcasts struct {
	store    BroadcastStore
	loc      *time.Location
	prefixes []string
	logger   *slog.Logger
	now      func() time.Time
}

// NewBroadcasts returns the service. prefixes are the mobile prefixes a test number
// must have, as for sign-in.
func NewBroadcasts(store BroadcastStore, loc *time.Location, prefixes []string, logger *slog.Logger) *Broadcasts {
	if logger == nil {
		logger = slog.Default()
	}
	if loc == nil {
		loc = time.UTC
	}
	return &Broadcasts{store: store, loc: loc, prefixes: prefixes, logger: logger, now: time.Now}
}

// maxRunsPerTick bounds one Maintain call, so a pile of due broadcasts after downtime
// does not hold up shutdown.
const maxRunsPerTick = 20

// Maintain runs every due broadcast (run by a jobs.Reaper).
func (s *Broadcasts) Maintain(ctx context.Context) error {
	for range maxRunsPerTick {
		now := s.now()
		run, found, err := s.store.RunDueBroadcast(ctx, now, func(b broadcast.Broadcast) broadcast.Step {
			return broadcast.Decide(b, now, s.loc)
		})
		if err != nil || !found {
			return err
		}
		// Texts stay out of logs; the id and the counts are enough to trace a run.
		s.logger.Info("broadcast run", "broadcast_id", run.BroadcastID, "status", string(run.Status),
			"recipients", run.Recipients, "late", now.Sub(run.ScheduledFor).Round(time.Second).String(),
			"skipped_runs", run.SkippedRuns)
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}

func checkDraftIDs(d broadcast.Draft) error {
	ids := []struct{ field, id string }{
		{"location_id", d.Audience.LocationID}, {"target_from_id", d.TargetFromID}, {"target_to_id", d.TargetToID},
	}
	for _, f := range ids {
		if f.id != "" && !ride.ValidID(f.id) {
			return &broadcast.FieldError{Field: f.field, Reason: "unknown"}
		}
	}
	return nil
}

func (s *Broadcasts) normalize(d *broadcast.Draft) error {
	if err := d.Normalize(); err != nil {
		return err
	}
	return checkDraftIDs(*d)
}

// List returns broadcasts, newest first. An empty status lists all.
func (s *Broadcasts) List(ctx context.Context, status string, page, limit int) ([]broadcast.Broadcast, bool, error) {
	st := broadcast.Status(status)
	if status != "" && !st.Valid() {
		return nil, false, &broadcast.FieldError{Field: "status", Reason: "unknown"}
	}
	page, limit = pageBounds(page, limit)
	return s.store.Broadcasts(ctx, st, page, limit)
}

// Get returns one broadcast.
func (s *Broadcasts) Get(ctx context.Context, id string) (broadcast.Broadcast, error) {
	if !ride.ValidID(id) {
		return broadcast.Broadcast{}, broadcast.ErrNotFound
	}
	return s.store.Broadcast(ctx, id)
}

// Create saves a draft by a. Nothing is sent until it is launched.
func (s *Broadcasts) Create(ctx context.Context, a staff.Actor, d broadcast.Draft) (broadcast.Broadcast, error) {
	if err := s.normalize(&d); err != nil {
		return broadcast.Broadcast{}, err
	}
	return s.store.CreateBroadcast(ctx, broadcast.Broadcast{Draft: d, Status: broadcast.StatusDraft, CreatedByName: a.Name}, a.ID)
}

// Update replaces what a broadcast says, to whom and when.
func (s *Broadcasts) Update(ctx context.Context, id string, d broadcast.Draft) (broadcast.Broadcast, error) {
	if !ride.ValidID(id) {
		return broadcast.Broadcast{}, broadcast.ErrNotFound
	}
	if err := s.normalize(&d); err != nil {
		return broadcast.Broadcast{}, err
	}
	now := s.now()
	_, after, err := s.store.ChangeBroadcast(ctx, id, func(b broadcast.Broadcast) (broadcast.Broadcast, error) {
		return b.Edit(d, now, s.loc)
	})
	return after, err
}

func (s *Broadcasts) change(ctx context.Context, id string,
	f func(b broadcast.Broadcast, now time.Time) (broadcast.Broadcast, error)) (broadcast.Broadcast, error) {
	if !ride.ValidID(id) {
		return broadcast.Broadcast{}, broadcast.ErrNotFound
	}
	now := s.now()
	_, after, err := s.store.ChangeBroadcast(ctx, id, func(b broadcast.Broadcast) (broadcast.Broadcast, error) {
		return f(b, now)
	})
	return after, err
}

// Launch schedules a draft.
func (s *Broadcasts) Launch(ctx context.Context, id string) (broadcast.Broadcast, error) {
	return s.change(ctx, id, func(b broadcast.Broadcast, now time.Time) (broadcast.Broadcast, error) {
		return b.Launch(now, s.loc)
	})
}

// Pause stops a scheduled broadcast until it is resumed.
func (s *Broadcasts) Pause(ctx context.Context, id string) (broadcast.Broadcast, error) {
	return s.change(ctx, id, func(b broadcast.Broadcast, _ time.Time) (broadcast.Broadcast, error) { return b.Pause() })
}

// Resume schedules a paused broadcast from now.
func (s *Broadcasts) Resume(ctx context.Context, id string) (broadcast.Broadcast, error) {
	return s.change(ctx, id, func(b broadcast.Broadcast, now time.Time) (broadcast.Broadcast, error) {
		return b.Resume(now, s.loc)
	})
}

// Cancel stops a broadcast for good.
func (s *Broadcasts) Cancel(ctx context.Context, id string) (broadcast.Broadcast, error) {
	return s.change(ctx, id, func(b broadcast.Broadcast, _ time.Time) (broadcast.Broadcast, error) { return b.Cancel() })
}

// Delete removes a draft that was never launched and returns it.
func (s *Broadcasts) Delete(ctx context.Context, id string) (broadcast.Broadcast, error) {
	if !ride.ValidID(id) {
		return broadcast.Broadcast{}, broadcast.ErrNotFound
	}
	return s.store.DeleteBroadcast(ctx, id)
}

// Runs lists a broadcast's runs, newest first.
func (s *Broadcasts) Runs(ctx context.Context, id string, page, limit int) ([]broadcast.Run, bool, error) {
	if !ride.ValidID(id) {
		return nil, false, broadcast.ErrNotFound
	}
	if _, err := s.store.Broadcast(ctx, id); err != nil {
		return nil, false, err
	}
	page, limit = pageBounds(page, limit)
	return s.store.BroadcastRuns(ctx, id, page, limit)
}

// Audience counts who a broadcast to a would reach now.
func (s *Broadcasts) Audience(ctx context.Context, a broadcast.Audience) (broadcast.Size, error) {
	if err := a.Normalize(); err != nil {
		return broadcast.Size{}, err
	}
	if a.LocationID != "" && !ride.ValidID(a.LocationID) {
		return broadcast.Size{}, &broadcast.FieldError{Field: "location_id", Reason: "unknown"}
	}
	return s.store.AudienceSize(ctx, a, s.now())
}

// Test puts the broadcast's current texts into the inbox of the account with phone,
// whatever its audience, schedule or the user's news setting, so staff can see the
// push on a real phone before launching.
func (s *Broadcasts) Test(ctx context.Context, a staff.Actor, id, phone string) (broadcast.Run, error) {
	if !ride.ValidID(id) {
		return broadcast.Run{}, broadcast.ErrNotFound
	}
	normalized, err := auth.NormalizePhone(phone, s.prefixes)
	if err != nil {
		return broadcast.Run{}, &broadcast.FieldError{Field: "phone", Reason: "format"}
	}
	userID, err := s.store.UserIDByPhone(ctx, normalized)
	if errors.Is(err, ride.ErrNotFound) {
		return broadcast.Run{}, broadcast.ErrUserNotFound
	}
	if err != nil {
		return broadcast.Run{}, err
	}
	return s.store.SendTestBroadcast(ctx, id, userID, a.Name, s.now())
}

// Locations lists the places staff can target, as the app shows them.
func (s *Broadcasts) Locations(ctx context.Context) ([]ride.Location, error) {
	return s.store.Locations(ctx)
}
