-- Classification learning and advisory support intelligence: the support
-- learning store's own records. Issues made these tables in its migration
-- 0006, and its migration 0007 drops them there.
--
-- Ground truth here is only ever a person's review. A dataset item points at
-- the review that set a card's label and at the decision that review judged;
-- a model's decision with no review behind it never becomes an item. The
-- items keep ids and value ids, never the card's text: an evaluation reads
-- the judged decision's source when it runs, so a card purged since is left
-- out rather than kept here.
--
-- Every row is written once. A dataset revision, a candidate, a promotion and
-- feedback never change; an evaluation and a replay item move forward through
-- their states and never back. board_id, card_id, review_id and decision_id
-- name records the issues module keeps, so none is a foreign key: this module
-- reads them only through issues' calls in Go. Ids are the sequence with the
-- record's prefix (classification_dataset_000001).

-- A named set of axes on one board whose reviewed labels make evaluation
-- data.
CREATE TABLE classification_datasets (
    seq        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id   text COLLATE "C" NOT NULL,
    name       text COLLATE "C" NOT NULL,
    axis_ids   text COLLATE "C" NOT NULL,
    created_by text COLLATE "C" NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    UNIQUE (board_id, name)
);

-- One frozen copy of a dataset: the reviewed labels on its axes at one
-- moment, under the board's taxonomy revision of that moment. exclusions is
-- JSON: each reason a label was left out and how many were.
CREATE TABLE classification_dataset_revisions (
    seq               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    dataset_seq       bigint NOT NULL REFERENCES classification_datasets (seq),
    revision          bigint NOT NULL,
    taxonomy_revision bigint NOT NULL,
    taxonomy_digest   text COLLATE "C" NOT NULL,
    item_count        bigint NOT NULL,
    items_digest      text COLLATE "C" NOT NULL,
    exclusions        text COLLATE "C" NOT NULL,
    created_by        text COLLATE "C" NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL,
    UNIQUE (dataset_seq, revision)
);

-- One card's reviewed label on one axis, as a revision froze it.
CREATE TABLE classification_dataset_items (
    seq                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    revision_seq          bigint NOT NULL REFERENCES classification_dataset_revisions (seq),
    card_id               text COLLATE "C" NOT NULL,
    axis_id               text COLLATE "C" NOT NULL,
    expected_value_ids    text COLLATE "C" NOT NULL,
    review_id             text COLLATE "C" NOT NULL,
    review_action         text COLLATE "C" NOT NULL,
    reviewer_principal_id text COLLATE "C" NOT NULL,
    reviewed_at           timestamptz NOT NULL,
    decision_id           text COLLATE "C" NOT NULL,
    source_digest         text COLLATE "C" NOT NULL,
    UNIQUE (revision_seq, card_id, axis_id)
);

-- A classifier that could classify a board: today, a model-store model or
-- role asked through the board classifier's prompt.
CREATE TABLE classification_candidates (
    seq        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id   text COLLATE "C" NOT NULL,
    model      text COLLATE "C" NOT NULL,
    note       text COLLATE "C" NOT NULL DEFAULT '',
    created_by text COLLATE "C" NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL
);
CREATE INDEX classification_candidates_board_index ON classification_candidates (board_id, seq);

-- One attempt at running a candidate over a dataset revision. A failed
-- attempt is kept, and another is only ever asked for by name (retry_of_seq),
-- up to a fixed number of attempts.
CREATE TABLE classification_evaluations (
    seq                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id             text COLLATE "C" NOT NULL,
    candidate_seq        bigint NOT NULL REFERENCES classification_candidates (seq),
    dataset_revision_seq bigint NOT NULL REFERENCES classification_dataset_revisions (seq),
    attempt              integer NOT NULL,
    retry_of_seq         bigint REFERENCES classification_evaluations (seq),
    state                text COLLATE "C" NOT NULL,
    operation_id         text COLLATE "C" NOT NULL DEFAULT '',
    requested_by         text COLLATE "C" NOT NULL DEFAULT '',
    created_at           timestamptz NOT NULL,
    finished_at          timestamptz,
    error_code           text COLLATE "C" NOT NULL DEFAULT '',
    error_message        text COLLATE "C" NOT NULL DEFAULT '',
    metrics              text COLLATE "C",
    UNIQUE (candidate_seq, dataset_revision_seq, attempt)
);
CREATE INDEX classification_evaluations_board_index ON classification_evaluations (board_id, seq);

-- What the candidate answered for one dataset item.
CREATE TABLE classification_evaluation_results (
    seq                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    evaluation_seq      bigint NOT NULL REFERENCES classification_evaluations (seq),
    item_seq            bigint NOT NULL REFERENCES classification_dataset_items (seq),
    outcome             text COLLATE "C" NOT NULL,
    predicted_value_ids text COLLATE "C" NOT NULL,
    UNIQUE (evaluation_seq, item_seq)
);

-- Each time a person promoted a candidate for a board, or withdrew the
-- promotion (candidate_seq NULL). The newest row is in force.
CREATE TABLE classification_promotions (
    seq            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id       text COLLATE "C" NOT NULL,
    candidate_seq  bigint REFERENCES classification_candidates (seq),
    evaluation_seq bigint REFERENCES classification_evaluations (seq),
    promoted_by    text COLLATE "C" NOT NULL,
    note           text COLLATE "C" NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL
);
CREATE INDEX classification_promotions_board_index ON classification_promotions (board_id, seq);

-- A person asking for a board's cards to be classified again with the
-- promoted candidate. selection is JSON.
CREATE TABLE classification_replays (
    seq               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id          text COLLATE "C" NOT NULL,
    candidate_seq     bigint NOT NULL REFERENCES classification_candidates (seq),
    promotion_seq     bigint NOT NULL REFERENCES classification_promotions (seq),
    model             text COLLATE "C" NOT NULL,
    taxonomy_revision bigint NOT NULL,
    policy_revision   bigint NOT NULL,
    selection         text COLLATE "C" NOT NULL,
    reviewed_cards    text COLLATE "C" NOT NULL,
    requested_by      text COLLATE "C" NOT NULL,
    idempotency_key   text COLLATE "C" NOT NULL,
    request_digest    text COLLATE "C" NOT NULL,
    created_at        timestamptz NOT NULL,
    UNIQUE (board_id, requested_by, idempotency_key)
);
CREATE INDEX classification_replays_board_index ON classification_replays (board_id, seq);

-- One card of a replay. version_key is the digest of everything a decision
-- would be made from: board, card, source, taxonomy, policy and model. At most
-- one item per key is ever submitting, submitted or published, so two
-- replays, or the same one sent twice, classify a card once per version.
CREATE TABLE classification_replay_items (
    seq           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    replay_seq    bigint NOT NULL REFERENCES classification_replays (seq),
    card_id       text COLLATE "C" NOT NULL,
    version_key   text COLLATE "C" NOT NULL DEFAULT '',
    source_digest text COLLATE "C" NOT NULL DEFAULT '',
    state         text COLLATE "C" NOT NULL,
    operation_id  text COLLATE "C" NOT NULL DEFAULT '',
    decision_id   text COLLATE "C" NOT NULL DEFAULT '',
    error_code    text COLLATE "C" NOT NULL DEFAULT '',
    error_message text COLLATE "C" NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL,
    settled_at    timestamptz,
    UNIQUE (replay_seq, card_id)
);
CREATE UNIQUE INDEX classification_replay_items_one_live_index ON classification_replay_items (version_key)
    WHERE state IN ('submitting', 'submitted', 'published');
CREATE INDEX classification_replay_items_version_index ON classification_replay_items (version_key, state);

-- A person's verdict on a group of tickets offered as one incident, naming
-- the exact group they saw (group_version) under the rule that made it.
CREATE TABLE incident_group_feedback (
    seq           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id      text COLLATE "C" NOT NULL,
    rule          text COLLATE "C" NOT NULL,
    group_key     text COLLATE "C" NOT NULL,
    group_version text COLLATE "C" NOT NULL,
    card_ids      text COLLATE "C" NOT NULL,
    verdict       text COLLATE "C" NOT NULL,
    note          text COLLATE "C" NOT NULL DEFAULT '',
    given_by      text COLLATE "C" NOT NULL,
    created_at    timestamptz NOT NULL
);
CREATE INDEX incident_group_feedback_board_index ON incident_group_feedback (board_id, group_key, seq);

-- A person's verdict on one card offered to them as next work, naming the
-- card's state they saw (recommendation_version).
CREATE TABLE next_work_feedback (
    seq                    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id               text COLLATE "C" NOT NULL,
    card_id                text COLLATE "C" NOT NULL,
    rule                   text COLLATE "C" NOT NULL,
    recommendation_version text COLLATE "C" NOT NULL,
    verdict                text COLLATE "C" NOT NULL,
    note                   text COLLATE "C" NOT NULL DEFAULT '',
    given_by               text COLLATE "C" NOT NULL,
    created_at             timestamptz NOT NULL
);
CREATE INDEX next_work_feedback_board_index ON next_work_feedback (board_id, given_by, seq);
