-- Initial PostgreSQL schema for Delta.
-- ids are the prefixed snowflake strings used by the API (u..., g..., c..., m...).

CREATE TABLE users (
    id         text PRIMARY KEY,
    username   text        NOT NULL UNIQUE,
    handle     text        NOT NULL UNIQUE,
    avatar     text        NOT NULL DEFAULT '',
    roles      integer     NOT NULL DEFAULT 0,
    password   text        NOT NULL,
    disabled   boolean     NOT NULL DEFAULT false,
    deleted    boolean     NOT NULL DEFAULT false,
    bot        boolean     NOT NULL DEFAULT false,
    system     boolean     NOT NULL DEFAULT false,
    token      text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE guilds (
    id         text PRIMARY KEY,
    name       text        NOT NULL,
    icon       text,
    owner_id   text        NOT NULL REFERENCES users (id),
    deleted    boolean     NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE guild_members (
    guild_id  text        NOT NULL REFERENCES guilds (id) ON DELETE CASCADE,
    user_id   text        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    joined_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (guild_id, user_id)
);
CREATE INDEX guild_members_user_idx ON guild_members (user_id);

-- guild_id is NULL for direct-message channels.
-- type: 0 DM, 1 TEXT, 2 VOICE. permissions: bit 0 = PUBLIC.
CREATE TABLE channels (
    id                text PRIMARY KEY,
    guild_id          text REFERENCES guilds (id) ON DELETE CASCADE,
    name              text     NOT NULL,
    type              smallint NOT NULL DEFAULT 1,
    permissions       integer  NOT NULL DEFAULT 1,
    messages          integer  NOT NULL DEFAULT 0,
    sticky_message_id text
);
CREATE INDEX channels_guild_idx ON channels (guild_id);

CREATE TABLE channel_members (
    channel_id text NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    user_id    text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (channel_id, user_id)
);
CREATE INDEX channel_members_user_idx ON channel_members (user_id);

CREATE TABLE messages (
    id         text PRIMARY KEY,
    channel_id text        NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    guild_id   text,
    author_id  text        NOT NULL REFERENCES users (id),
    content    text        NOT NULL DEFAULT '',
    embeds     jsonb       NOT NULL DEFAULT '[]',
    system     boolean     NOT NULL DEFAULT false,
    ephemeral  boolean     NOT NULL DEFAULT false,
    mentions   jsonb       NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX messages_channel_created_idx ON messages (channel_id, created_at, id);
CREATE INDEX messages_channel_id_idx ON messages (channel_id, id);

ALTER TABLE channels
    ADD CONSTRAINT channels_sticky_fk
    FOREIGN KEY (sticky_message_id) REFERENCES messages (id) ON DELETE SET NULL;

-- Replaces the original readBy array on messages.
CREATE TABLE message_reads (
    message_id text NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    user_id    text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (message_id, user_id)
);
CREATE INDEX message_reads_user_idx ON message_reads (user_id);
