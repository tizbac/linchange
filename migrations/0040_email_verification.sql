-- linchange 0040: verification tokens for a self-service recovery address.
--
-- A recovery address entered from a signed-in profile is only useful for reset
-- links once the person has proved they can read it. The token is stored as a
-- digest, like reset tokens and session secrets, and consumed atomically.

CREATE TABLE email_verification_tokens (
    id          bigserial   PRIMARY KEY,
    address     citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    email       citext      NOT NULL,
    token_hash  bytea       NOT NULL,
    expires_at  timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX email_verification_tokens_lookup_idx
    ON email_verification_tokens (token_hash);
CREATE INDEX email_verification_tokens_address_idx
    ON email_verification_tokens (address);
