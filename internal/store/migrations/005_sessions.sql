-- Sign-in sessions behind short-lived access tokens.
--
-- A session is created by login/register with "session": "cookie" | "token".
-- The client holds an opaque refresh token; only its SHA-256 is stored. Every
-- refresh replaces the token (rotation) and keeps the previous hash for a few
-- seconds so a retried request is not mistaken for theft. Presenting an older
-- token than that revokes the whole session.
CREATE TABLE sessions (
    id             text        PRIMARY KEY,
    user_id        text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    mode           text        NOT NULL CHECK (mode IN ('cookie', 'token')),
    refresh_hash   bytea       NOT NULL UNIQUE,
    prev_hash      bytea,
    -- The current refresh token, encrypted by the server, kept for a few seconds
    -- after a rotation so a retried refresh gets the same token again (the first
    -- answer may have been lost). Cleared by the sweeper after a minute.
    replay         bytea,
    rotated_at     timestamptz,
    user_agent     text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    last_used_at   timestamptz NOT NULL DEFAULT now(),
    -- idle lifetime: moved forward on every refresh, never past max_expires_at
    expires_at     timestamptz NOT NULL,
    -- absolute lifetime: the user must sign in again after this
    max_expires_at timestamptz NOT NULL,
    revoked_at     timestamptz
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_prev_hash_idx ON sessions (prev_hash) WHERE prev_hash IS NOT NULL;
