-- A person's response: one message a person typed or said in one of their
-- own chats, kept with a summary of the assistant's reply it answered, so a
-- project's context can carry every person's own words from every chat filed
-- under it. The recorder reads the session log in event order and writes one
-- row per message it judges a person's; the text is copied out of the log
-- (the log keeps it too, under event_id), while the reply it answered is
-- read back from the log by event range and only its summary is kept here.
-- Its public id is person_response_ and its number (FormatRecordID).
CREATE TABLE person_responses (
    number                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_id              text NOT NULL,                 -- llm-bridge-server's id, br_…
    event_id                bigint NOT NULL UNIQUE,         -- the session log's id of the user_message event
    -- Who wrote it, a principal-store id. sender_basis says how that is
    -- known: recorded, the server stamped the sender on the message;
    -- inferred, the message carries none and the session's principal is
    -- taken as its sender (a chat from before the server stamped senders, or
    -- speech a service sent as itself).
    sender_principal_id     text NOT NULL,
    sender_basis            text NOT NULL CHECK (sender_basis IN ('recorded', 'inferred')),
    sent_at                 bigint NOT NULL,                -- unix seconds, when the session log recorded it
    text                    text NOT NULL,
    -- The session log's id of the session's previous user message (not a
    -- harness's echo), 0 for none: the reply this message answered is the
    -- assistant text between that event and event_id.
    answering_from_event_id bigint NOT NULL,
    -- pending: not summarized yet; opening: the chat's first message, which
    -- answered nothing; no_reply: no assistant text came between the two;
    -- verbatim: the reply was short enough to keep whole in answering_summary;
    -- summary: a model wrote answering_summary; summary_failed: the model
    -- failed summary_attempts times, and summary_error says how.
    summary_kind            text NOT NULL CHECK (summary_kind IN ('pending', 'opening', 'no_reply', 'verbatim', 'summary', 'summary_failed')),
    answering_summary       text NOT NULL DEFAULT '',
    summary_model           text NOT NULL DEFAULT '',      -- the model that wrote the summary; '' when none did
    summary_attempts        integer NOT NULL DEFAULT 0,
    summary_error           text NOT NULL DEFAULT '',
    summarized_at           bigint NOT NULL DEFAULT 0,
    created_at              bigint NOT NULL
);
CREATE INDEX person_responses_session_index ON person_responses (session_id, event_id);
CREATE INDEX person_responses_pending_index ON person_responses (event_id) WHERE summary_kind = 'pending';

-- Where the recorder has read the session log to, one row. read_through_event_id
-- is the newest event it has judged; first_sender_stamped_event_id is the
-- first user message it met that carries a sender, 0 until it meets one:
-- before it the server stamped no sender on any message, so a message with no
-- sender there may be a person's; after it, in a chat a person types into, a
-- message with no sender is a program's.
CREATE TABLE person_response_reader (
    only_row                       boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    read_through_event_id          bigint NOT NULL,
    first_sender_stamped_event_id  bigint NOT NULL,
    updated_at                     bigint NOT NULL
);
