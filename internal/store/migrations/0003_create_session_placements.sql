-- Where each session was started and why: the machine and instance, the
-- needs it named, who decided (the caller or this server), one sentence of
-- reason, and every machine the server weighed. Written once when the
-- session is created and never changed, since a session resumes where it
-- was placed. placement_json is msg.SessionPlacement whole.
CREATE TABLE session_placements (
    session_id     text COLLATE "C" PRIMARY KEY,
    placement_json text NOT NULL,
    decided_at     timestamptz NOT NULL
);
