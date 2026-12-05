-- One row per running server instance. The worker number (0-31) is the
-- instance's slot: it goes into every id the instance makes, so a slot must
-- never be held by two live instances. A slot is free when its heartbeat is old.
CREATE TABLE cluster_nodes (
    worker       integer PRIMARY KEY CHECK (worker BETWEEN 0 AND 31),
    instance_id  text        NOT NULL UNIQUE,
    name         text        NOT NULL,
    addr         text        NOT NULL,
    version      text        NOT NULL,
    started_at   timestamptz NOT NULL DEFAULT now(),
    heartbeat_at timestamptz NOT NULL DEFAULT now()
);
