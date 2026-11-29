-- The frequency cap becomes a setting of each broadcast: a run skips people who got any
-- news within cap_hours. 0 turns the cap off (a weekly schedule already sets the pace).
-- Existing broadcasts keep the former fixed cap of 72 hours.
ALTER TABLE broadcasts
    ADD COLUMN cap_hours integer NOT NULL DEFAULT 72,
    ADD CONSTRAINT broadcasts_cap_hours_range CHECK (cap_hours BETWEEN 0 AND 720);
