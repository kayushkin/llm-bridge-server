-- The schema of a standalone project-store's SQLite file, for the import tests.
-- Hands out each id number once, so an id written on a card never comes to
-- mean a different project.
CREATE TABLE IF NOT EXISTS id_sequences (
    name TEXT PRIMARY KEY,
    next INTEGER NOT NULL
);

-- A project: what it is for. What happens in it is not stored here; it is
-- worked out from what the project owns (project_links) and from the cards
-- kanban-store links to it.
CREATE TABLE IF NOT EXISTS projects (
    id                 TEXT PRIMARY KEY,          -- project_000001
    name               TEXT NOT NULL,
    kind               TEXT NOT NULL,             -- project | stream
    parent_id          TEXT REFERENCES projects (id),
    goal               TEXT NOT NULL DEFAULT '',
    done_when          TEXT NOT NULL DEFAULT '',
    stage              TEXT NOT NULL,
    -- The share of all spend the user means this project to take, 0 to 1;
    -- NULL when nobody set one.
    spend_target_share REAL,
    created_by         TEXT NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    archived_at        INTEGER NOT NULL DEFAULT 0
);

-- What a project owns, each thing named by the id its own store gave it.
-- label is the owner's name for it when linked, for display only.
CREATE TABLE IF NOT EXISTS project_links (
    id          INTEGER PRIMARY KEY,
    project_id  TEXT NOT NULL REFERENCES projects (id),
    entity_type TEXT NOT NULL,
    entity_ref  TEXT NOT NULL,
    label       TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    created_by  TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    UNIQUE (project_id, entity_type, entity_ref)
);
CREATE INDEX IF NOT EXISTS project_links_by_entity ON project_links (entity_type, entity_ref);

-- Every change to a project's own fields, oldest first: how its stage moved
-- and who moved it.
CREATE TABLE IF NOT EXISTS project_changes (
    id         INTEGER PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects (id),
    field      TEXT NOT NULL,
    old_value  TEXT NOT NULL,
    new_value  TEXT NOT NULL,
    changed_by TEXT NOT NULL DEFAULT '',
    changed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS project_changes_by_project ON project_changes (project_id, id);

-- Next steps a model proposed for a project, kept until a person accepts one
-- (it becomes a noteboard todo linked to the project, note_id) or dismisses
-- it. A later round of suggestions supersedes the proposals still undecided.
CREATE TABLE IF NOT EXISTS suggestions (
    id         TEXT PRIMARY KEY,                  -- suggestion_000001
    project_id TEXT NOT NULL REFERENCES projects (id),
    title      TEXT NOT NULL,
    why        TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL,                     -- proposed | accepted | dismissed | superseded
    model      TEXT NOT NULL DEFAULT '',          -- the model that answered
    requested_by TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    decided_by TEXT NOT NULL DEFAULT '',
    decided_at INTEGER NOT NULL DEFAULT 0,
    note_id    TEXT NOT NULL DEFAULT ''           -- noteboard todo made on accept
);
CREATE INDEX IF NOT EXISTS suggestions_by_project ON suggestions (project_id, status, id);

-- What the session filer concluded about one chat session, each time it
-- judged it: filed it under a project by itself, proposed a project (or none)
-- for a person to decide, or found nothing to file. A row is never rewritten
-- to a new verdict: a later judgment of the same session is a new row, and
-- the proposal before it that nobody decided on becomes superseded.
CREATE TABLE IF NOT EXISTS session_filings (
    id            TEXT PRIMARY KEY,               -- session_filing_000001
    session_id    TEXT NOT NULL,                  -- llm-bridge-server's id, br_…
    session_label TEXT NOT NULL DEFAULT '',       -- the session's name when judged, for display only
    evidence      TEXT NOT NULL,                  -- brief | name | none
    goal          TEXT NOT NULL DEFAULT '',       -- the brief's overall goal as judged; '' without a brief
    repo_store_ids TEXT NOT NULL DEFAULT '[]',    -- JSON array: repo-store ids of the repos the session moved refs in
    project_id    TEXT NOT NULL DEFAULT '',       -- the project picked; '' when none fits
    confidence    REAL NOT NULL DEFAULT 0,        -- the model's odds for project_id, 0 to 1
    why           TEXT NOT NULL DEFAULT '',
    model         TEXT NOT NULL DEFAULT '',       -- the model that answered; '' when no model was asked
    status        TEXT NOT NULL,                  -- filed | proposed | accepted | dismissed | superseded | nothing_to_file
    link_id       INTEGER NOT NULL DEFAULT 0,     -- the project_links row a filed or accepted filing made or found
    filed_project_id TEXT NOT NULL DEFAULT '',    -- the project of link_id: project_id when filed, the person's choice when accepted
    created_by    TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    decided_by    TEXT NOT NULL DEFAULT '',
    decided_at    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS session_filings_by_session ON session_filings (session_id, id);
CREATE INDEX IF NOT EXISTS session_filings_by_status ON session_filings (status, id);

-- A goal of a project: something wanted that finishes. A sub-project is a
-- lasting area with its own repos; a goal is reached or dropped. A goal a
-- model or agent suggested is proposed until a person accepts or dismisses it.
CREATE TABLE IF NOT EXISTS goals (
    id             TEXT PRIMARY KEY,              -- goal_000001
    project_id     TEXT NOT NULL REFERENCES projects (id),
    parent_goal_id TEXT REFERENCES goals (id),    -- a goal of the same project; NULL at the top
    statement      TEXT NOT NULL,                 -- one sentence: what is wanted
    done_when      TEXT NOT NULL DEFAULT '',      -- how anyone can tell it is reached
    state          TEXT NOT NULL,                 -- proposed | open | reached | dropped | dismissed
    priority       INTEGER NOT NULL DEFAULT 0,    -- as noteboard's: a higher number is more urgent
    target_at      INTEGER NOT NULL DEFAULT 0,    -- unix seconds; 0 when no date is set
    created_by     TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    -- Set while the goal is reached, dropped or dismissed; cleared on reopen.
    closed_by      TEXT NOT NULL DEFAULT '',
    closed_at      INTEGER NOT NULL DEFAULT 0,
    closed_because TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS goals_by_project ON goals (project_id, state, id);

-- Every change to a goal's own fields, oldest first.
CREATE TABLE IF NOT EXISTS goal_changes (
    id         INTEGER PRIMARY KEY,
    goal_id    TEXT NOT NULL REFERENCES goals (id),
    field      TEXT NOT NULL,
    old_value  TEXT NOT NULL,
    new_value  TEXT NOT NULL,
    changed_by TEXT NOT NULL DEFAULT '',
    changed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS goal_changes_by_goal ON goal_changes (goal_id, id);

-- The work that serves a goal, each thing named by the id its own store gave
-- it: a noteboard item (usually a todo) or a session. label is the owner's
-- name for it when linked, for display only.
CREATE TABLE IF NOT EXISTS goal_links (
    id          INTEGER PRIMARY KEY,
    goal_id     TEXT NOT NULL REFERENCES goals (id),
    entity_type TEXT NOT NULL,                    -- note | session
    entity_ref  TEXT NOT NULL,
    label       TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    created_by  TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    UNIQUE (goal_id, entity_type, entity_ref)
);
CREATE INDEX IF NOT EXISTS goal_links_by_entity ON goal_links (entity_type, entity_ref);
-- A decision: a question that had to be settled for work to go on, what was
-- decided and who decided it. One is written when an orchestrator decides
-- (it records the decision before it acts on it) and when the capture pass
-- finds a question a person answered in a chat. A decision is never rewritten:
-- one that turns out wrong is reversed, and stays on the log as reversed.
CREATE TABLE IF NOT EXISTS decisions (
    id               TEXT PRIMARY KEY,            -- decision_000001
    question         TEXT NOT NULL,               -- what had to be decided
    answer           TEXT NOT NULL,               -- what was decided
    why              TEXT NOT NULL DEFAULT '',    -- the decider's reason
    decider_kind     TEXT NOT NULL,               -- person | orchestrator | project_orchestrator
    -- Who decided: a principal-store id for a person, the deciding session's
    -- llm-bridge-server id for an orchestrator. '' when the source of a
    -- person's decision does not say who.
    decided_by       TEXT NOT NULL DEFAULT '',
    session_id       TEXT NOT NULL DEFAULT '',    -- the session the question arose in; '' when none
    project_id       TEXT NOT NULL DEFAULT '',    -- the project it was decided for; '' when none was named
    goal_id          TEXT NOT NULL DEFAULT '',    -- the goal it serves; '' when none
    -- Where a captured decision was read from in llm-bridge-server: an
    -- answered question signal or an answered loose end, by its id there.
    source_type      TEXT NOT NULL DEFAULT '',    -- '' | signal | loose_end
    source_ref       TEXT NOT NULL DEFAULT '',
    state            TEXT NOT NULL,               -- stands | reversed
    decided_at       INTEGER NOT NULL,
    recorded_by      TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    reversed_by      TEXT NOT NULL DEFAULT '',
    reversed_at      INTEGER NOT NULL DEFAULT 0,
    reversed_because TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS decisions_by_session ON decisions (session_id, decided_at);
CREATE INDEX IF NOT EXISTS decisions_by_project ON decisions (project_id, decided_at);
CREATE INDEX IF NOT EXISTS decisions_by_goal ON decisions (goal_id, decided_at);
-- One decision per source: the capture pass never records an answer twice, and
-- never records one an orchestrator already recorded as its own.
CREATE UNIQUE INDEX IF NOT EXISTS decisions_by_source ON decisions (source_type, source_ref) WHERE source_type != '';
