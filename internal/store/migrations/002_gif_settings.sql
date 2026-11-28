-- Runtime override for the GIF provider (single row), editable by staff.
CREATE TABLE gif_settings (
    id         smallint    PRIMARY KEY CHECK (id = 1),
    settings   jsonb       NOT NULL,
    updated_by text,
    updated_at timestamptz NOT NULL DEFAULT now()
);
