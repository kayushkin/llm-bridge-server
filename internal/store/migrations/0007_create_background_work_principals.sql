-- Background work's worker programs
-- (internal/automation/backgroundwork/workerprograms): each task that runs an
-- installed program acts as a service principal of its own, and the server
-- issues that principal a token of its own at each start.
--
-- background_work_principals says which principal a task acts as. The server
-- writes a row the first time a task runs with none, naming the principal it
-- made in principal-store; an administrator replaces it with
-- PUT /background-work/tasks/{key}/principal. principal_id is principal-store's
-- principal_000001, in another module, so there is no foreign key.
CREATE TABLE background_work_principals (
    task_key     text COLLATE "C" PRIMARY KEY,
    principal_id text COLLATE "C" NOT NULL,
    recorded_by  text COLLATE "C" NOT NULL,
    recorded_at  timestamptz NOT NULL
);

-- background_work_task names the task a token was issued for, when the server
-- issued it for background work, and is '' for a token an administrator
-- issued. The server revokes every live token carrying one when it starts.
ALTER TABLE service_principal_tokens
    ADD COLUMN background_work_task text COLLATE "C" NOT NULL DEFAULT '';
