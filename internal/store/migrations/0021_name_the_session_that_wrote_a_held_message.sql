-- The session whose agent wrote a held message, '' when none did, so the
-- replay records it as the message's sender.
ALTER TABLE held_messages ADD COLUMN sender_session_id text COLLATE "C" NOT NULL DEFAULT '';
