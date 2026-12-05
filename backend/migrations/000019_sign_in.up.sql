-- Accounts: email and password with an emailed verification code, or Google/Apple.
-- Server-side sessions identify a signed-in device. Existing (demo) users have no
-- email and cannot sign in.

ALTER TABLE users
    ADD COLUMN email text CHECK (email = lower(btrim(email)) AND email LIKE '%_@_%'),
    ADD COLUMN email_verified_at timestamptz,
    -- argon2id in PHC string form. Null for accounts that only use Google or Apple.
    ADD COLUMN password_hash text,
    ADD CONSTRAINT users_email_key UNIQUE (email),
    ADD CONSTRAINT users_verified_email_present CHECK (email_verified_at IS NULL OR email IS NOT NULL);

CREATE TYPE auth_provider AS ENUM ('google', 'apple');

-- A Google or Apple account linked to a user. `subject` is the provider's stable
-- account ID (the token's "sub"); emails can change, subjects do not.
CREATE TABLE auth_identities (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id),
    provider auth_provider NOT NULL,
    subject text NOT NULL CHECK (length(subject) > 0),
    -- The email the provider reported when the account was linked, for support.
    email text,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT auth_identities_provider_subject_key UNIQUE (provider, subject)
);
CREATE TRIGGER manage_timestamps BEFORE INSERT OR UPDATE ON auth_identities
    FOR EACH ROW EXECUTE FUNCTION manage_row_timestamps();
CREATE INDEX auth_identities_user_idx ON auth_identities(user_id);

CREATE TYPE email_code_purpose AS ENUM ('verify_email', 'reset_password');

-- One row per code emailed. Only an HMAC of the code is stored.
CREATE TABLE email_codes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email text NOT NULL CHECK (email = lower(btrim(email))),
    purpose email_code_purpose NOT NULL,
    code_hash bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    failed_attempts integer NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
    consumed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp()
);
CREATE TRIGGER manage_timestamps BEFORE INSERT OR UPDATE ON email_codes
    FOR EACH ROW EXECUTE FUNCTION manage_row_timestamps();
CREATE INDEX email_codes_email_purpose_created_idx ON email_codes(email, purpose, created_at);

-- One row per signed-in device. Only a SHA-256 of the session token is stored.
CREATE TABLE sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id),
    token_hash bytea NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_used_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp()
);
CREATE TRIGGER manage_timestamps BEFORE INSERT OR UPDATE ON sessions
    FOR EACH ROW EXECUTE FUNCTION manage_row_timestamps();
CREATE INDEX sessions_user_idx ON sessions(user_id);
