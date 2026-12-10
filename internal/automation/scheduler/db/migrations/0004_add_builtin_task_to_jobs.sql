-- A built-in job runs a task compiled into the server (backgroundwork) instead
-- of a shell command or an agent session. builtin_task names the task's key;
-- '' for every other job. The server creates one job per scheduled task, so a
-- key may name at most one job.
ALTER TABLE jobs ADD COLUMN builtin_task text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX jobs_builtin_task ON jobs (builtin_task) WHERE builtin_task <> '';
