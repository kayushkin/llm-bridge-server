-- Mail that belongs to tickets: which stored message was linked to which card
-- and how that was decided, and the replies people review and authorize, with
-- what became of each one sent.
--
-- A card, a board and a person are named by the ids their owners gave them
-- (issues, principal-store); nothing of theirs is copied here. Times are Unix
-- milliseconds, 0 when the thing has not happened.

-- Where the intake reader stands in the outbox (message_events.seq). One row
-- per reader, moved in the same transaction as the ledger rows the events
-- caused, so an event is taken in once however often a pass is repeated.
CREATE TABLE ticket_intake_reader_positions (
    reader     text PRIMARY KEY,
    last_seq   bigint NOT NULL,
    updated_at bigint NOT NULL
);

-- One row per stored message of a local account, made the first time its
-- event is read. A later revision of the same message moves last_event_seq
-- and last_revision and decides nothing again. The message's own ids
-- (Message-ID, thread, references) stay in local_messages and are read from
-- there when a thread is resolved.
--
-- card_id is the receipt of the link this module asked issues to make; the
-- link itself is issues' card link and is the truth about where a message
-- sits now.
CREATE TABLE ticket_intake_messages (
    seq                     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id              text COLLATE "C" NOT NULL,
    message_id              text COLLATE "C" NOT NULL,
    provider_message_id     text NOT NULL DEFAULT '',
    first_event_seq         bigint NOT NULL,
    last_event_seq          bigint NOT NULL,
    last_revision           bigint NOT NULL DEFAULT 0,
    state                   text NOT NULL CHECK (state IN ('pending', 'linking', 'linked', 'not_a_ticket', 'purged')),
    pending_reason          text NOT NULL DEFAULT '',
    card_id                 text NOT NULL DEFAULT '',
    matched_by              text NOT NULL DEFAULT '',
    matched_ref             text NOT NULL DEFAULT '',
    decided_by_kind         text NOT NULL DEFAULT '',
    decided_by_principal_id text NOT NULL DEFAULT '',
    decided_reason          text NOT NULL DEFAULT '',
    effect_started_at       bigint NOT NULL DEFAULT 0,
    card_link_id            text NOT NULL DEFAULT '',
    last_error              text NOT NULL DEFAULT '',
    created_at              bigint NOT NULL,
    updated_at              bigint NOT NULL,
    UNIQUE (account_id, message_id)
);
CREATE INDEX ticket_intake_messages_state_index ON ticket_intake_messages (state, seq);
CREATE INDEX ticket_intake_messages_card_index ON ticket_intake_messages (card_id) WHERE card_id <> '';

-- A reply to one message that a card links, written by a person or proposed
-- by an agent. Its text lives in reply_draft_revisions; revision names the
-- current one.
CREATE TABLE reply_drafts (
    seq                        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id                 text COLLATE "C" NOT NULL,
    card_id                    text COLLATE "C" NOT NULL,
    in_reply_to_message_id     text COLLATE "C" NOT NULL,
    state                      text NOT NULL CHECK (state IN ('draft', 'authorized', 'handed_off', 'discarded')),
    revision                   integer NOT NULL,
    controlled_by              text NOT NULL CHECK (controlled_by IN ('agent', 'person')),
    provenance_kind            text NOT NULL DEFAULT '',
    provenance_ref             text NOT NULL DEFAULT '',
    created_by_kind            text NOT NULL,
    created_by_principal_id    text NOT NULL DEFAULT '',
    created_by_session_id      text NOT NULL DEFAULT '',
    taken_over_by_principal_id text NOT NULL DEFAULT '',
    taken_over_at              bigint NOT NULL DEFAULT 0,
    closed_by_principal_id     text NOT NULL DEFAULT '',
    closed_reason              text NOT NULL DEFAULT '',
    closed_at                  bigint NOT NULL DEFAULT 0,
    handoff_method             text NOT NULL DEFAULT '',
    created_at                 bigint NOT NULL,
    updated_at                 bigint NOT NULL
);
CREATE INDEX reply_drafts_card_index ON reply_drafts (card_id, seq);

-- Every text a draft has had. A row is never changed: an edit is a new
-- revision, and payload_sha256 is the hash of exactly what that revision
-- would send, which an authorization must name.
CREATE TABLE reply_draft_revisions (
    draft_seq           bigint NOT NULL REFERENCES reply_drafts (seq),
    revision            integer NOT NULL,
    to_addrs            text NOT NULL,
    cc_addrs            text NOT NULL,
    bcc_addrs           text NOT NULL,
    subject             text NOT NULL,
    body_text           text NOT NULL,
    body_html           text,
    payload_sha256      text NOT NULL,
    author_kind         text NOT NULL,
    author_principal_id text NOT NULL DEFAULT '',
    author_session_id   text NOT NULL DEFAULT '',
    created_at          bigint NOT NULL,
    PRIMARY KEY (draft_seq, revision)
);

-- One reply a person authorized, to be sent once. rfc_message_id is the
-- Message-ID this module gave it before any attempt, so a provider can be
-- asked later, by that exact id, whether the message left.
--
-- queued     authorized, no attempt yet
-- sending    an attempt was recorded and the transport was called
-- sent       the provider took it, or a lookup or a person confirmed it left
-- failed     the provider refused it before taking it; nothing left
-- uncertain  an attempt began and nobody knows how it ended; never sent again
--            until a lookup or a person settles it
-- not_sent   an uncertain send settled as not having left
-- cancelled  withdrawn by a person while it had not left: still queued, refused, or settled as not sent
CREATE TABLE outbound_messages (
    seq                        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    draft_seq                  bigint NOT NULL REFERENCES reply_drafts (seq),
    draft_revision             integer NOT NULL,
    account_id                 text COLLATE "C" NOT NULL,
    card_id                    text COLLATE "C" NOT NULL,
    in_reply_to_message_id     text COLLATE "C" NOT NULL,
    in_reply_to_rfc_message_id text NOT NULL DEFAULT '',
    references_ids             text NOT NULL DEFAULT '[]',
    payload_sha256             text NOT NULL,
    rfc_message_id             text COLLATE "C" NOT NULL UNIQUE,
    authorized_by_principal_id text NOT NULL,
    authorized_at              bigint NOT NULL,
    state                      text NOT NULL CHECK (state IN ('queued', 'sending', 'sent', 'failed', 'uncertain', 'not_sent', 'cancelled')),
    provider_message_id        text NOT NULL DEFAULT '',
    provider_thread_id         text NOT NULL DEFAULT '',
    sent_message_id            text NOT NULL DEFAULT '',
    sent_at                    bigint NOT NULL DEFAULT 0,
    link_state                 text NOT NULL DEFAULT 'none' CHECK (link_state IN ('none', 'linked', 'failed')),
    card_link_id               text NOT NULL DEFAULT '',
    last_error                 text NOT NULL DEFAULT '',
    updated_at                 bigint NOT NULL,
    UNIQUE (draft_seq, draft_revision)
);
CREATE INDEX outbound_messages_state_index ON outbound_messages (state, seq);
CREATE INDEX outbound_messages_card_index ON outbound_messages (card_id, seq);

-- Each time a transport was asked to send. The row is written, with an empty
-- outcome, before the transport is called: a row still empty after its lease
-- ran out is a send nobody saw the end of.
CREATE TABLE outbound_delivery_attempts (
    seq                     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    outbound_seq            bigint NOT NULL REFERENCES outbound_messages (seq),
    attempt                 integer NOT NULL,
    started_by_principal_id text NOT NULL,
    started_at              bigint NOT NULL,
    lease_expires_at        bigint NOT NULL,
    finished_at             bigint NOT NULL DEFAULT 0,
    outcome                 text NOT NULL DEFAULT '' CHECK (outcome IN ('', 'accepted', 'refused', 'uncertain')),
    provider_message_id     text NOT NULL DEFAULT '',
    detail                  text NOT NULL DEFAULT '',
    UNIQUE (outbound_seq, attempt)
);

-- Every look at whether an uncertain send left: a transport asked by the
-- exact Message-ID, or a person saying what they found.
CREATE TABLE outbound_reconciliations (
    seq                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    outbound_seq        bigint NOT NULL REFERENCES outbound_messages (seq),
    kind                text NOT NULL CHECK (kind IN ('provider_lookup', 'person', 'sent_copy')),
    result              text NOT NULL CHECK (result IN ('found', 'absent', 'unknown', 'confirmed_sent', 'confirmed_not_sent')),
    by_principal_id     text NOT NULL DEFAULT '',
    provider_message_id text NOT NULL DEFAULT '',
    detail              text NOT NULL DEFAULT '',
    created_at          bigint NOT NULL
);
CREATE INDEX outbound_reconciliations_outbound_index ON outbound_reconciliations (outbound_seq, seq);
