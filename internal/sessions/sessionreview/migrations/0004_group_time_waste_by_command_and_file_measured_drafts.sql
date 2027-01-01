-- Slow steps, reruns and cut-off commands are counted per command of a
-- repository, so a proposal names one app's one build, test or deploy. An
-- agent that read the command's scripts and timed its parts files the draft,
-- with what it measured.

-- What the step ran, as command_name.go names it: `go test ./internal/server`.
-- Empty for a step that ran no test, build, deploy or render it can name.
ALTER TABLE session_time_steps ADD COLUMN command_name text NOT NULL DEFAULT '';

ALTER TABLE time_waste_groups ADD COLUMN command_name text NOT NULL DEFAULT '';
ALTER TABLE time_waste_groups DROP CONSTRAINT time_waste_groups_review_run_seq_waste_kind_repository_id_s_key;
ALTER TABLE time_waste_groups ADD CONSTRAINT time_waste_groups_one_per_key
    UNIQUE (review_run_seq, waste_kind, repository_id, step_kind, command_name, machine_id, harness);

-- What the agent that drafted a time proposal measured, and which principal
-- it acted as. NULL on a draft a model wrote from counts alone.
ALTER TABLE change_proposals ADD COLUMN measurement jsonb CHECK (measurement IS NULL OR jsonb_typeof(measurement) = 'object');
ALTER TABLE change_proposals ADD COLUMN drafted_by text COLLATE "C" NOT NULL DEFAULT '';

-- The profiles a run and a later check can still read are read again, so
-- their steps get names: the profiler takes a session whose last activity is
-- later than the one its profile was read at. Older steps keep none.
UPDATE session_time_profiles SET session_last_active = 'epoch', profiled_at = 'epoch'
WHERE excluded_reason = '' AND last_event_at > now() - interval '45 days';
