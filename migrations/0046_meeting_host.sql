-- linchange 0046: a webinar can name an explicit host instead of defaulting to
-- the organiser. The host is any address — a user of this server or an external
-- presenter — and is empty when the organiser hosts, which stays the default.
-- An explicitly named host is invited like any other guest, so the dedicated
-- link that admits an external host is the invitation token of that row.

ALTER TABLE meetings ADD COLUMN host text NOT NULL DEFAULT '';