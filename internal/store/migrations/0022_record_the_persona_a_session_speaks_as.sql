-- The character a session's conversation was started as: the agent-store slug
-- and the name it went by then. '' for a session given none.
ALTER TABLE sessions ADD COLUMN persona_agent_slug text COLLATE "C" NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN persona_name text COLLATE "C" NOT NULL DEFAULT '';
