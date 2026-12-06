-- A username people can sign in with instead of their email, and the name shown
-- on their events. Unique ignoring case. Existing (demo) users have none.
ALTER TABLE users
    ADD COLUMN username text CHECK (username ~ '^[A-Za-z0-9._]{3,30}$');
CREATE UNIQUE INDEX users_username_key ON users (lower(username));
