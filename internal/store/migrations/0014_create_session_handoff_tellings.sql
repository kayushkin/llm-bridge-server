-- Which session's harness conversation has read what it missed, for handoffs
-- that went back to a conversation the chat had left. The harness keeps the
-- prompt that conversation began with, so what was said since goes into the
-- conversation itself (session_handoffs.carried_context), once: a row is
-- written when the harness says it has read it, and every start sends it
-- until then. A fork made before that has a row of its own.
CREATE TABLE session_handoff_tellings (
    handoff_number  bigint NOT NULL REFERENCES session_handoffs (number) ON DELETE CASCADE,
    session_id      text COLLATE "C" NOT NULL REFERENCES sessions (bridge_id) ON DELETE CASCADE,
    told_at         timestamptz NOT NULL,
    PRIMARY KEY (handoff_number, session_id)
);
CREATE INDEX session_handoff_tellings_by_session ON session_handoff_tellings (session_id);
