-- Event triggers read the incoming_messages module instead of NATS.
--
-- event_trigger_reader_positions is where the reader of each message kind
-- stands: the position of the last message it handled.
CREATE TABLE event_trigger_reader_positions (
    message_kind text NOT NULL PRIMARY KEY,
    position     bigint NOT NULL,
    updated_at   timestamptz NOT NULL
);

-- event_trigger_retries holds the messages a matching job could not take yet
-- (it was still running, or the database failed), by position, to be handled
-- again at next_attempt_at. JetStream redelivered such a message itself.
CREATE TABLE event_trigger_retries (
    message_kind    text NOT NULL,
    position        bigint NOT NULL,
    attempts        bigint NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    PRIMARY KEY (message_kind, position)
);

-- A stored trigger named a NATS subject; it names a message kind now. The one
-- subject a trigger could name, messaging.inbound, is the kind
-- chat_message_received, with the same fields. Any other subject stops the
-- migration: nothing could feed such a trigger.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM jobs WHERE event_trigger <> '' AND event_trigger <> 'null'
               AND (event_trigger::jsonb ->> 'subject') IS DISTINCT FROM 'messaging.inbound') THEN
        RAISE EXCEPTION 'a job''s event_trigger names no subject or a subject other than messaging.inbound; it cannot be moved to a message kind';
    END IF;
END $$;

UPDATE jobs
SET event_trigger = jsonb_build_object(
        'message_kind', 'chat_message_received',
        'conditions', event_trigger::jsonb -> 'conditions')::text
WHERE event_trigger <> '' AND event_trigger <> 'null';
