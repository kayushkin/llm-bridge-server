-- An SLA export is no longer a job kept in a table: GET
-- /boards/{id}/sla/export writes the report as CSV or JSON in the answer.
-- Migration 0005 made sla_exports and stays as it was, since an applied
-- migration is checksummed.
--
-- Exports answered nothing until issues.sla.enabled was turned on, so the
-- table should be empty; one that holds a row stops this migration, and the
-- start with it, rather than lose the row.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM sla_exports) THEN
        RAISE EXCEPTION 'issues migration 0008: sla_exports holds rows; download what you need from GET /sla-exports/{id}/content on the server before this one, delete the rows, and start again';
    END IF;
END $$;

DROP TABLE sla_exports;
