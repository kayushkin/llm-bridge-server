-- One row per Messages for web conversation. conversation_id is the id the
-- page puts in the conversation's link (/web/conversations/<id>); room_id is
-- the Matrix room this service made for it, empty until the first message.
-- read_while_unread lets the extension open the conversation while it holds
-- unread messages, with the page told it is hidden; added by OpenStore's
-- migration on databases made before it existed.
CREATE TABLE IF NOT EXISTS conversations (
    conversation_id TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    room_id         TEXT NOT NULL DEFAULT '',
    read_while_unread INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS conversations_by_room ON conversations(room_id) WHERE room_id != '';

-- A Matrix puppet speaks for one sender in one conversation. The page names a
-- sender only by the label it shows ("Kat said: …"), so a puppet is keyed by
-- the conversation id plus that label, never by the label alone.
CREATE TABLE IF NOT EXISTS puppets (
    user_id         TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    sender_label    TEXT NOT NULL,
    display_name    TEXT NOT NULL DEFAULT '',
    registered      INTEGER NOT NULL DEFAULT 0,
    UNIQUE (conversation_id, sender_label)
);

CREATE TABLE IF NOT EXISTS room_members (
    room_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    PRIMARY KEY (room_id, user_id)
);

-- One row per Messages for web message that is in Matrix. message_id is the
-- page's msg-id attribute.
CREATE TABLE IF NOT EXISTS messages (
    message_id      TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    event_id        TEXT NOT NULL,
    outgoing        INTEGER NOT NULL,
    sender_user_id  TEXT NOT NULL,
    timestamp_ms    INTEGER NOT NULL,
    created_at      INTEGER NOT NULL
);

-- What the operator sent from Matrix, waiting for the extension to type it.
-- state: queued -> claimed -> sent | failed | unconfirmed. A claimed row is
-- never handed out again, since typing it twice sends the text twice.
CREATE TABLE IF NOT EXISTS outbox (
    outbox_id       INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id         TEXT NOT NULL,
    conversation_id TEXT NOT NULL,
    matrix_event_id TEXT NOT NULL UNIQUE,
    body            TEXT NOT NULL,
    state           TEXT NOT NULL,
    error           TEXT NOT NULL DEFAULT '',
    message_id      TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

-- Synapse retries a transaction until it gets a 200, so each id is handled once.
CREATE TABLE IF NOT EXISTS appservice_transactions (
    transaction_id TEXT PRIMARY KEY,
    received_at    INTEGER NOT NULL
);
