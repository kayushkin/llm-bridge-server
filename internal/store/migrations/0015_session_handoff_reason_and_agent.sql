-- Who moved a session and why. An agent that manages other sessions (the
-- orchestrator) can hand one off, acting for its principal: the row names the
-- session that agent runs in and the sentence it gave. Both are empty for a
-- handoff a person made without saying why.
ALTER TABLE session_handoffs
    ADD COLUMN requested_by_agent_of_session_id text COLLATE "C" NOT NULL DEFAULT '',
    ADD COLUMN reason                           text NOT NULL DEFAULT '';
