-- A response that turned out to be written by another session's agent, not by
-- the person whose principal it was sent as. Until 2027-01-01 the server
-- stamped such a message with the principal alone, so the recorder took it for
-- that person's words; since then a message carries the session that wrote it
-- and is never recorded. A marked row is kept, and every reader leaves it out.
ALTER TABLE person_responses
    ADD COLUMN session_written_reason      text NOT NULL DEFAULT '', -- how that is known; '' on a person's own message
    ADD COLUMN session_written_by          text NOT NULL DEFAULT '', -- the session that wrote it, '' when not known
    ADD COLUMN session_written_marked_by   text NOT NULL DEFAULT '', -- who marked it: a principal, session:<id> or a program
    ADD COLUMN session_written_marked_at   bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT person_responses_session_written_mark CHECK ((session_written_reason = '') = (session_written_marked_at = 0));
CREATE INDEX person_responses_session_written_index ON person_responses (event_id) WHERE session_written_reason <> '';
