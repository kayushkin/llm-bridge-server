CREATE TABLE account_chat_profiles (
    principal_id text PRIMARY KEY,
    profile jsonb NOT NULL
);
CREATE TABLE account_chat_usage (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    principal_id text NOT NULL REFERENCES account_chat_profiles,
    delivery_id text NOT NULL,
    model_id text NOT NULL,
    started_at timestamptz NOT NULL DEFAULT now(),
    percent double precision NOT NULL CHECK (percent >= 0),
    settled boolean NOT NULL DEFAULT false
);
CREATE INDEX account_chat_week ON account_chat_usage (principal_id, started_at);
