-- The session review: what finished chat turns show went wrong, the failures
-- that recur across chats, the changes proposed for them, and whether an
-- applied change cut its failure. Each record's public id is its prefix and
-- seq (FormatRecordID): turn_review_000001, session_review_run_000001,
-- failure_group_000001, change_proposal_000001.

-- One review of one finished chat turn, by the evidence it left: the
-- person's next message answering the turn before, and the problems the brief
-- pass recorded as noticed and dropped. The review is an llm.completion
-- operation, settled from its receipt when the review is next read.
CREATE TABLE turn_reviews (
    seq                     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_id              text COLLATE "C" NOT NULL,
    turn_id                 text COLLATE "C" NOT NULL,
    -- The session log's id of the result event that ended the turn: one
    -- review per finished turn.
    result_event_id         bigint NOT NULL UNIQUE,
    turn_ended_at           timestamptz NOT NULL,
    -- The session log's id of the person's message that started the turn,
    -- 0 when the turn did not start with one.
    follow_up_event_id      bigint NOT NULL DEFAULT 0,
    -- The brief's loose ends (dropped problems) this review judges.
    loose_end_ids           jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(loose_end_ids) = 'array'),
    state                   text NOT NULL CHECK (state IN ('reviewing', 'reviewed', 'failed')),
    operation_id            text COLLATE "C" NOT NULL DEFAULT '',
    failure_code            text NOT NULL DEFAULT '',
    failure_message         text NOT NULL DEFAULT '',
    created_at              timestamptz NOT NULL DEFAULT now(),
    settled_at              timestamptz
);
CREATE INDEX turn_reviews_session ON turn_reviews (session_id, seq);
CREATE INDEX turn_reviews_reviewing ON turn_reviews (seq) WHERE state = 'reviewing';

-- What one review found in one piece of evidence: the failure kind and the
-- judge's reason.
CREATE TABLE turn_review_findings (
    seq                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    turn_review_seq     bigint NOT NULL REFERENCES turn_reviews (seq),
    session_id          text COLLATE "C" NOT NULL,
    evidence_kind       text NOT NULL CHECK (evidence_kind IN ('person_follow_up', 'loose_end')),
    -- The follow-up's user message event id, or the loose end's id.
    evidence_ref        text COLLATE "C" NOT NULL,
    failure_kind        text NOT NULL,
    reason              text NOT NULL,
    turn_ended_at       timestamptz NOT NULL,
    UNIQUE (evidence_kind, evidence_ref)
);
CREATE INDEX turn_review_findings_kind_time ON turn_review_findings (failure_kind, turn_ended_at);

-- One review run: every finding in a window, grouped by failure kind.
CREATE TABLE review_runs (
    seq                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    window_start        timestamptz NOT NULL,
    window_end          timestamptz NOT NULL,
    -- Chats with at least one brief revision in the window: the chats a
    -- failure could have been found in.
    chats_in_window     integer NOT NULL,
    reviews_reviewed    integer NOT NULL,
    reviews_reviewing   integer NOT NULL,
    reviews_failed      integer NOT NULL,
    started_by          text COLLATE "C" NOT NULL,
    created_at          timestamptz NOT NULL DEFAULT now()
);

-- The findings of one failure kind in one run.
CREATE TABLE failure_groups (
    seq                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    review_run_seq      bigint NOT NULL REFERENCES review_runs (seq),
    failure_kind        text NOT NULL,
    chat_count          integer NOT NULL,
    finding_count       integer NOT NULL,
    -- The proposal this group started or was already covered by, 0 for none.
    change_proposal_seq bigint NOT NULL DEFAULT 0,
    UNIQUE (review_run_seq, failure_kind)
);

CREATE TABLE failure_group_members (
    failure_group_seq   bigint NOT NULL REFERENCES failure_groups (seq),
    finding_seq         bigint NOT NULL REFERENCES turn_review_findings (seq),
    PRIMARY KEY (failure_group_seq, finding_seq)
);

-- A change proposed for one failure kind. The draft is an llm.completion
-- operation settled on read; only a person accepts or dismisses it, and
-- nothing here changes a prompt, a skill or code.
CREATE TABLE change_proposals (
    seq                     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    failure_kind            text NOT NULL,
    failure_group_seq       bigint NOT NULL REFERENCES failure_groups (seq),
    state                   text NOT NULL CHECK (state IN ('drafting', 'draft_failed', 'proposed', 'accepted', 'dismissed', 'applied')),
    operation_id            text COLLATE "C" NOT NULL DEFAULT '',
    fix_kind                text NOT NULL DEFAULT '',
    title                   text NOT NULL DEFAULT '',
    target                  text NOT NULL DEFAULT '',
    body                    text NOT NULL DEFAULT '',
    failure_code            text NOT NULL DEFAULT '',
    failure_message         text NOT NULL DEFAULT '',
    decided_by              text COLLATE "C" NOT NULL DEFAULT '',
    decided_at              timestamptz,
    decision_note           text NOT NULL DEFAULT '',
    applied_change_ref      text NOT NULL DEFAULT '',
    applied_at              timestamptz,
    applied_recorded_by     text COLLATE "C" NOT NULL DEFAULT '',
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX change_proposals_kind_state ON change_proposals (failure_kind, state);
