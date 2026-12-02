-- End-to-end encrypted direct messages: device keys, per-device ciphertext,
-- message franking for abuse reports, and the reports themselves.

-- One DM channel per pair of users ("uA:uB", ids sorted).
ALTER TABLE channels ADD COLUMN dm_key text UNIQUE;

ALTER TABLE messages
    ADD COLUMN encrypted           boolean NOT NULL DEFAULT false,
    ADD COLUMN expires_at          timestamptz,
    ADD COLUMN franking_commitment bytea,
    ADD COLUMN franking_tag        bytea;
CREATE INDEX messages_expires_idx ON messages (expires_at) WHERE expires_at IS NOT NULL;

-- A device is one installation of a client with its own identity key.
-- The server stores public keys only and never interprets them.
CREATE TABLE devices (
    id                    text        PRIMARY KEY,
    user_id               text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name                  text        NOT NULL DEFAULT '',
    registration_id       integer     NOT NULL,
    identity_key          bytea       NOT NULL,
    signed_prekey_id      integer     NOT NULL,
    signed_prekey         bytea       NOT NULL,
    signed_prekey_sig     bytea       NOT NULL,
    kyber_prekey_id       integer,
    kyber_prekey          bytea,
    kyber_prekey_sig      bytea,
    created_at            timestamptz NOT NULL DEFAULT now(),
    last_seen_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX devices_user_idx ON devices (user_id);

CREATE TABLE one_time_prekeys (
    device_id  text    NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    key_id     integer NOT NULL,
    public_key bytea   NOT NULL,
    PRIMARY KEY (device_id, key_id)
);

-- The encrypted payload of a message for one receiving device.
CREATE TABLE message_envelopes (
    message_id text     NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    device_id  text     NOT NULL REFERENCES devices(id)  ON DELETE CASCADE,
    type       smallint NOT NULL,
    body       bytea    NOT NULL,
    PRIMARY KEY (message_id, device_id)
);
CREATE INDEX message_envelopes_device_idx ON message_envelopes (device_id);

-- Opaque, client-encrypted key backup (one per user).
CREATE TABLE key_backups (
    user_id    text        PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    version    integer     NOT NULL,
    blob       bytea       NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Abuse reports. They deliberately keep their own copy of the evidence, so a
-- report survives the reported message being deleted or expiring.
CREATE TABLE message_reports (
    id          text        PRIMARY KEY,
    message_id  text        NOT NULL,
    channel_id  text        NOT NULL,
    guild_id    text,
    reporter_id text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    accused_id  text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    category    text        NOT NULL,
    reason      text        NOT NULL DEFAULT '',
    context     text        NOT NULL DEFAULT '',
    encrypted   boolean     NOT NULL,
    verified    boolean     NOT NULL,
    evidence    bytea       NOT NULL,           -- plaintext of the reported message
    status      text        NOT NULL DEFAULT 'open',
    note        text        NOT NULL DEFAULT '',
    resolved_by text,
    resolved_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (reporter_id, message_id)
);
CREATE INDEX message_reports_status_idx ON message_reports (status, created_at DESC);
