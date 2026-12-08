-- The machine a repository's sessions run on: a harness-store machine id, or
-- empty for this server's own machine.
ALTER TABLE repos ADD COLUMN home_machine_id TEXT NOT NULL DEFAULT '';
