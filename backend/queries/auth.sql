-- name: LockEmailCodes :exec
-- Serializes sending codes to one email and purpose, so a burst of requests cannot get
-- past the resend wait or the hourly limit. Released when the transaction ends.
SELECT pg_advisory_xact_lock(hashtext(sqlc.arg(email)::text || ':' || sqlc.arg(purpose)::text));

-- name: CountRecentEmailCodes :one
SELECT count(*) FROM email_codes
WHERE email = $1 AND purpose = $2 AND created_at > sqlc.arg(since)::timestamptz;

-- name: CreateEmailCode :exec
INSERT INTO email_codes (email, purpose, code_hash, expires_at) VALUES ($1, $2, $3, $4);

-- name: LockLatestEmailCode :one
-- The newest unused, unexpired code for an email and purpose. Older codes stop
-- working once a new one is sent.
SELECT id, code_hash, failed_attempts FROM email_codes
WHERE email = $1 AND purpose = $2 AND consumed_at IS NULL AND expires_at > statement_timestamp()
ORDER BY created_at DESC
LIMIT 1
FOR UPDATE;

-- name: RecordFailedEmailCode :exec
UPDATE email_codes SET failed_attempts = failed_attempts + 1 WHERE id = $1;

-- name: ConsumeEmailCodes :exec
-- Uses up every outstanding code for the email and purpose, so none can be replayed.
UPDATE email_codes SET consumed_at = statement_timestamp()
WHERE email = $1 AND purpose = $2 AND consumed_at IS NULL;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = $1;

-- name: LockUserByEmail :one
SELECT * FROM users WHERE email = $1 FOR UPDATE;

-- name: GetUserByUsername :one
SELECT * FROM users WHERE lower(username) = lower(sqlc.arg(username));

-- name: UsernameTaken :one
SELECT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower(sqlc.arg(username)));

-- name: CreatePasswordUser :one
INSERT INTO users (email, username, display_name, password_hash) VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: MarkEmailVerified :exec
UPDATE users SET email_verified_at = statement_timestamp()
WHERE id = $1 AND email_verified_at IS NULL;

-- name: SetPasswordHash :exec
UPDATE users SET password_hash = $2 WHERE id = $1;

-- name: GetIdentityUser :one
SELECT users.* FROM auth_identities
JOIN users ON users.id = auth_identities.user_id
WHERE auth_identities.provider = $1 AND auth_identities.subject = $2;

-- name: CreateIdentity :exec
INSERT INTO auth_identities (user_id, provider, subject, email) VALUES ($1, $2, $3, $4);

-- name: CreateVerifiedUser :one
-- An account created by Google or Apple, whose email the provider has verified.
INSERT INTO users (email, email_verified_at, username, display_name)
VALUES ($1, statement_timestamp(), $2, $3)
RETURNING *;

-- name: CreateUserWithoutEmail :one
-- An Apple account that shares no email with us.
INSERT INTO users (username, display_name) VALUES ($1, $2)
RETURNING *;

-- name: CreateSession :exec
INSERT INTO sessions (user_id, token_hash, expires_at) VALUES ($1, $2, $3);

-- name: GetSessionUser :one
SELECT id, user_id, last_used_at FROM sessions
WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > statement_timestamp();

-- name: TouchSession :exec
UPDATE sessions SET last_used_at = statement_timestamp() WHERE id = $1;

-- name: RevokeSession :exec
UPDATE sessions SET revoked_at = statement_timestamp()
WHERE token_hash = $1 AND revoked_at IS NULL;

-- name: RevokeUserSessions :exec
UPDATE sessions SET revoked_at = statement_timestamp()
WHERE user_id = $1 AND revoked_at IS NULL;
