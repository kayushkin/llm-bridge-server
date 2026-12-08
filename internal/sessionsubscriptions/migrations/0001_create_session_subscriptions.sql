-- A session's wait for a message on the incoming messages feed: a kind and
-- conditions on its fields, the scheduler's event trigger shape. Each message
-- after checked_through that meets them is sent into the session, until the
-- subscription has sent maximum_deliveries, its time runs out, the session
-- ends it, the session ends, or a send is refused. ended_at and end_reason
-- are set together, once.
CREATE TABLE subscriptions (
    seq                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    id                 text GENERATED ALWAYS AS ('session_subscription_' || CASE WHEN seq < 1000000 THEN lpad(seq::text, 6, '0') ELSE seq::text END) STORED UNIQUE,
    session_id         text NOT NULL,
    message_kind       text NOT NULL,
    conditions         jsonb NOT NULL,
    note               text NOT NULL,
    maximum_deliveries integer NOT NULL CHECK (maximum_deliveries > 0),
    deliveries         integer NOT NULL DEFAULT 0,
    failed_attempts    integer NOT NULL DEFAULT 0,
    checked_through    bigint NOT NULL,
    created_by         text NOT NULL,
    created_at         timestamptz NOT NULL,
    expires_at         timestamptz NOT NULL,
    ended_at           timestamptz,
    end_reason         text,
    end_detail         text NOT NULL DEFAULT '',
    CHECK ((ended_at IS NULL) = (end_reason IS NULL))
);

CREATE INDEX idx_subscriptions_session ON subscriptions (session_id, seq);
CREATE INDEX idx_subscriptions_open ON subscriptions (seq) WHERE ended_at IS NULL;

-- Each message a subscription sent into its session, by feed position, once.
-- held says the server held it for a restart and sends it once it is back.
CREATE TABLE deliveries (
    subscription_id text NOT NULL REFERENCES subscriptions (id),
    position        bigint NOT NULL,
    delivered_at    timestamptz NOT NULL,
    held            boolean NOT NULL,
    PRIMARY KEY (subscription_id, position)
);
