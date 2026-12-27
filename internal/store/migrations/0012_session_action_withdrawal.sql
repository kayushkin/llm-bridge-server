-- A button taken back before anyone confirmed it, because it was out of date:
-- its state is withdrawn, and these say when and why.
ALTER TABLE session_actions ADD COLUMN withdrawn_at timestamptz;
ALTER TABLE session_actions ADD COLUMN withdrawn_reason text COLLATE "C" NOT NULL DEFAULT '';
