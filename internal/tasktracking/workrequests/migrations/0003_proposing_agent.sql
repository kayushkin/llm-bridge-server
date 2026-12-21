-- Linked sessions alone do not mean an agent proposed the work.
ALTER TABLE revisions ADD COLUMN proposed_by jsonb;
