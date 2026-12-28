-- The instance a hand_off_session button moves its target to; empty for one
-- that only changes the model, and for every other type.
ALTER TABLE session_actions ADD COLUMN instance_id text COLLATE "C" NOT NULL DEFAULT '';
