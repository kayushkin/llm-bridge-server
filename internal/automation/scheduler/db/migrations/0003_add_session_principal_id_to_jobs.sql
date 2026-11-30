-- An agent job may name the principal its sessions run as. Empty takes the
-- server's scheduler.agent_job_principal_id, as every job did before. A job
-- whose prompt reads messages strangers write names a principal that holds
-- only the grants it needs, not the operator.
ALTER TABLE jobs ADD COLUMN session_principal_id text NOT NULL DEFAULT '';
