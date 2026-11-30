-- A decision: a question that had to be settled for work to go on, what was
-- decided and who decided it. One is written when an orchestrator decides
-- (it records the decision before it acts on it) and when the capture pass
-- finds a question a person answered in a chat. A decision is never
-- rewritten: one that turns out wrong is reversed, and stays on the log as
-- reversed. Its public id is decision_ and its number (FormatRecordID).
CREATE TABLE decisions (
    number           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    question         text NOT NULL,                      -- what had to be decided
    answer           text NOT NULL,                      -- what was decided
    why              text NOT NULL DEFAULT '',           -- the decider's reason
    decider_kind     text NOT NULL,                      -- person | orchestrator | project_orchestrator
    -- Who decided: a principal-store id for a person, the deciding session's
    -- id for an orchestrator. '' when the source of a person's decision does
    -- not say who.
    decided_by       text NOT NULL DEFAULT '',
    session_id       text NOT NULL DEFAULT '',           -- the session the question arose in; '' when none
    project_number   bigint REFERENCES projects (number), -- the project it was decided for; NULL when none was named
    goal_number      bigint REFERENCES goals (number),   -- the goal it serves; NULL when none
    -- Where a captured decision was read from in this server: an answered
    -- question signal or an answered loose end, by its id.
    source_type      text NOT NULL DEFAULT '',           -- '' | signal | loose_end
    source_ref       text NOT NULL DEFAULT '',
    state            text NOT NULL,                      -- stands | reversed
    decided_at       bigint NOT NULL,                    -- unix seconds
    recorded_by      text NOT NULL DEFAULT '',
    created_at       bigint NOT NULL,
    reversed_by      text NOT NULL DEFAULT '',
    reversed_at      bigint NOT NULL DEFAULT 0,
    reversed_because text NOT NULL DEFAULT ''
);
CREATE INDEX decisions_session_index ON decisions (session_id, decided_at);
CREATE INDEX decisions_project_index ON decisions (project_number, decided_at);
CREATE INDEX decisions_goal_index ON decisions (goal_number, decided_at);
-- One decision per source: the capture pass never records an answer twice,
-- and never records one an orchestrator already recorded as its own.
CREATE UNIQUE INDEX decisions_source_index ON decisions (source_type, source_ref) WHERE source_type <> '';
