-- Points wait for a review unless the locations of both show that the driver and the passenger
-- travelled together. confirmed_by_name is empty when the points were confirmed automatically.
-- Only confirmed points can be paid out.
ALTER TABLE bonus_awards
    ADD COLUMN confirmed_at timestamptz,
    ADD COLUMN confirmed_by_name text,
    ADD CONSTRAINT bonus_awards_confirmation_complete CHECK ((confirmed_at IS NULL) = (confirmed_by_name IS NULL));

-- Points given before the review existed were promised to the driver: they stay.
UPDATE bonus_awards SET confirmed_at = created_at, confirmed_by_name = '' WHERE voided_at IS NULL;

-- trip_started tells the passengers of an enrolled driver's trip that it began.
ALTER TABLE notifications
    DROP CONSTRAINT notifications_type_known,
    ADD CONSTRAINT notifications_type_known CHECK (type IN (
        'booking_requested', 'booking_approved', 'booking_rejected',
        'booking_cancelled_by_passenger', 'booking_cancelled_by_driver', 'booking_expired',
        'trip_cancelled', 'trip_updated', 'trip_reminder', 'trip_started', 'trip_completed', 'review_received',
        'news'
    ));
