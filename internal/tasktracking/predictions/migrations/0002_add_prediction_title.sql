-- A prediction's title: a few words its author writes to name the claim, so a
-- chip in a chat or a row in a list can stand for the prediction without
-- cutting the claim short. A prediction written before the field existed
-- holds '', until someone gives it one.
ALTER TABLE predictions ADD COLUMN title text NOT NULL DEFAULT '';

-- The title is searched with the rest. Postgres cannot change the expression
-- of a generated column, so the column and its index are built again.
DROP INDEX predictions_search_index;
ALTER TABLE predictions DROP COLUMN search_document;
ALTER TABLE predictions ADD COLUMN search_document tsvector GENERATED ALWAYS AS (
    to_tsvector('simple', translate(
        title || ' ' || claim || ' ' || resolution_criteria || ' ' || tags::text || ' ' || resolution_note,
        '!"#$%&''()*+,-./:;<=>?@[\]^_`{|}~', '                                '))
) STORED;
CREATE INDEX predictions_search_index ON predictions USING gin (search_document);
