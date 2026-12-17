CREATE TABLE session_message_queues (
    session_id text COLLATE "C" PRIMARY KEY REFERENCES sessions(bridge_id) ON DELETE CASCADE,
    revision bigint NOT NULL,
    paused boolean NOT NULL,
    problem text NOT NULL,
    messages jsonb NOT NULL
);
