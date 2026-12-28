-- 0060: XMPP guest credentials for meeting rooms.
--
-- A meeting invitee with no linchange account still gets the meeting's chat:
-- the invitation token authorises them, and this table turns that into a
-- short-lived XMPP credential so they can sign in to the room with a JID of
-- their own (guest-<id>@<domain>) like every other participant.

CREATE TABLE xmpp_guest_credentials (
    token_hash   bytea       PRIMARY KEY,
    guest_jid    text        NOT NULL,
    meeting_uid  text        NOT NULL,
    display_name text        NOT NULL DEFAULT '',
    expires_at   timestamptz NOT NULL
);

CREATE INDEX xmpp_guest_credentials_meeting_idx ON xmpp_guest_credentials (meeting_uid);