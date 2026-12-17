-- +goose Up
-- Separate opt-in pilot roster. Existing Matrix eligibility still applies.
CREATE TABLE support_native_access (
    user_id integer PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    generation uuid NOT NULL DEFAULT gen_random_uuid()
);
CREATE TABLE support_native_turns (
    id uuid PRIMARY KEY,
    user_id integer NOT NULL REFERENCES support_native_access(user_id) ON DELETE CASCADE,
    profile_id text NOT NULL,
    session_hash bytea NOT NULL,
    revision text NOT NULL,
    pin_revision bigint NOT NULL,
    conversation uuid NOT NULL,
    prompt text NOT NULL,
    reply text,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX support_native_history ON support_native_turns(user_id,profile_id,created_at DESC);
CREATE INDEX support_native_expiry ON support_native_turns(created_at);

-- +goose Down
DROP TABLE support_native_turns;
DROP TABLE support_native_access;
