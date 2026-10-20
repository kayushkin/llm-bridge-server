-- Create-only: safe to run on every boot.

CREATE TABLE IF NOT EXISTS namespaces (
    name              TEXT PRIMARY KEY,
    description       TEXT NOT NULL DEFAULT '',
    -- JSON array of first segments no short name in this namespace may use.
    reserved_segments TEXT NOT NULL DEFAULT '[]',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS short_names (
    seq           INTEGER PRIMARY KEY AUTOINCREMENT,
    id            TEXT NOT NULL UNIQUE,
    namespace     TEXT NOT NULL REFERENCES namespaces(name),
    path          TEXT NOT NULL,
    -- The first segment, kept so a reservation can be checked against it.
    first_segment TEXT NOT NULL,
    entity_type   TEXT NOT NULL,
    entity_id     TEXT NOT NULL,
    created_by    TEXT NOT NULL,
    reason        TEXT NOT NULL,
    created_at    INTEGER NOT NULL,
    superseded_at INTEGER NOT NULL DEFAULT 0,
    superseded_by TEXT NOT NULL DEFAULT '',
    -- A path is never reused, so uniqueness holds over superseded rows too.
    UNIQUE (namespace, path)
);

-- One current name per record per namespace.
CREATE UNIQUE INDEX IF NOT EXISTS short_names_one_current_per_entity
    ON short_names (namespace, entity_type, entity_id) WHERE superseded_at = 0;

CREATE INDEX IF NOT EXISTS short_names_by_entity
    ON short_names (entity_type, entity_id);
