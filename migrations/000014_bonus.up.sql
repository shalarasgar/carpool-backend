-- The points programme for drivers who advertise the app. An admin enrolls a driver by
-- phone number; only enrolled drivers earn points.

-- phone is set only while no account owns the number. Once one does, user_id takes its place
-- (linkBonusDrivers in the store) and the enrollment follows the account through a change of
-- number. Erasing the account ends the enrollment; the ledger stays without a name.
CREATE TABLE bonus_drivers (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    phone           text,
    user_id         uuid REFERENCES users (id),
    note            text NOT NULL DEFAULT '',
    is_active       boolean NOT NULL DEFAULT true,
    created_by_name text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT bonus_drivers_note_length CHECK (char_length(note) <= 200),
    CONSTRAINT bonus_drivers_phone_or_user CHECK ((phone IS NULL) <> (user_id IS NULL))
);

CREATE UNIQUE INDEX bonus_drivers_phone_key ON bonus_drivers (phone) WHERE phone IS NOT NULL;
CREATE UNIQUE INDEX bonus_drivers_user_key ON bonus_drivers (user_id) WHERE user_id IS NOT NULL;

-- One row per passenger of a completed trip. The unique pair is the rule "one passenger, one
-- trip, once": cancelling and booking again cannot pay twice.
-- same_device is recorded when the points are given, because sessions are erased later.
CREATE TABLE bonus_awards (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    bonus_driver_id uuid NOT NULL REFERENCES bonus_drivers (id),
    trip_id         uuid NOT NULL REFERENCES trips (id),
    booking_id      uuid NOT NULL REFERENCES bookings (id),
    passenger_id    uuid NOT NULL REFERENCES users (id),
    points          integer NOT NULL,
    same_device     boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL,
    voided_at       timestamptz,
    voided_by_name  text,
    void_reason     text,
    CONSTRAINT bonus_awards_trip_passenger_key UNIQUE (trip_id, passenger_id),
    CONSTRAINT bonus_awards_points_positive CHECK (points > 0),
    CONSTRAINT bonus_awards_void_complete CHECK (
        (voided_at IS NULL AND voided_by_name IS NULL AND void_reason IS NULL)
        OR (voided_at IS NOT NULL AND voided_by_name IS NOT NULL AND char_length(void_reason) BETWEEN 1 AND 200)
    )
);

CREATE INDEX bonus_awards_driver_idx ON bonus_awards (bonus_driver_id, created_at DESC);
CREATE INDEX bonus_awards_passenger_idx ON bonus_awards (passenger_id);

-- Money handed over. request_id comes from the panel, so a retry after a lost answer cannot
-- pay twice.
CREATE TABLE bonus_payouts (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    bonus_driver_id uuid NOT NULL REFERENCES bonus_drivers (id),
    request_id      uuid NOT NULL,
    points          integer NOT NULL,
    amount          integer NOT NULL,
    currency        text NOT NULL DEFAULT 'TMT',
    paid_by_name    text NOT NULL,
    created_at      timestamptz NOT NULL,
    CONSTRAINT bonus_payouts_request_key UNIQUE (request_id),
    CONSTRAINT bonus_payouts_positive CHECK (points > 0 AND amount > 0)
);

CREATE INDEX bonus_payouts_driver_idx ON bonus_payouts (bonus_driver_id, created_at DESC);

-- Where a participant of an enrolled driver's trip was when it started and when it ended:
-- one point per stage, sent when the person taps the button, never in the background.
-- Personal data: removed with the account, and after a retention period.
CREATE TABLE trip_checkins (
    trip_id     uuid NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users (id),
    stage       text NOT NULL,
    latitude    double precision NOT NULL,
    longitude   double precision NOT NULL,
    accuracy_m  double precision NOT NULL DEFAULT 0,
    is_mocked   boolean NOT NULL DEFAULT false,
    recorded_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    PRIMARY KEY (trip_id, user_id, stage),
    CONSTRAINT trip_checkins_stage_known CHECK (stage IN ('start', 'end')),
    CONSTRAINT trip_checkins_coordinates CHECK (
        latitude BETWEEN -90 AND 90 AND longitude BETWEEN -180 AND 180 AND accuracy_m >= 0
    )
);

CREATE INDEX trip_checkins_received_idx ON trip_checkins (received_at);
CREATE INDEX trip_checkins_user_idx ON trip_checkins (user_id);
