-- A repository nobody works on any more: archived, absorbed into another, or
-- removed from disk. Retiring keeps the row and its id, so the deploy ledger
-- and the pull requests keyed by repo_id stay; deleting the row would cascade
-- to both. retired_at is a Unix time, NULL while the repository is live, and
-- a retired row always says why. Written only by POST /repos/{id}/retire.
ALTER TABLE repos ADD COLUMN retired_at bigint;
ALTER TABLE repos ADD COLUMN retirement_reason text NOT NULL DEFAULT '';
ALTER TABLE repos ADD CONSTRAINT repos_retirement_has_a_reason
    CHECK ((retired_at IS NULL) = (retirement_reason = ''));
