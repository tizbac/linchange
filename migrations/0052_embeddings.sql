-- linchange 0052: the embeddings index behind AI search.
--
-- Message headers and bodies, and drive files, are embedded by the
-- configured endpoint (the linchange-ai service on this host, or a remote
-- OpenAI-compatible one) and stored as vectors. The index is a durable queue
-- as much as a store: every item that still needs an embedding is a row with
-- a status, so a restart resumes exactly where it stopped, and an endpoint
-- that is down keeps its items pending for a timed retry instead of losing
-- them.
--
-- pgvector is optional. The table exists only where the extension can be
-- created; the server detects that at startup and reports AI search as
-- unavailable rather than failing to boot.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'vector') THEN
        CREATE EXTENSION IF NOT EXISTS vector;
        EXECUTE $ddl$
            CREATE TABLE embeddings (
                kind         text        NOT NULL,
                ref_id       bigint      NOT NULL,
                owner        citext      NOT NULL,
                -- The vector width belongs to the model, not the table:
                -- embeddinggemma-2 produces 768, another model may produce
                -- another width, and the column accepts both. Rows carry the
                -- model that produced them, and a model change re-queues the
                -- rows instead of mixing widths in one search.
                embedding    vector,
                -- pending, processing, ready or failed.
                status       text        NOT NULL DEFAULT 'pending',
                error        text        NOT NULL DEFAULT '',
                model        text        NOT NULL DEFAULT '',
                attempts     integer     NOT NULL DEFAULT 0,
                -- The earliest time the item may be retried: a transient
                -- endpoint failure backs the item off instead of failing it.
                not_before   timestamptz NOT NULL DEFAULT now(),
                processed_at timestamptz,
                created_at   timestamptz NOT NULL DEFAULT now(),
                updated_at   timestamptz NOT NULL DEFAULT now(),
                PRIMARY KEY (kind, ref_id),
                CONSTRAINT embeddings_kind_check CHECK (kind IN ('message', 'file')),
                CONSTRAINT embeddings_status_check CHECK (
                    status IN ('pending', 'processing', 'ready', 'failed')
                )
            );
            CREATE INDEX embeddings_pending_idx ON embeddings (status, not_before);
            CREATE INDEX embeddings_owner_idx ON embeddings (owner);
        $ddl$;
    END IF;
END $$;

-- The organization's embedding model: which model names its members' mail
-- and files are embedded with. Empty means the deployment's default.
ALTER TABLE ai_configs ADD COLUMN IF NOT EXISTS embedding_model text NOT NULL DEFAULT '';