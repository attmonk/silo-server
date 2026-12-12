-- +goose Up
CREATE TABLE support_matrix_link_challenges (
    user_id integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    profile_id text NOT NULL,
    session_hash bytea NOT NULL,
    config_revision text NOT NULL,
    challenge_hash bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (user_id, profile_id)
);

CREATE TABLE IF NOT EXISTS support_matrix_used_proofs (
    proof_hash bytea PRIMARY KEY,
    used_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE support_matrix_links (
    binding_id uuid PRIMARY KEY,
    user_id integer NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    profile_id text NOT NULL,
    pin_revision bigint NOT NULL,
    config_revision text NOT NULL,
    matrix_user_id text NOT NULL UNIQUE,
    room_id text UNIQUE,
    room_challenge_hash bytea,
    room_challenge_expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, profile_id)
);

-- +goose Down
DROP TABLE support_matrix_links;
DROP TABLE support_matrix_used_proofs;
DROP TABLE support_matrix_link_challenges;
