-- Resets of a subscription's limits that the provider grants and a person may
-- use before the windows reset by themselves (Codex's rate-limit reset
-- credits).
--
-- What one reading said about them: how many are available, and whether the
-- provider listed them (credits_listed false means it sent only the count).
-- Kept beside the reading's limit_snapshots rows, sharing its snapshot_at.
CREATE TABLE reset_credit_snapshots (
    provider        text NOT NULL,
    snapshot_at     bigint NOT NULL,
    available_count bigint NOT NULL,
    credits_listed  boolean NOT NULL,
    PRIMARY KEY (provider, snapshot_at)
);

-- Each credit one reading listed, in the order the provider sent them. The
-- provider's own id names a credit; title and description are its display
-- text, empty when it sent none.
CREATE TABLE reset_credit_snapshot_credits (
    provider    text NOT NULL,
    snapshot_at bigint NOT NULL,
    position    integer NOT NULL,
    credit_id   text NOT NULL,
    reset_type  text NOT NULL,
    status      text NOT NULL,
    granted_at  bigint NOT NULL,
    expires_at  bigint,
    title       text NOT NULL,
    description text NOT NULL,
    PRIMARY KEY (provider, snapshot_at, position),
    FOREIGN KEY (provider, snapshot_at) REFERENCES reset_credit_snapshots (provider, snapshot_at) ON DELETE CASCADE
);

-- Each try to use a reset credit: who asked, the idempotency key sent to the
-- provider, and what came back. A retry of a try whose answer never arrived
-- is a row of its own with the same key and retry_of_id naming that try, so
-- the provider cannot use a second credit for one attempt. outcome is the
-- provider's own word; error is why no answer came.
CREATE TABLE reset_credit_uses (
    id                        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider                  text NOT NULL,
    credit_id                 text NOT NULL,
    credit_title              text NOT NULL,
    idempotency_key           text NOT NULL,
    retry_of_id               bigint UNIQUE REFERENCES reset_credit_uses (id),
    requested_by_principal_id text NOT NULL,
    requested_at              bigint NOT NULL,
    state                     text NOT NULL,
    outcome                   text,
    error                     text,
    finished_at               bigint,
    CHECK (
        (state = 'running' AND outcome IS NULL AND error IS NULL AND finished_at IS NULL)
        OR (state = 'answered' AND outcome IS NOT NULL AND error IS NULL AND finished_at IS NOT NULL)
        OR (state IN ('failed', 'interrupted') AND outcome IS NULL AND error IS NOT NULL AND finished_at IS NOT NULL)
    )
);
-- One try at a time per provider, so two presses cannot each use a credit.
CREATE UNIQUE INDEX reset_credit_uses_one_running ON reset_credit_uses (provider) WHERE state = 'running';
CREATE INDEX reset_credit_uses_by_provider ON reset_credit_uses (provider, id DESC);
