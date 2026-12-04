-- Contractual SLA: a board's published promise and the exports of how its
-- tickets stood against it.
--
-- Nothing here copies a card, a ticket, a principal or a grant, and nothing
-- here holds a deadline. How a ticket stands is worked out at each read from
-- the ticket, the card's events and the revision that governed it, so no row
-- of this migration has to be kept in step with a card. board_id is not a
-- foreign key, as elsewhere in this schema.
--
-- A revision and a publication are written once and never changed or
-- deleted: which revision governed a ticket is read from the publications'
-- times, so their history is the record.

-- What a card event says about the ticket's lifecycle: the lifecycle state
-- of the column the event put the card in (to_column_id), as that column was
-- classified at the moment the event was written. Empty when the event names
-- no column or the column was not classified. Events written before this
-- column existed keep the empty default: what their columns meant then was
-- never recorded, and it is not guessed from what the columns mean now.
ALTER TABLE card_events ADD COLUMN lifecycle_state text COLLATE "C" NOT NULL DEFAULT '';

-- A board's SLA policy. A board has at most one, and it promises nothing
-- until one of its revisions is published.
CREATE TABLE sla_policies (
    seq        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id   text COLLATE "C" NOT NULL UNIQUE,
    created_by text COLLATE "C" NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL
);

-- One version of a policy: its calendar, targets, response evidence and
-- rules, as JSON.
CREATE TABLE sla_policy_revisions (
    seq        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy_seq bigint NOT NULL REFERENCES sla_policies (seq),
    revision   bigint NOT NULL,
    definition text COLLATE "C" NOT NULL,
    note       text COLLATE "C" NOT NULL DEFAULT '',
    created_by text COLLATE "C" NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    UNIQUE (policy_seq, revision)
);

-- Each time a revision was published, or the policy withdrawn (revision_seq
-- NULL). A ticket is governed by the newest row of its board's policy whose
-- created_at is at or before the moment the ticket was opened on the board.
CREATE TABLE sla_policy_publications (
    seq          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy_seq   bigint NOT NULL REFERENCES sla_policies (seq),
    revision_seq bigint REFERENCES sla_policy_revisions (seq),
    published_by text COLLATE "C" NOT NULL,
    note         text COLLATE "C" NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL
);
CREATE INDEX sla_policy_publications_policy_index ON sla_policy_publications (policy_seq, seq);

-- One export job: who asked for which window of a board's tickets, how it
-- went, what its content was computed from, and the content. requested_by is
-- a principal-store id, and is whose authority the rows are collected under
-- and the only person the content is given to.
CREATE TABLE sla_exports (
    seq            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id       text COLLATE "C" NOT NULL,
    requested_by   text COLLATE "C" NOT NULL,
    opened_from    timestamptz NOT NULL,
    opened_to      timestamptz NOT NULL,
    format         text COLLATE "C" NOT NULL,
    state          text COLLATE "C" NOT NULL,
    error_code     text COLLATE "C" NOT NULL DEFAULT '',
    error_detail   text COLLATE "C" NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL,
    started_at     timestamptz,
    finished_at    timestamptz,
    provenance     text COLLATE "C" NOT NULL DEFAULT '',
    ticket_count   bigint NOT NULL DEFAULT 0,
    content        bytea,
    content_bytes  bigint NOT NULL DEFAULT 0,
    content_sha256 text COLLATE "C" NOT NULL DEFAULT ''
);
CREATE INDEX sla_exports_board_index ON sla_exports (board_id, seq);
