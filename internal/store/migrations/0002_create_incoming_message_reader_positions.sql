-- Where each of the bridge's own readers of the incoming_messages module
-- stands: the position of the last message it handled. A reader saves it in
-- the transaction that keeps what the messages caused, so after a restart it
-- reads on from exactly there. The messages themselves are in that module.
CREATE TABLE incoming_message_reader_positions (
    reader_name text COLLATE "C" PRIMARY KEY,
    position    bigint NOT NULL,
    updated_at  timestamptz NOT NULL
);
