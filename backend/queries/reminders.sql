-- name: CreateReminder :exec
INSERT INTO reminders (subject_type, subject_id, kind, minutes_before, tip, due_at)
VALUES (sqlc.arg(subject_type), sqlc.arg(subject_id), sqlc.arg(kind), sqlc.arg(minutes_before), sqlc.arg(tip), sqlc.arg(due_at))
ON CONFLICT DO NOTHING;

-- name: DeleteUnsentReminders :exec
DELETE FROM reminders
WHERE subject_type = sqlc.arg(subject_type) AND subject_id = sqlc.arg(subject_id) AND sent_at IS NULL
    AND kind::text = ANY(sqlc.arg(kinds)::text[]);

-- name: ListEventsWithDueReminders :many
SELECT DISTINCT subject_id FROM reminders
WHERE sent_at IS NULL AND due_at <= sqlc.arg(due_by) AND subject_type = 'event' ORDER BY subject_id;

-- name: TakeDueReminder :one
-- Marks the newest due reminder of one kind sent and drops older ones that were missed.
WITH due AS (
    SELECT reminders.id, reminders.due_at FROM reminders
    WHERE reminders.subject_type = 'event' AND reminders.subject_id = sqlc.arg(event_id)
        AND reminders.kind = sqlc.arg(kind)
        AND reminders.sent_at IS NULL AND reminders.due_at <= sqlc.arg(due_by)
), missed AS (
    DELETE FROM reminders WHERE reminders.id IN (SELECT due.id FROM due WHERE due.due_at < (SELECT max(due.due_at) FROM due))
)
UPDATE reminders SET sent_at = statement_timestamp()
WHERE reminders.id = (SELECT due.id FROM due ORDER BY due.due_at DESC LIMIT 1)
RETURNING reminders.id;

-- name: HideOldHappenings :execrows
UPDATE happenings SET is_active = false
WHERE is_active AND created_at < sqlc.arg(before);
