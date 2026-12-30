-- Plans get an end time, and can be repeated once they are over.
ALTER TABLE events
    ADD COLUMN ends_at timestamptz,
    ADD COLUMN repeated_from uuid REFERENCES events(id);
-- Earlier plans never said how long they run; two hours is the form's usual length.
UPDATE events SET ends_at = starts_at + interval '2 hours';
ALTER TABLE events
    ALTER COLUMN ends_at SET NOT NULL,
    ADD CONSTRAINT events_ends_at_check CHECK (ends_at > starts_at AND ends_at <= starts_at + interval '24 hours'),
    ADD CONSTRAINT events_repeats_another CHECK (repeated_from <> id);
CREATE INDEX events_repeated_from_idx ON events (repeated_from) WHERE repeated_from IS NOT NULL;

-- event_ended asks the host about repeating the morning after. do_it_again is that
-- question; repeated tells last time's people about the new plan.
ALTER TYPE reminder_kind ADD VALUE 'event_ended';
ALTER TYPE happening_kind ADD VALUE 'do_it_again';
ALTER TYPE happening_kind ADD VALUE 'repeated';
-- Compared as text, because a new enum value cannot be used in the migration that adds it.
ALTER TABLE happenings
    DROP CONSTRAINT happenings_reminder,
    ADD CONSTRAINT happenings_reminder CHECK (
        (kind::text IN ('nobody_in', 'starts_soon', 'do_it_again')) = (reminder_id IS NOT NULL));
