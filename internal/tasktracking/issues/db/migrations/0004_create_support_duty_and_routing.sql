-- Support duty, staged routing and routing holds.
--
-- Nothing here copies a card, an assignee, a principal or a grant. A row
-- names each by the id its owner gave it, and a route changes a card only by
-- writing card_assignments and card_events in the same transaction as its
-- decision. board_id and card_id are not foreign keys, as elsewhere in this
-- schema.
--
-- Rows are added and, for a claim or a hold, ended once. Nothing is deleted
-- and no decision is ever changed after it is written.

-- A board's duty settings, one row per change. The highest revision is the
-- one in force. A board with no row, or whose newest row is not enabled, has
-- no duty: nobody can claim it and nobody counts as on duty there.
CREATE TABLE duty_settings_revisions (
    board_id              text COLLATE "C" NOT NULL,
    revision              bigint NOT NULL,
    enabled               boolean NOT NULL,
    heartbeat_ttl_seconds bigint NOT NULL,
    set_by                text COLLATE "C" NOT NULL DEFAULT '',
    created_at            timestamptz NOT NULL,
    PRIMARY KEY (board_id, revision)
);

-- A person saying they are taking tickets on a board now. Whether a claim
-- still counts is never stored: it is last_heartbeat_at plus the board's
-- heartbeat_ttl_seconds in force at the moment of reading, so a changed
-- setting applies at once and nothing sweeps this table. ended_at is written
-- only when someone releases the claim or a write finds it over.
CREATE TABLE duty_claims (
    seq               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id          text COLLATE "C" NOT NULL,
    principal_id      text COLLATE "C" NOT NULL,
    claimed_at        timestamptz NOT NULL,
    last_heartbeat_at timestamptz NOT NULL,
    ended_at          timestamptz,
    end_reason        text COLLATE "C" NOT NULL DEFAULT '',
    ended_by          text COLLATE "C" NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX duty_claims_one_open_per_principal_and_board_index
    ON duty_claims (board_id, principal_id) WHERE ended_at IS NULL;
CREATE INDEX duty_claims_board_index ON duty_claims (board_id, seq);

-- A board's routing policy. A board has at most one, and it routes nothing
-- until one of its revisions is activated.
CREATE TABLE routing_policies (
    seq        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id   text COLLATE "C" NOT NULL UNIQUE,
    created_by text COLLATE "C" NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL
);

-- One version of a policy's stages, never changed after it is written.
CREATE TABLE routing_policy_revisions (
    seq        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy_seq bigint NOT NULL REFERENCES routing_policies (seq),
    revision   bigint NOT NULL,
    definition text COLLATE "C" NOT NULL,
    created_by text COLLATE "C" NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    UNIQUE (policy_seq, revision)
);

-- Each time a policy's revision was switched on, or the policy switched off
-- (revision_seq NULL). The newest row of a policy says what routes now, and
-- activated_by is whose authority every later decision is checked against.
CREATE TABLE routing_policy_activations (
    seq          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy_seq   bigint NOT NULL REFERENCES routing_policies (seq),
    revision_seq bigint REFERENCES routing_policy_revisions (seq),
    activated_by text COLLATE "C" NOT NULL,
    note         text COLLATE "C" NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL
);
CREATE INDEX routing_policy_activations_policy_index ON routing_policy_activations (policy_seq, seq);

-- One routing decision: what caused it, the revision that decided, every
-- candidate each stage looked at and why each was dropped, what was done and
-- the assignment it wrote. The unique index is the deduplication: the same
-- cause under the same revision finds the first decision and writes nothing.
CREATE TABLE routing_decisions (
    seq                      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    card_id                  text COLLATE "C" NOT NULL,
    board_id                 text COLLATE "C" NOT NULL,
    policy_seq               bigint NOT NULL REFERENCES routing_policies (seq),
    policy_revision_seq      bigint NOT NULL REFERENCES routing_policy_revisions (seq),
    trigger_kind             text COLLATE "C" NOT NULL,
    trigger_ref              text COLLATE "C" NOT NULL,
    card_event_id            text COLLATE "C" NOT NULL DEFAULT '',
    requested_by             text COLLATE "C" NOT NULL DEFAULT '',
    outcome                  text COLLATE "C" NOT NULL,
    not_routable_reason      text COLLATE "C" NOT NULL DEFAULT '',
    chosen_principal_id      text COLLATE "C" NOT NULL DEFAULT '',
    hold_seq                 bigint,
    reevaluates_decision_seq bigint,
    evaluation               text COLLATE "C" NOT NULL,
    assignments_version      text COLLATE "C" NOT NULL DEFAULT '',
    effect                   text COLLATE "C" NOT NULL DEFAULT '',
    created_at               timestamptz NOT NULL
);
CREATE UNIQUE INDEX routing_decisions_one_per_trigger_and_revision_index
    ON routing_decisions (card_id, board_id, trigger_kind, trigger_ref, policy_revision_seq);
CREATE INDEX routing_decisions_board_index ON routing_decisions (board_id, seq);
CREATE INDEX routing_decisions_card_index  ON routing_decisions (card_id, seq);
CREATE INDEX routing_decisions_revision_outcome_index
    ON routing_decisions (policy_revision_seq, outcome);

-- A card waiting on a board because routing found nobody to give it to. It
-- is a record of its own and never the card's own hold: that one is a person
-- parking the work. A hold is opened by one decision and closed once, by a
-- later decision or by a person assigning the card; it is never reopened.
CREATE TABLE routing_holds (
    seq                    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    card_id                text COLLATE "C" NOT NULL,
    board_id               text COLLATE "C" NOT NULL,
    opened_by_decision_seq bigint NOT NULL REFERENCES routing_decisions (seq),
    opened_at              timestamptz NOT NULL,
    closed_at              timestamptz,
    close_reason           text COLLATE "C" NOT NULL DEFAULT '',
    closed_by_decision_seq bigint REFERENCES routing_decisions (seq),
    closed_by              text COLLATE "C" NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX routing_holds_one_open_per_card_and_board_index
    ON routing_holds (card_id, board_id) WHERE closed_at IS NULL;
CREATE INDEX routing_holds_board_index ON routing_holds (board_id, seq);
