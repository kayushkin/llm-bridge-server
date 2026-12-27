-- The images and PDFs an event carries are kept once, as files in file-store,
-- instead of as base64 in its body, where each was written up to three times.
-- Where a file stood, the body holds session-log-file:sha256:<its SHA-256>, and
-- this column lists the files taken out. NULL is a body stored whole. Only a
-- file the column lists is ever put back, so an event that merely mentions such
-- a marker reads as it was sent. store/kept_files.go is the code.
ALTER TABLE events ADD COLUMN kept_file_sha256s text[];

-- How far the pass over the events stored before (or stored whole because
-- file-store could not be asked) has read, and what it has moved out.
CREATE TABLE kept_files_pass (
    only_row                 boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    checked_through_event_id bigint NOT NULL DEFAULT 0,
    events_changed           bigint NOT NULL DEFAULT 0,
    body_bytes_before        bigint NOT NULL DEFAULT 0,
    body_bytes_after         bigint NOT NULL DEFAULT 0,
    updated_at               timestamptz NOT NULL DEFAULT now()
);
INSERT INTO kept_files_pass DEFAULT VALUES;
