DELETE FROM notifications WHERE type = 'trip_started';

ALTER TABLE notifications
    DROP CONSTRAINT notifications_type_known,
    ADD CONSTRAINT notifications_type_known CHECK (type IN (
        'booking_requested', 'booking_approved', 'booking_rejected',
        'booking_cancelled_by_passenger', 'booking_cancelled_by_driver', 'booking_expired',
        'trip_cancelled', 'trip_updated', 'trip_reminder', 'trip_completed', 'review_received',
        'news'
    ));

ALTER TABLE bonus_awards
    DROP CONSTRAINT bonus_awards_confirmation_complete,
    DROP COLUMN confirmed_by_name,
    DROP COLUMN confirmed_at;
