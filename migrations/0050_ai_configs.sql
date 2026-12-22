-- linchange 0050: the organization's AI assistant configuration.
--
-- One row per organization (workgroup). The row holds the provider and the
-- endpoint the organization's users chat through; the API key is stored
-- sealed with AES-GCM under the deployment's auth encryption key, exactly the
-- way the remote-IMAP import stores its passwords, and is never returned by
-- any API — the admin UI can set it and replace it, but never read it back.

CREATE TABLE ai_configs (
    workgroup_id bigint      PRIMARY KEY REFERENCES workgroups (id) ON DELETE CASCADE,
    provider     text        NOT NULL,
    base_url     text        NOT NULL DEFAULT '',
    model        text        NOT NULL DEFAULT '',
    api_key      bytea       NOT NULL,
    enabled      boolean     NOT NULL DEFAULT true,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ai_configs_provider_check CHECK (provider IN ('openai', 'anthropic'))
);