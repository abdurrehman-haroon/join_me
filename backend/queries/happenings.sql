-- name: LockHappeningStreams :exec
-- Locks, always in the same order, the stream of everyone a change to this subject can
-- reach. Two plans sharing people therefore wait for each other instead of deadlocking.
INSERT INTO realtime_streams (target_type, target_id)
SELECT 'user_happenings', people.user_id FROM (
    SELECT user_id FROM event_participants WHERE event_id = sqlc.arg(event_id)
    UNION
    SELECT user_id FROM happenings
    WHERE subject_type = 'event' AND subject_id = sqlc.arg(event_id) AND is_active
) AS people ORDER BY people.user_id
ON CONFLICT (target_type, target_id) DO UPDATE SET last_sequence = realtime_streams.last_sequence;

-- name: ListOtherParticipants :many
SELECT user_id FROM event_participants
WHERE event_id = sqlc.arg(event_id) AND user_id <> sqlc.arg(user_id) ORDER BY user_id;

-- name: RecordHappening :exec
-- Gives each recipient their next number, the happening, and a live nudge to fetch it.
WITH streams AS (
    INSERT INTO realtime_streams (target_type, target_id, last_sequence)
    SELECT 'user_happenings', recipient, 1 FROM unnest(sqlc.arg(user_ids)::uuid[]) AS recipient
    ON CONFLICT (target_type, target_id) DO UPDATE SET last_sequence = realtime_streams.last_sequence + 1
    RETURNING target_id, last_sequence
), recorded AS (
    INSERT INTO happenings (user_id, subject_type, subject_id, kind, actor_id, sequence,
        reminder_id, starts_at_before, starts_at_after)
    SELECT target_id, sqlc.arg(subject_type), sqlc.arg(subject_id), sqlc.arg(kind), sqlc.narg(actor_id), last_sequence,
        sqlc.narg(reminder_id), sqlc.narg(starts_at_before), sqlc.narg(starts_at_after)
    FROM streams
)
INSERT INTO realtime_outbox (target_type, target_id, sequence, payload)
SELECT 'user_happenings', target_id, last_sequence, '{}' FROM streams;

-- name: HideHappenings :exec
-- Hides lines that stopped being true, and nudges the people who had them.
WITH hidden AS (
    UPDATE happenings SET is_active = false
    WHERE subject_type = sqlc.arg(subject_type) AND subject_id = sqlc.arg(subject_id) AND is_active
        AND kind::text = ANY(sqlc.arg(kinds)::text[])
    RETURNING user_id
), streams AS (
    INSERT INTO realtime_streams (target_type, target_id, last_sequence)
    SELECT 'user_happenings', user_id, 1 FROM (SELECT DISTINCT user_id FROM hidden) AS people
    ON CONFLICT (target_type, target_id) DO UPDATE SET last_sequence = realtime_streams.last_sequence + 1
    RETURNING target_id, last_sequence
)
INSERT INTO realtime_outbox (target_type, target_id, sequence, payload)
SELECT 'user_happenings', target_id, last_sequence, '{}' FROM streams;

-- name: ListHappenings :one
-- One page of lines, newest first. Rows of one kind on one plan share a line while
-- unread, and stay together afterwards because they were read at the same moment.
WITH lines AS (
    SELECT happenings.subject_id, happenings.kind, happenings.read_at,
        max(happenings.sequence) AS newest_sequence,
        array_agg(happenings.id ORDER BY happenings.sequence DESC) AS ids
    FROM happenings
    WHERE happenings.user_id = sqlc.arg(user_id) AND happenings.is_active AND happenings.subject_type = 'event'
    GROUP BY happenings.subject_id, happenings.kind, happenings.read_at
), page AS (
    SELECT * FROM lines
    WHERE sqlc.narg(before_sequence)::bigint IS NULL OR newest_sequence < sqlc.narg(before_sequence)
    ORDER BY newest_sequence DESC LIMIT 51
), shown AS (
    SELECT * FROM page ORDER BY newest_sequence DESC LIMIT 50
)
SELECT jsonb_build_object(
    'sequence', COALESCE((SELECT last_sequence FROM realtime_streams
        WHERE target_type = 'user_happenings' AND target_id = sqlc.arg(user_id)), 0)::text,
    'unseen_count', (SELECT count(*) FROM lines, users
        WHERE users.id = sqlc.arg(user_id) AND read_at IS NULL AND newest_sequence > users.happenings_seen_sequence),
    'next_before', CASE WHEN (SELECT count(*) FROM page) > 50
        THEN (SELECT min(newest_sequence)::text FROM shown) END,
    'happenings', COALESCE((SELECT jsonb_agg(jsonb_build_object(
        'id', newest.id, 'ids', to_jsonb(shown.ids), 'sequence', shown.newest_sequence::text,
        'kind', newest.kind, 'tip', CASE WHEN newest.kind = 'nobody_in'
            THEN (SELECT reminders.tip FROM reminders WHERE reminders.id = newest.reminder_id) END, 'read', newest.read_at IS NOT NULL, 'created_at', newest.created_at,
        'starts_at_before', newest.starts_at_before, 'starts_at_after', newest.starts_at_after,
        'event', jsonb_build_object('id', events.id, 'title', events.title, 'starts_at', events.starts_at,
            'place_name', places.name, 'status', status.slug, 'is_host', events.host_id = newest.user_id,
            'host_name', hosts.display_name, 'available_spots', events.capacity - (SELECT count(*) FROM event_participants WHERE event_id = events.id)),
        'people', COALESCE((SELECT jsonb_agg(jsonb_build_object(
                'id', users.id, 'display_name', users.display_name, 'at', happenings.created_at)
                ORDER BY happenings.sequence DESC)
            FROM happenings JOIN users ON users.id = happenings.actor_id
            WHERE happenings.id = ANY(shown.ids)), '[]'::jsonb)
        ) ORDER BY shown.newest_sequence DESC)
        FROM shown
        JOIN happenings AS newest ON newest.id = shown.ids[1]
        JOIN events ON events.id = shown.subject_id
        JOIN places ON places.id = events.place_id
        JOIN users AS hosts ON hosts.id = events.host_id
        JOIN status ON status.id = events.status_id), '[]'::jsonb)
)::jsonb AS page;

-- name: MarkHappeningsSeen :exec
-- Never moves back, and never past the newest number this person has been given.
UPDATE users SET happenings_seen_sequence = GREATEST(happenings_seen_sequence, LEAST(sqlc.arg(sequence)::bigint,
    COALESCE((SELECT last_sequence FROM realtime_streams
        WHERE target_type = 'user_happenings' AND target_id = sqlc.arg(user_id)), 0)))
WHERE id = sqlc.arg(user_id);

-- name: MarkHappeningsRead :exec
UPDATE happenings SET read_at = statement_timestamp()
WHERE user_id = sqlc.arg(user_id) AND id = ANY(sqlc.arg(ids)::uuid[]) AND read_at IS NULL;

-- name: MarkAllHappeningsRead :exec
-- Only up to what the phone has shown, so one that just arrived stays unread.
UPDATE happenings SET read_at = statement_timestamp()
WHERE user_id = sqlc.arg(user_id) AND is_active AND read_at IS NULL AND sequence <= sqlc.arg(sequence);

-- name: NudgeAboutMessage :exec
-- Messages are not happenings: they live in Chats. The nudge says to fetch it again.
WITH streams AS (
    INSERT INTO realtime_streams (target_type, target_id, last_sequence)
    SELECT 'user_happenings', user_id, 1 FROM event_participants
    WHERE event_id = sqlc.arg(event_id) AND user_id <> sqlc.arg(sender_id)
    ON CONFLICT (target_type, target_id) DO UPDATE SET last_sequence = realtime_streams.last_sequence + 1
    RETURNING target_id, last_sequence
)
INSERT INTO realtime_outbox (target_type, target_id, sequence, payload)
SELECT 'user_happenings', target_id, last_sequence, '{}' FROM streams;

-- name: ListChats :one
-- The chats of every plan you are in, until a week after it starts. Latest message first,
-- then plans nobody has written in, soonest first.
WITH chats AS (
    SELECT events.id, events.title, events.starts_at, events.host_id, places.name AS place_name, status.slug AS status,
        (SELECT count(*) FROM messages WHERE messages.event_id = events.id
            AND messages.sequence > membership.last_read_sequence AND messages.user_id <> membership.user_id) AS unread_count,
        latest.id AS message_id, latest.body, latest.sequence, latest.created_at, latest.user_id AS sender_id,
        senders.display_name AS sender_name
    FROM event_participants AS membership
    JOIN events ON events.id = membership.event_id
    JOIN places ON places.id = events.place_id
    JOIN status ON status.id = events.status_id
    LEFT JOIN LATERAL (SELECT * FROM messages WHERE messages.event_id = events.id
        ORDER BY messages.sequence DESC LIMIT 1) AS latest ON true
    LEFT JOIN users AS senders ON senders.id = latest.user_id
    WHERE membership.user_id = sqlc.arg(user_id) AND events.starts_at > now() - interval '7 days'
)
SELECT jsonb_build_object(
    'unread_chats', count(*) FILTER (WHERE unread_count > 0),
    'chats', COALESCE(jsonb_agg(jsonb_build_object(
        'event', jsonb_build_object('id', id, 'title', title, 'starts_at', starts_at,
            'place_name', place_name, 'status', status, 'is_host', host_id = sqlc.arg(user_id)),
        'unread_count', unread_count,
        'last_message', CASE WHEN message_id IS NOT NULL THEN jsonb_build_object(
            'id', message_id, 'body', left(body, 200), 'sequence', sequence::text,
            'created_at', created_at, 'sender_name', sender_name,
            'from_you', sender_id = sqlc.arg(user_id), 'from_host', sender_id = host_id) END
        ) ORDER BY created_at DESC NULLS LAST, starts_at, id), '[]'::jsonb)
)::jsonb AS page
FROM chats;

-- name: MarkChatRead :execrows
-- Never moves back, and never past the newest message.
UPDATE event_participants SET last_read_sequence = GREATEST(last_read_sequence, LEAST(sqlc.arg(sequence)::bigint,
    COALESCE((SELECT last_sequence FROM realtime_streams
        WHERE target_type = 'event_messages' AND target_id = sqlc.arg(event_id)), 0)))
WHERE event_id = sqlc.arg(event_id) AND user_id = sqlc.arg(user_id);
