-- What each harness's own program last said it offers
-- (internal/automation/backgroundwork/harnesstasks reads it by running the
-- harness's wrapper with -models): its models in its order, with each one's
-- efforts and whether it has persistent mode. Every picker of a model or an
-- effort is drawn from it. One row per harness, replaced by each read.
-- harness is llm-bridge's harness id, such as codex; models is a JSON array
-- of msg.HarnessModel.
CREATE TABLE harness_model_lists (
    harness         text COLLATE "C" PRIMARY KEY,
    program_version text COLLATE "C" NOT NULL,
    models          jsonb NOT NULL,
    read_at         timestamptz NOT NULL
);
