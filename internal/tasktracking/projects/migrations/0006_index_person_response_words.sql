-- The words of each message a person wrote, for chat search
-- (internal/sessions/chatsearch). Postgres works them out in the insert that
-- records the message.

-- search_words is the bridge core module's function of the same name, word
-- for word: a search splits its query with that one and looks the words up
-- with this one. TestBothModulesSplitTextAlike holds the two together.
CREATE FUNCTION search_words(document text) RETURNS tsvector
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN to_tsvector('pg_catalog.english'::regconfig, translate(left(document, 100000),
        '!"#$%&''()*+,-./:;<=>?@[\]^_`{|}~',
        '                                '));

ALTER TABLE person_responses ADD COLUMN text_words tsvector GENERATED ALWAYS AS (search_words(text)) STORED;
CREATE INDEX person_responses_words_index ON person_responses USING gin (text_words);
