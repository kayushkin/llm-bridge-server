-- Which chats work for which. A team's links are worked out when they are
-- read, from records other tables own (a session's manager, its fork, a button
-- that started it) and from the four tables here.

-- A message one session's agent wrote into another session.
CREATE TABLE session_to_session_messages (
    event_id              bigint PRIMARY KEY,          -- the session log's id of the message
    session_id            text   NOT NULL,             -- who received it
    written_by_session_id text   NOT NULL,
    is_opening            boolean NOT NULL,            -- the first message the chat ever had
    says_it_manages       boolean NOT NULL,            -- its opening words say the writer manages the chat
    opening_words         text   NOT NULL,
    sent_at               bigint NOT NULL,
    CHECK (session_id <> written_by_session_id)
);
CREATE INDEX session_to_session_messages_session_index ON session_to_session_messages (session_id, written_by_session_id);

-- What a person said about a chat's place, kept as a log: the newest row of a
-- pair stands. lead_session_id is '' on not_finished and its withdrawal, which
-- are about the chat alone.
CREATE TABLE session_team_decisions (
    number          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_id      text   NOT NULL,
    lead_session_id text   NOT NULL DEFAULT '',
    answer          text   NOT NULL CHECK (answer IN ('part_of', 'not_part_of', 'not_finished', 'withdrawn')),
    decided_by      text   NOT NULL,
    decided_at      bigint NOT NULL,
    CHECK (session_id <> lead_session_id),
    CHECK (answer NOT IN ('part_of', 'not_part_of') OR lead_session_id <> '')
);
CREATE INDEX session_team_decisions_pair_index ON session_team_decisions (session_id, lead_session_id, number DESC);

-- What the model said of a chat, a row each time its answer changed.
CREATE TABLE session_team_judgements (
    number          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_id      text   NOT NULL,
    title           text   NOT NULL,
    role            text   NOT NULL,
    finished        boolean NOT NULL,
    doing_now       text   NOT NULL,
    lead_session_id text   NOT NULL DEFAULT '',          -- '' when a rule names the lead, or none does
    confidence      double precision NOT NULL DEFAULT 0, -- the odds of lead_session_id
    why             text   NOT NULL DEFAULT '',
    model           text   NOT NULL,
    judged_at       bigint NOT NULL,                     -- when the list the model read was read
    confirmed_at    bigint NOT NULL                      -- the newest list it gave the same answer on
);
CREATE INDEX session_team_judgements_session_index ON session_team_judgements (session_id, number DESC);

-- Each look at the whole list of open chats.
CREATE TABLE session_team_passes (
    number           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    open_list_digest text   NOT NULL, -- of what the list held, so an unchanged list is not read twice
    chats_shown      integer NOT NULL,
    chats_changed    integer NOT NULL,
    model            text   NOT NULL DEFAULT '',
    error            text   NOT NULL DEFAULT '',
    ran_at           bigint NOT NULL
);
