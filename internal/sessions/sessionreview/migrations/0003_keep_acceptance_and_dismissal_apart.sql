-- A proposal's acceptance and its dismissal each keep columns of their own,
-- so dismissing an accepted proposal no longer writes over who accepted it
-- and why. A proposal dismissed before this change keeps only its dismissal.
ALTER TABLE change_proposals
    ADD COLUMN dismissed_by     text COLLATE "C" NOT NULL DEFAULT '',
    ADD COLUMN dismissed_at     timestamptz,
    ADD COLUMN dismissal_reason text NOT NULL DEFAULT '';

UPDATE change_proposals
SET dismissed_by = decided_by, dismissed_at = decided_at, dismissal_reason = decision_note,
    decided_by = '', decided_at = NULL, decision_note = ''
WHERE state = 'dismissed';

ALTER TABLE change_proposals RENAME COLUMN decided_by TO accepted_by;
ALTER TABLE change_proposals RENAME COLUMN decided_at TO accepted_at;
ALTER TABLE change_proposals RENAME COLUMN decision_note TO acceptance_note;
