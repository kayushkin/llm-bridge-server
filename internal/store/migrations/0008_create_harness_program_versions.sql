-- Background work's harness updaters
-- (internal/automation/backgroundwork/harnesstasks): each run of a harness's
-- updater records the version of the harness's command-line program it left
-- installed and the newest release it saw, so the Background work page can
-- show the newest version between runs. One row per harness, replaced by each
-- run. harness is llm-bridge's harness id, such as claude_code.
CREATE TABLE harness_program_versions (
    harness           text COLLATE "C" PRIMARY KEY,
    installed_version text COLLATE "C" NOT NULL,
    newest_version    text COLLATE "C" NOT NULL,
    checked_at        timestamptz NOT NULL
);
