-- The update policy of the mobile app, one row per platform, set by staff in the admin
-- panel. Builds below min_build must update (the API answers them with 426); builds
-- below latest_build are offered an update. Zero disables a bound, so the seeded rows
-- ask nothing until staff set them.
CREATE TABLE app_versions (
    platform        text PRIMARY KEY,
    latest_build    integer NOT NULL DEFAULT 0,
    min_build       integer NOT NULL DEFAULT 0,
    store_url       text NOT NULL DEFAULT '',
    message_tk      text NOT NULL DEFAULT '',
    message_ru      text NOT NULL DEFAULT '',
    message_en      text NOT NULL DEFAULT '',
    updated_at      timestamptz NOT NULL DEFAULT now(),
    updated_by_name text NOT NULL DEFAULT '',
    CONSTRAINT app_versions_platform_known CHECK (platform IN ('android', 'ios')),
    CONSTRAINT app_versions_builds CHECK (min_build >= 0 AND latest_build >= min_build),
    CONSTRAINT app_versions_lengths CHECK (
        char_length(store_url) <= 500 AND char_length(message_tk) <= 300
        AND char_length(message_ru) <= 300 AND char_length(message_en) <= 300
    )
);

INSERT INTO app_versions (platform, store_url) VALUES
    ('android', 'https://play.google.com/store/apps/details?id=com.yolugra.yolugra'),
    ('ios', '');
