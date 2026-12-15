-- A chat link's inbound message keeps the platform's id of the message it was
-- sent as a reply to (Discord's reply), empty for a message that replies to
-- nothing. An account chat's administrator answers a question the chat asked
-- by replying to the message that carried it (internal/chatlinks,
-- administrator_answers_by_reply.go), and this is how the sweep knows which
-- message that was.
ALTER TABLE chat_link_messages
    ADD COLUMN replies_to_platform_message_id text COLLATE "C" NOT NULL DEFAULT '';
