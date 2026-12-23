-- linchange 0056: Gantt charts.
--
-- A chart is a named JSON document (tasks and links for the Gantt editor)
-- owned by one account and shared inside the organization with read or write
-- permission, mirroring the drive's sharing model. Revision numbers provide
-- optimistic concurrency: a save carrying a stale If-Match is refused with
-- 412 and the current chart rather than silently overwriting another editor.

CREATE TABLE gantt_charts (
    id         bigserial   PRIMARY KEY,
    owner      citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    name       text        NOT NULL,
    data       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    revision   bigint      NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX gantt_charts_name_idx ON gantt_charts (owner, lower(name));
CREATE INDEX gantt_charts_owner_idx ON gantt_charts (owner, updated_at DESC);

CREATE TABLE gantt_chart_shares (
    id                bigserial   PRIMARY KEY,
    chart_id          bigint      NOT NULL REFERENCES gantt_charts (id) ON DELETE CASCADE,
    subject_kind      text        NOT NULL,
    subject_address   citext,
    subject_group_id  bigint      REFERENCES workgroup_groups (id) ON DELETE CASCADE,
    level             text        NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT gantt_chart_shares_subject CHECK (
        subject_kind IN ('user', 'group')
        AND ((subject_kind = 'user' AND subject_address IS NOT NULL AND subject_group_id IS NULL)
          OR (subject_kind = 'group' AND subject_group_id IS NOT NULL))
    ),
    CONSTRAINT gantt_chart_shares_level CHECK (level IN ('read', 'write'))
);

CREATE UNIQUE INDEX gantt_chart_shares_user_idx ON gantt_chart_shares (chart_id, subject_address) WHERE subject_kind = 'user';
CREATE UNIQUE INDEX gantt_chart_shares_group_idx ON gantt_chart_shares (chart_id, subject_group_id) WHERE subject_kind = 'group';
CREATE INDEX gantt_chart_shares_chart_idx ON gantt_chart_shares (chart_id);
