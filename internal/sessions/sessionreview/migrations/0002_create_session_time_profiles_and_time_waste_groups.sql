-- The time lens: where each session's time went, read from its events alone
-- (time_profile.go); the folders that say which repository a step ran in;
-- the kinds of wasted time a review run groups; and change proposals that
-- aim at one of those groups instead of a failure kind. A time waste group's
-- public id is time_waste_group_000001.

-- One profile per session: how far through its events it was read, and the
-- facts it was read with. A session with excluded_reason set has no slices,
-- steps or silences.
CREATE TABLE session_time_profiles (
    session_id                text COLLATE "C" PRIMARY KEY,
    -- The session log's id of the newest event the profile read.
    profiled_through_event_id bigint NOT NULL,
    -- The session's last activity as listed before its events were read:
    -- a later one means events the profile has not read.
    session_last_active       timestamptz NOT NULL,
    profiled_at               timestamptz NOT NULL DEFAULT now(),
    machine_id                text COLLATE "C" NOT NULL DEFAULT '',
    instance_id               text COLLATE "C" NOT NULL DEFAULT '',
    harness                   text NOT NULL DEFAULT '',
    -- repo-store's id of the repository of the session's working folder,
    -- 0 when the folder is in none.
    repository_id             bigint NOT NULL DEFAULT 0,
    first_event_at            timestamptz,
    last_event_at             timestamptz,
    status_event_count        integer NOT NULL DEFAULT 0,
    -- Why the session was left out: harness_subagent (its parent's profile
    -- counts the wait for it), no_status_events, or session_unknown.
    excluded_reason           text NOT NULL DEFAULT ''
        CHECK (excluded_reason IN ('', 'harness_subagent', 'no_status_events', 'session_unknown'))
);
CREATE INDEX session_time_profiles_last_event ON session_time_profiles (last_event_at);

-- Seconds one session spent on one category on one UTC day: an active state,
-- a kind of foreground step (each moment once) or a kind of background step.
CREATE TABLE session_time_slices (
    session_id     text COLLATE "C" NOT NULL REFERENCES session_time_profiles (session_id) ON DELETE CASCADE,
    day            date NOT NULL,
    measure        text NOT NULL CHECK (measure IN ('state', 'foreground_step', 'background_step')),
    category       text NOT NULL,
    repository_id  bigint NOT NULL,
    seconds        double precision NOT NULL CHECK (seconds >= 0),
    PRIMARY KEY (session_id, day, measure, category, repository_id)
);
CREATE INDEX session_time_slices_day ON session_time_slices (day);

-- Each step of five seconds or more: one timed tool call.
CREATE TABLE session_time_steps (
    session_id      text COLLATE "C" NOT NULL REFERENCES session_time_profiles (session_id) ON DELETE CASCADE,
    tool_id         text COLLATE "C" NOT NULL,
    tool_name       text NOT NULL,
    kind            text NOT NULL,
    in_background   boolean NOT NULL,
    started_at      timestamptz NOT NULL,
    ended_at        timestamptz NOT NULL CHECK (ended_at > started_at),
    repository_id   bigint NOT NULL DEFAULT 0,
    -- The agent's description of the call, or the start of its command
    -- with anything that looks like a secret blanked.
    label           text NOT NULL DEFAULT '',
    -- A hash of the command with numbers and scratch paths set aside, for
    -- telling a rerun of it.
    command_digest  text NOT NULL DEFAULT '',
    ended_as        text NOT NULL,
    -- The earlier run of the same command this one repeats with no file edit
    -- seen between.
    repeats_tool_id text COLLATE "C" NOT NULL DEFAULT '',
    PRIMARY KEY (session_id, tool_id)
);
CREATE INDEX session_time_steps_started ON session_time_steps (started_at);

-- Stretches of ten minutes or more in which a generating session sent no
-- event.
CREATE TABLE session_time_silences (
    session_id  text COLLATE "C" NOT NULL REFERENCES session_time_profiles (session_id) ON DELETE CASCADE,
    started_at  timestamptz NOT NULL,
    ended_at    timestamptz NOT NULL CHECK (ended_at > started_at),
    state       text NOT NULL,
    PRIMARY KEY (session_id, started_at)
);
CREATE INDEX session_time_silences_started ON session_time_silences (started_at);

-- Every folder a machine reported as a copy of a repository, kept after the
-- copy is gone: a worktree is often removed before its session is profiled.
CREATE TABLE repository_folders_seen (
    machine_id     text COLLATE "C" NOT NULL,
    path           text COLLATE "C" NOT NULL,
    -- repo-store's id of the copy's repository as last matched by its
    -- remote, 0 when none matched.
    repository_id  bigint NOT NULL,
    first_seen_at  timestamptz NOT NULL DEFAULT now(),
    last_seen_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (machine_id, path)
);

-- One kind of wasted time for one repository, machine or harness in one run.
CREATE TABLE time_waste_groups (
    seq                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    review_run_seq       bigint NOT NULL REFERENCES review_runs (seq),
    waste_kind           text NOT NULL,
    -- The group's key, as its waste kind counts it: a repository (with the
    -- step kind for a slow step), a machine, or a harness. The parts the
    -- kind does not count by are 0 or empty.
    repository_id        bigint NOT NULL DEFAULT 0,
    step_kind            text NOT NULL DEFAULT '',
    machine_id           text COLLATE "C" NOT NULL DEFAULT '',
    harness              text NOT NULL DEFAULT '',
    seconds              double precision NOT NULL,
    -- Sessions that each lost at least the kind's per-session minimum.
    session_count        integer NOT NULL,
    -- Whether the group passed its kind's bar when the run counted it.
    earns_proposal       boolean NOT NULL,
    -- The sessions that lost the most and the longest steps or silences.
    evidence             jsonb NOT NULL CHECK (jsonb_typeof(evidence) = 'object'),
    -- The proposal this group started or was already covered by, 0 for none.
    change_proposal_seq  bigint NOT NULL DEFAULT 0,
    UNIQUE (review_run_seq, waste_kind, repository_id, step_kind, machine_id, harness)
);

-- A proposal aims at a failure group or at a time waste group, never both.
ALTER TABLE change_proposals ALTER COLUMN failure_group_seq DROP NOT NULL;
ALTER TABLE change_proposals ADD COLUMN time_waste_group_seq bigint REFERENCES time_waste_groups (seq);
ALTER TABLE change_proposals ADD CONSTRAINT change_proposals_aim_at_one_group CHECK (
    (failure_group_seq IS NOT NULL AND time_waste_group_seq IS NULL AND failure_kind <> '')
    OR (failure_group_seq IS NULL AND time_waste_group_seq IS NOT NULL AND failure_kind = ''));
CREATE INDEX change_proposals_time_waste_group ON change_proposals (time_waste_group_seq) WHERE time_waste_group_seq IS NOT NULL;
