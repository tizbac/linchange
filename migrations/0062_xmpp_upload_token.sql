-- 0062: per-upload attachment rows and token-keyed URLs for XEP-0363.
--
-- An HTTP-Upload slot is granted before the bytes exist, so its download URL
-- cannot name the content digest yet: the slot's token is the URL's key. The
-- blob store still deduplicates identical bytes, but every upload is its own
-- row, because two conversations can attach the same file and each needs its
-- own URL and its own party-of-conversation check.

ALTER TABLE xmpp_attachments DROP CONSTRAINT xmpp_attachments_pkey;

ALTER TABLE xmpp_attachments
    ADD COLUMN id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    ADD COLUMN token text NOT NULL DEFAULT '';

CREATE UNIQUE INDEX xmpp_attachments_token_idx ON xmpp_attachments (token) WHERE token <> '';
CREATE INDEX xmpp_attachments_digest_idx ON xmpp_attachments (digest);