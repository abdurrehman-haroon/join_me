-- Happenings: what each person has been told about their plans, and the reminders
-- still to be sent. Numbers 19 and 20 belong to sign-in, which is on its own branch.
CREATE TYPE happening_subject_type AS ENUM ('event');
CREATE TYPE happening_kind AS ENUM (
    'joined', 'left', 'full', 'nobody_in', 'starts_soon', 'changed', 'cancelled'
);
CREATE TYPE reminder_kind AS ENUM ('event_starting');
CREATE TYPE sharing_tip AS ENUM (
    'whatsapp', 'family', 'bring_one_more', 'group_chat', 'clearer_title', 'last_call'
);

-- One row per reminder to send. subject_id has no foreign key because it can point
-- at different tables; the code that writes a reminder checks the subject exists.
CREATE TABLE reminders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    subject_type happening_subject_type NOT NULL,
    subject_id uuid NOT NULL,
    kind reminder_kind NOT NULL,
    minutes_before integer CHECK (minutes_before > 0),
    -- Shown when the plan still has nobody but its host.
    tip sharing_tip,
    due_at timestamptz NOT NULL,
    sent_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT reminders_event_starting_complete
        CHECK (kind <> 'event_starting' OR (minutes_before IS NOT NULL AND tip IS NOT NULL)),
    UNIQUE (subject_type, subject_id, kind, due_at)
);
CREATE TRIGGER manage_timestamps BEFORE INSERT OR UPDATE ON reminders
    FOR EACH ROW EXECUTE FUNCTION manage_row_timestamps();
CREATE INDEX reminders_unsent_idx ON reminders (due_at) WHERE sent_at IS NULL;

-- One row per person per thing that happened. The app groups them into lines.
CREATE TABLE happenings (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id),
    subject_type happening_subject_type NOT NULL,
    subject_id uuid NOT NULL,
    kind happening_kind NOT NULL,
    -- Who joined or left.
    actor_id uuid REFERENCES users(id),
    -- This person's own running number, from their user_happenings stream.
    sequence bigint NOT NULL CHECK (sequence > 0),
    reminder_id uuid REFERENCES reminders(id),
    starts_at_before timestamptz,
    starts_at_after timestamptz,
    read_at timestamptz,
    -- False hides the row from the app. Rows are never deleted.
    is_active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT happenings_actor CHECK ((kind IN ('joined', 'left')) = (actor_id IS NOT NULL)),
    CONSTRAINT happenings_reminder CHECK ((kind IN ('nobody_in', 'starts_soon')) = (reminder_id IS NOT NULL)),
    CONSTRAINT happenings_start_change CHECK (
        (kind = 'changed') = (starts_at_before IS NOT NULL)
        AND (kind = 'changed') = (starts_at_after IS NOT NULL)),
    UNIQUE (user_id, sequence)
);
CREATE TRIGGER manage_timestamps BEFORE INSERT OR UPDATE ON happenings
    FOR EACH ROW EXECUTE FUNCTION manage_row_timestamps();
CREATE INDEX happenings_user_active_idx ON happenings (user_id, sequence DESC) WHERE is_active;
CREATE INDEX happenings_subject_active_idx ON happenings (subject_type, subject_id) WHERE is_active;

-- The last chat message each person has read. Everyone starts caught up.
ALTER TABLE event_participants
    ADD COLUMN last_read_sequence bigint NOT NULL DEFAULT 0 CHECK (last_read_sequence >= 0);
UPDATE event_participants SET last_read_sequence = realtime_streams.last_sequence
FROM realtime_streams
WHERE realtime_streams.target_type = 'event_messages' AND realtime_streams.target_id = event_participants.event_id;

-- The newest happening each person has seen; later ones count in the red badge.
ALTER TABLE users
    ADD COLUMN happenings_seen_sequence bigint NOT NULL DEFAULT 0 CHECK (happenings_seen_sequence >= 0);

ALTER TYPE realtime_target_type ADD VALUE 'user_happenings';
ALTER TYPE activity_action ADD VALUE 'notification_opened';
ALTER TYPE activity_action ADD VALUE 'notification_banner_dismissed';
ALTER TYPE activity_trackable_type ADD VALUE 'happening';
ALTER TYPE activity_source ADD VALUE 'happenings';
