-- What another service hands this server, one row per message, in the order
-- they were accepted. position is the order: a reader keeps the last position
-- it handled, in its own module, and reads on from there.
--
-- (kind, source_message_id) is the sender's id for the message, so a second
-- delivery of the same message is a repeat and adds nothing. body is the JSON
-- the sender sent, kept as it was sent.
CREATE TABLE incoming_messages (
    position                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind                      text NOT NULL,
    source_message_id         text NOT NULL,
    body                      json NOT NULL,
    delivered_by_principal_id text NOT NULL,
    accepted_at               timestamptz NOT NULL,
    UNIQUE (kind, source_message_id)
);

CREATE INDEX idx_incoming_messages_kind_position ON incoming_messages (kind, position);
