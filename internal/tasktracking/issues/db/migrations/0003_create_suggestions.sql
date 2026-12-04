-- A suggestion is what a model proposes for one card and a person accepts or
-- dismisses: a summary, a checklist, a reply draft, or labels. The model run
-- that wrote it is an llm-bridge-server operation, which keeps the model, the
-- cost and the trace; this table keeps only the operation's id.
--
-- seq numbers suggestions across every board, and the id a caller sees is
-- suggestion_000001. card_id and board_id have no foreign key, as nothing
-- that hangs on a card has: a suggestion outlives a card taken off its board.
--
-- A row moves through states and is never deleted:
--   generating -> proposed | failed
--   proposed   -> accepted | dismissed | superseded
-- proposal is what the model wrote, checked against its kind's shape, and is
-- never changed after it is stored. accepted_proposal is what the person
-- accepted when they edited it first; effect is the answer of the write the
-- acceptance made (the note, or the classification review), as it was given.
--
-- source_item_updated_at is the version of the card's content the model read.
-- An acceptance is refused when the content has moved on from it.
-- source_labels_revision and source_taxonomy_revision are set for labels
-- only: the card's labels revision and the board's taxonomy revision the
-- classifier's decision was made against.
CREATE TABLE suggestions (
    seq                      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    card_id                  text COLLATE "C" NOT NULL,
    board_id                 text COLLATE "C" NOT NULL,
    kind                     text COLLATE "C" NOT NULL,
    state                    text COLLATE "C" NOT NULL,
    requested_by             text NOT NULL DEFAULT '',
    organization_id          text NOT NULL DEFAULT '',
    operation_id             text NOT NULL DEFAULT '',
    source_item_updated_at   timestamptz NOT NULL,
    source_labels_revision   bigint,
    source_taxonomy_revision bigint,
    proposal                 text NOT NULL DEFAULT '',
    failure_code             text NOT NULL DEFAULT '',
    failure_message          text NOT NULL DEFAULT '',
    decided_by               text NOT NULL DEFAULT '',
    decided_at               timestamptz,
    decision_note            text NOT NULL DEFAULT '',
    accepted_proposal        text NOT NULL DEFAULT '',
    effect                   text NOT NULL DEFAULT '',
    superseded_by_seq        bigint,
    created_at               timestamptz NOT NULL,
    updated_at               timestamptz NOT NULL
);

CREATE INDEX suggestions_card_id_seq_index ON suggestions (card_id, seq DESC);

-- A card has at most one open proposal of a kind, and at most one being
-- written. The store checks both before it writes; these make a race between
-- two writers a refused insert instead of two rows.
CREATE UNIQUE INDEX suggestions_one_proposed_per_card_and_kind_index
    ON suggestions (card_id, kind) WHERE state = 'proposed';
CREATE UNIQUE INDEX suggestions_one_generating_per_card_and_kind_index
    ON suggestions (card_id, kind) WHERE state = 'generating';
