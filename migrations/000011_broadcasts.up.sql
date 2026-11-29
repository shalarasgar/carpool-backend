-- News broadcasts: push messages staff write in the admin panel, sent to a segment of
-- users once or weekly. A run writes one 'news' row into each recipient's inbox, and
-- the existing push outbox delivers it, so news shows in the app's notification list.

-- Users can turn news off in the app; booking and trip notifications are unaffected.
ALTER TABLE users ADD COLUMN news_push boolean NOT NULL DEFAULT true;

-- repeat_days is a bit set of weekdays (bit 0 Sunday ... bit 6 Saturday); 0 is a
-- one-off at send_at (NULL: as soon as launched). time_of_day is minutes after local
-- midnight in APP_TIMEZONE. Russian and English texts are optional: empty falls back
-- to Turkmen.
CREATE TABLE broadcasts (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    status          text NOT NULL DEFAULT 'draft',
    title_tk        text NOT NULL,
    body_tk         text NOT NULL,
    title_ru        text NOT NULL DEFAULT '',
    body_ru         text NOT NULL DEFAULT '',
    title_en        text NOT NULL DEFAULT '',
    body_en         text NOT NULL DEFAULT '',
    segment         text NOT NULL,
    location_id     uuid REFERENCES locations (id),
    inactive_days   smallint,
    target          text NOT NULL DEFAULT 'inbox',
    target_from_id  uuid REFERENCES locations (id),
    target_to_id    uuid REFERENCES locations (id),
    repeat_days     smallint NOT NULL DEFAULT 0,
    send_at         timestamptz,
    time_of_day     smallint NOT NULL DEFAULT 0,
    ends_at         timestamptz,
    send_late       boolean NOT NULL DEFAULT true,
    next_run_at     timestamptz,
    created_by      uuid REFERENCES staff (id) ON DELETE SET NULL,
    created_by_name text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT broadcasts_status_known CHECK (status IN ('draft', 'scheduled', 'paused', 'finished', 'cancelled')),
    CONSTRAINT broadcasts_segment_known CHECK (segment IN (
        'all', 'drivers', 'passengers', 'never_travelled', 'city', 'inactive'
    )),
    CONSTRAINT broadcasts_target_known CHECK (target IN ('inbox', 'search', 'publish')),
    CONSTRAINT broadcasts_city_has_location CHECK ((segment = 'city') = (location_id IS NOT NULL)),
    CONSTRAINT broadcasts_inactive_days CHECK (
        (segment = 'inactive') = (inactive_days IS NOT NULL) AND (inactive_days IS NULL OR inactive_days BETWEEN 1 AND 365)
    ),
    CONSTRAINT broadcasts_repeat_days_range CHECK (repeat_days BETWEEN 0 AND 127),
    CONSTRAINT broadcasts_time_of_day_range CHECK (time_of_day BETWEEN 0 AND 1439),
    CONSTRAINT broadcasts_scheduled_has_next CHECK ((status = 'scheduled') = (next_run_at IS NOT NULL)),
    CONSTRAINT broadcasts_text_lengths CHECK (
        char_length(title_tk) BETWEEN 1 AND 60 AND char_length(body_tk) BETWEEN 1 AND 200
        AND char_length(title_ru) <= 60 AND char_length(body_ru) <= 200
        AND char_length(title_en) <= 60 AND char_length(body_en) <= 200
    )
);

CREATE INDEX broadcasts_due_idx ON broadcasts (next_run_at) WHERE status = 'scheduled';
CREATE INDEX broadcasts_created_idx ON broadcasts (created_at DESC);

CREATE TRIGGER broadcasts_set_updated_at
BEFORE UPDATE ON broadcasts
FOR EACH ROW
EXECUTE FUNCTION set_updated_at();

-- One row per run, with a copy of what was sent. scheduled_for is unique per broadcast
-- for real runs, so a run is never executed twice. delivered is counted by the push
-- dispatcher.
CREATE TABLE broadcast_runs (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    broadcast_id   uuid NOT NULL REFERENCES broadcasts (id) ON DELETE CASCADE,
    status         text NOT NULL,
    scheduled_for  timestamptz NOT NULL,
    ran_at         timestamptz NOT NULL,
    skipped_runs   integer NOT NULL DEFAULT 0,
    title_tk       text NOT NULL,
    body_tk        text NOT NULL,
    title_ru       text NOT NULL,
    body_ru        text NOT NULL,
    title_en       text NOT NULL,
    body_en        text NOT NULL,
    target         text NOT NULL,
    target_from_id uuid REFERENCES locations (id),
    target_to_id   uuid REFERENCES locations (id),
    recipients     integer NOT NULL DEFAULT 0,
    delivered      integer NOT NULL DEFAULT 0,
    tested_by      text,
    CONSTRAINT broadcast_runs_status_known CHECK (status IN ('sent', 'skipped', 'test')),
    CONSTRAINT broadcast_runs_counts CHECK (skipped_runs >= 0 AND recipients >= 0 AND delivered >= 0)
);

CREATE UNIQUE INDEX broadcast_runs_once_idx ON broadcast_runs (broadcast_id, scheduled_for) WHERE status <> 'test';
CREATE INDEX broadcast_runs_broadcast_idx ON broadcast_runs (broadcast_id, ran_at DESC);

-- A news row points at its run for the text; every other type renders on the device.
ALTER TABLE notifications
    ADD COLUMN broadcast_run_id uuid REFERENCES broadcast_runs (id) ON DELETE CASCADE,
    DROP CONSTRAINT notifications_type_known,
    ADD CONSTRAINT notifications_type_known CHECK (type IN (
        'booking_requested', 'booking_approved', 'booking_rejected',
        'booking_cancelled_by_passenger', 'booking_cancelled_by_driver', 'booking_expired',
        'trip_cancelled', 'trip_updated', 'trip_reminder', 'trip_completed', 'review_received',
        'news'
    )),
    ADD CONSTRAINT notifications_news_has_run CHECK ((type = 'news') = (broadcast_run_id IS NOT NULL));

CREATE INDEX notifications_broadcast_run_idx ON notifications (broadcast_run_id) WHERE broadcast_run_id IS NOT NULL;
-- The frequency cap looks up a user's recent news.
CREATE INDEX notifications_user_news_idx ON notifications (user_id, created_at) WHERE type = 'news';

-- The dispatcher sends booking and trip pushes before news, so a large broadcast never
-- delays "your request was accepted".
DROP INDEX notifications_unpushed_idx;
CREATE INDEX notifications_unpushed_idx ON notifications ((type = 'news'), created_at) WHERE pushed_at IS NULL;
