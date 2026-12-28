-- 0059: the cluster event bus and the built-in XMPP server.
--
-- cluster_events is the durable half of the inter-instance sync framework:
-- every member appends its events and polls for the ones it missed, so a
-- member that was down, unreachable or joined late catches up from plain SQL
-- (PostgreSQL LISTEN/NOTIFY stays on the server that processed it and cannot
-- carry a cluster). The direct member-to-member notifications are the fast
-- half; this table is the guarantee.
--
-- The XMPP tables are the chat backbone: rooms and their affiliations, the
-- XEP-0313 message archive, the short-lived credentials the web client signs
-- in with, and the attachments that live in the unified blob store.

CREATE TABLE cluster_events (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    instance   text        NOT NULL,
    topic      text        NOT NULL,
    payload    jsonb       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX cluster_events_topic_idx ON cluster_events (topic, id);

CREATE TABLE xmpp_rooms (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    jid         text        NOT NULL UNIQUE,
    domain      text        NOT NULL,
    title       text        NOT NULL,
    created_by  citext      NOT NULL,
    org_default boolean     NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX xmpp_rooms_domain_idx ON xmpp_rooms (domain);

CREATE TABLE xmpp_room_members (
    room_id     bigint  NOT NULL REFERENCES xmpp_rooms (id) ON DELETE CASCADE,
    address     citext  NOT NULL,
    affiliation text    NOT NULL DEFAULT 'member',
    PRIMARY KEY (room_id, address)
);

CREATE INDEX xmpp_room_members_address_idx ON xmpp_room_members (address);

CREATE TABLE xmpp_mam (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account     citext      NOT NULL,
    counterpart text        NOT NULL,
    -- The routed stanza as wire XML, verbatim: the archive is replayed
    -- byte-for-byte, so it is stored as the text that was routed.
    stanza      text        NOT NULL,
    uid         text        NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX xmpp_mam_account_idx ON xmpp_mam (account, counterpart, received_at, id);

CREATE TABLE xmpp_web_credentials (
    token_hash bytea       PRIMARY KEY,
    address    citext      NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX xmpp_web_credentials_address_idx ON xmpp_web_credentials (address);

CREATE TABLE xmpp_attachments (
    digest      text        PRIMARY KEY,
    sender      citext      NOT NULL,
    counterpart text        NOT NULL,
    name        text        NOT NULL DEFAULT '',
    mime        text        NOT NULL DEFAULT 'application/octet-stream',
    size        bigint      NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now()
);