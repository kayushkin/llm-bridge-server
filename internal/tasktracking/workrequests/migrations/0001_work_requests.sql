-- Every change inserts one revision. The primary key lets only one writer
-- succeed against the revision that both callers read.
CREATE TABLE revisions (
    id text NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    requester_id text NOT NULL,
    assignee_id text NOT NULL,
    title text NOT NULL,
    instructions text NOT NULL,
    request_type text NOT NULL,
    issue_id text NOT NULL,
    project_id text NOT NULL,
    parent_request_id text NOT NULL,
    session_ids text[] NOT NULL,
    status text NOT NULL,
    response text NOT NULL,
    action text NOT NULL,
    actor_id text NOT NULL,
    note text NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (id, revision)
);

CREATE INDEX revisions_assignee ON revisions (assignee_id, id);
CREATE INDEX revisions_requester ON revisions (requester_id, id);
CREATE INDEX revisions_issue ON revisions (issue_id, id) WHERE issue_id <> '';
CREATE INDEX revisions_project ON revisions (project_id, id) WHERE project_id <> '';
