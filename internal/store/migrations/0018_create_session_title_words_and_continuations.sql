-- Chat search (internal/sessions/chatsearch) reads three word indexes, each
-- kept by Postgres in the write that changes the text, so no pass fills them
-- and none can fall behind: the title of every session, here; the goals of
-- its brief, here; and the person's messages, in the projects module
-- (person_responses.text_words). None reads the session log.

-- search_words is a text's words as search compares them. Every ASCII
-- punctuation mark separates words, so llm-bridge-server and dash/e2e are
-- found by any of their parts, and the english configuration stems them and
-- drops the common ones. Only the first 100,000 characters count: a tsvector
-- over 1 MB is an error, which would refuse the write that carries the text.
-- The projects module has the same function; a search splits its query here
-- and looks the words up in both.
CREATE FUNCTION search_words(document text) RETURNS tsvector
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN to_tsvector('pg_catalog.english'::regconfig, translate(left(document, 100000),
        '!"#$%&''()*+,-./:;<=>?@[\]^_`{|}~',
        '                                '));

-- The words of each session's title. A table beside sessions rather than a
-- column of it: a session's row is rewritten at every change of its state,
-- and each rewrite would write its title's words into the index again.
-- One-shot model calls are left out; their title is their prompt, and there
-- are thirty of them for every other session.
CREATE TABLE session_title_words (
    session_id      text COLLATE "C" PRIMARY KEY REFERENCES sessions (bridge_id) ON DELETE CASCADE,
    -- The first 200 characters, for finding the session a message names.
    lowercase_title text NOT NULL,
    words           tsvector NOT NULL
);
CREATE INDEX idx_session_title_words ON session_title_words USING gin (words);
CREATE INDEX idx_session_title_words_title ON session_title_words (lowercase_title);

CREATE FUNCTION keep_session_title_words() RETURNS trigger
    LANGUAGE plpgsql SET search_path FROM CURRENT
    AS $$
BEGIN
    IF NEW.purpose = 'oneshot' OR NEW.display_name = '' THEN
        DELETE FROM session_title_words WHERE session_id = NEW.bridge_id;
    ELSE
        INSERT INTO session_title_words (session_id, lowercase_title, words)
        VALUES (NEW.bridge_id, left(lower(NEW.display_name), 200), search_words(NEW.display_name))
        ON CONFLICT (session_id) DO UPDATE SET lowercase_title = excluded.lowercase_title, words = excluded.words;
    END IF;
    RETURN NULL;
END
$$;
CREATE TRIGGER sessions_title_words_at_insert AFTER INSERT ON sessions
    FOR EACH ROW EXECUTE FUNCTION keep_session_title_words();
CREATE TRIGGER sessions_title_words_at_rename AFTER UPDATE OF display_name, purpose ON sessions
    FOR EACH ROW WHEN (OLD.display_name <> NEW.display_name OR OLD.purpose <> NEW.purpose)
    EXECUTE FUNCTION keep_session_title_words();
INSERT INTO session_title_words (session_id, lowercase_title, words)
    SELECT bridge_id, left(lower(display_name), 200), search_words(display_name)
    FROM sessions WHERE purpose <> 'oneshot' AND display_name <> '';

ALTER TABLE session_brief_revisions
    ADD COLUMN overall_goal_words tsvector GENERATED ALWAYS AS (search_words(overall_goal)) STORED;
CREATE INDEX idx_session_brief_revisions_goal_words ON session_brief_revisions USING gin (overall_goal_words);

-- An earlier chat a person named in a later one, by its id or by its title in
-- quotation marks. A chat forked from another, or started by a button another
-- offered, continues it too, and that is read from sessions and
-- session_actions, which already record it.
CREATE TABLE session_continuations (
    session_id         text COLLATE "C" NOT NULL,
    earlier_session_id text COLLATE "C" NOT NULL CHECK (earlier_session_id <> session_id),
    basis              text COLLATE "C" NOT NULL CHECK (basis IN ('named_by_id', 'named_by_title')),
    -- The session log's id of the message that first named it.
    event_id           bigint NOT NULL,
    recorded_at        timestamptz NOT NULL,
    PRIMARY KEY (session_id, earlier_session_id)
);
CREATE INDEX idx_session_continuations_earlier ON session_continuations (earlier_session_id);
CREATE INDEX idx_sessions_forked_from ON sessions (forked_from_session_id) WHERE forked_from_session_id <> '';

-- The last of the projects module's person responses the recorder of
-- session_continuations has read, one row.
CREATE TABLE session_continuation_reader (
    only_row                        boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    read_through_person_response_id text COLLATE "C" NOT NULL
);
