-- Classification learning and support intelligence moved out of issues into
-- the support learning store (internal/tasktracking/supportlearning, module
-- support_learning), whose migration 0001 makes these tables in its own
-- schema. Migration 0006 made them here and stays as it was, since an applied
-- migration is checksummed.
--
-- No row is copied across. Each part answered nothing until its stored
-- setting was turned on, so these tables should be empty; one that holds a
-- row stops this migration, and the start with it, rather than lose the row.
DO $$
DECLARE
    learning_table text;
    holds_a_row boolean;
BEGIN
    FOREACH learning_table IN ARRAY ARRAY[
        'classification_datasets', 'classification_dataset_revisions', 'classification_dataset_items',
        'classification_candidates', 'classification_evaluations', 'classification_evaluation_results',
        'classification_promotions', 'classification_replays', 'classification_replay_items',
        'incident_group_feedback', 'next_work_feedback'
    ] LOOP
        EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I)', learning_table) INTO holds_a_row;
        IF holds_a_row THEN
            RAISE EXCEPTION 'issues migration 0007: % holds rows, and the support learning store has no copy of them; move them into the same table in the support_learning schema, delete them here, and start again', learning_table;
        END IF;
    END LOOP;
END $$;

DROP TABLE classification_evaluation_results;
DROP TABLE classification_replay_items;
DROP TABLE classification_replays;
DROP TABLE classification_promotions;
DROP TABLE classification_evaluations;
DROP TABLE classification_dataset_items;
DROP TABLE classification_dataset_revisions;
DROP TABLE classification_datasets;
DROP TABLE classification_candidates;
DROP TABLE incident_group_feedback;
DROP TABLE next_work_feedback;
