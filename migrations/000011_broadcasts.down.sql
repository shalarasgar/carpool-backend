DROP INDEX notifications_unpushed_idx;
CREATE INDEX notifications_unpushed_idx ON notifications (created_at) WHERE pushed_at IS NULL;
DROP INDEX notifications_user_news_idx;
DROP INDEX notifications_broadcast_run_idx;

DELETE FROM notifications WHERE type = 'news';

ALTER TABLE notifications
    DROP CONSTRAINT notifications_news_has_run,
    DROP CONSTRAINT notifications_type_known,
    ADD CONSTRAINT notifications_type_known CHECK (type IN (
        'booking_requested', 'booking_approved', 'booking_rejected',
        'booking_cancelled_by_passenger', 'booking_cancelled_by_driver', 'booking_expired',
        'trip_cancelled', 'trip_updated', 'trip_reminder', 'trip_completed', 'review_received'
    )),
    DROP COLUMN broadcast_run_id;

DROP TABLE broadcast_runs;
DROP TABLE broadcasts;

ALTER TABLE users DROP COLUMN news_push;
