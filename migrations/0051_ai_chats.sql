-- linchange 0051: the assistant's conversations, stored per user.
--
-- A chat belongs to the address that started it — never to the organization —
-- and is either tied to a message (the mail a composer was opened from) or
-- generic. Messages are appended, never rewritten wholesale: a streaming
-- answer updates its own row in place, at most about once a second, so a long
-- conversation costs one row per turn and no re-writing of the chat.
--
-- The tool turns live here too, because the tools run in the browser: the
-- server proxies the provider, the browser answers the tool calls against the
-- user's own session, and the results come back as rows of role 'tool'. The
-- chat rows are then the whole conversation — the provider's history on one
-- continuation is exactly what these rows hold.

CREATE TABLE ai_chats (
    id                 bigserial   PRIMARY KEY,
    owner              text        NOT NULL,
    title              text        NOT NULL DEFAULT '',
    -- context_message_id ties the chat to a mail: the message the composer was
    -- opened from. Zero or absent means a generic chat.
    context_message_id bigint      NOT NULL DEFAULT 0,
    -- context_mailbox names the mailbox the tied message lives in when it is a
    -- shared one; empty means the owner's own.
    context_mailbox    text        NOT NULL DEFAULT '',
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX ai_chats_owner_idx ON ai_chats (owner, updated_at DESC);

CREATE TABLE ai_chat_messages (
    id      bigserial PRIMARY KEY,
    chat_id bigint    NOT NULL REFERENCES ai_chats (id) ON DELETE CASCADE,
    -- role is user, assistant or tool. A tool row is the browser's answer to
    -- one tool call: the call it answers (tool_call_id) and what the user's
    -- own session returned (content).
    role        text  NOT NULL,
    content     text  NOT NULL DEFAULT '',
    thinking    text  NOT NULL DEFAULT '',
    -- The assistant's tool calls, as the model asked for them: [{id, name,
    -- arguments}]. The results arrive as tool rows, not in here.
    tool_calls  jsonb NOT NULL DEFAULT '[]'::jsonb,
    tool_call_id text NOT NULL DEFAULT '',
    tool_name    text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT ai_chat_messages_role_check CHECK (role IN ('user', 'assistant', 'tool'))
);

CREATE INDEX ai_chat_messages_chat_idx ON ai_chat_messages (chat_id, id);