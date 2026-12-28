-- 0061: administrator-added Apps screen entries.
--
-- A deployment's administrators can put their own tools on the Apps screen:
-- a name, a URL and an icon, shown as a card beside the built-in tools. A
-- global app is every organization's; an org app belongs to one domain.

CREATE TABLE user_apps (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    scope      text   NOT NULL CHECK (scope IN ('global', 'org')),
    -- The organization's domain for an org app, empty for a global one.
    domain     text   NOT NULL DEFAULT '',
    name       text   NOT NULL,
    url        text   NOT NULL,
    icon       text   NOT NULL DEFAULT '',
    created_by citext NOT NULL,
    position   integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX user_apps_scope_idx ON user_apps (scope, domain);