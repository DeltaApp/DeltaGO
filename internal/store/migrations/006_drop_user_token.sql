-- The one-year token kept on the user row is gone: access tokens are short
-- lived and belong to a session (see 005_sessions.sql).
ALTER TABLE users DROP COLUMN token;
