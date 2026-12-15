-- Runs once in a new database, as the manager.
CREATE TABLE IF NOT EXISTS schema_note (created timestamptz NOT NULL DEFAULT now());
