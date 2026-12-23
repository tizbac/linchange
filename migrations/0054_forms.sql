-- linchange 0054: forms.
--
-- A form belongs to its creator, carries a rich-text description and an
-- ordered set of fields, and writes every submission into a CSV or XLSX file
-- in the creator's drive. Fields are soft-deleted so their column and the
-- answers already recorded against it stay in the output; a new field appends
-- a new column. Public submissions carry a capability token and are guarded by
-- a captcha and an optional per-IP limit, while signed-in submissions default
-- to one per user per form.

CREATE TABLE forms (
    id                bigserial   PRIMARY KEY,
    public_token      text        NOT NULL UNIQUE,
    owner             citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    title             text        NOT NULL,
    description       text        NOT NULL DEFAULT '',
    target_folder_id  bigint      NOT NULL,
    output_file_id    bigint      NOT NULL DEFAULT 0,
    output_name       text        NOT NULL,
    format            text        NOT NULL,
    public_enabled    boolean     NOT NULL DEFAULT true,
    limit_one_user    boolean     NOT NULL DEFAULT true,
    ip_limit          integer     NOT NULL DEFAULT 1,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT forms_format_check CHECK (format IN ('csv', 'xlsx')),
    CONSTRAINT forms_ip_limit_check CHECK (ip_limit >= 0)
);

CREATE INDEX forms_owner_idx ON forms (owner, updated_at DESC);

CREATE TABLE form_fields (
    id          bigserial   PRIMARY KEY,
    form_id     bigint      NOT NULL REFERENCES forms (id) ON DELETE CASCADE,
    name        text        NOT NULL,
    type        text        NOT NULL,
    required    boolean     NOT NULL DEFAULT false,
    placeholder text        NOT NULL DEFAULT '',
    help_text   text        NOT NULL DEFAULT '',
    options     jsonb       NOT NULL DEFAULT '[]'::jsonb,
    settings    jsonb       NOT NULL DEFAULT '{}'::jsonb,
    position    integer     NOT NULL DEFAULT 0,
    deleted_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX form_fields_form_idx ON form_fields (form_id, id);

CREATE TABLE form_shares (
    id                bigserial   PRIMARY KEY,
    form_id           bigint      NOT NULL REFERENCES forms (id) ON DELETE CASCADE,
    subject_kind      text        NOT NULL,
    subject_address   citext,
    subject_group_id  bigint      REFERENCES workgroup_groups (id) ON DELETE CASCADE,
    level             text        NOT NULL DEFAULT 'fill',
    created_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT form_shares_subject CHECK (
        subject_kind IN ('user', 'group')
        AND ((subject_kind = 'user' AND subject_address IS NOT NULL AND subject_group_id IS NULL)
          OR (subject_kind = 'group' AND subject_group_id IS NOT NULL))
    ),
    CONSTRAINT form_shares_level CHECK (level IN ('fill', 'edit', 'manage'))
);

CREATE UNIQUE INDEX form_shares_user_idx ON form_shares (form_id, subject_address) WHERE subject_kind = 'user';
CREATE UNIQUE INDEX form_shares_group_idx ON form_shares (form_id, subject_group_id) WHERE subject_kind = 'group';
CREATE INDEX form_shares_form_idx ON form_shares (form_id);

CREATE TABLE form_submissions (
    id           bigserial   PRIMARY KEY,
    form_id      bigint      NOT NULL REFERENCES forms (id) ON DELETE CASCADE,
    submitted_by citext      NOT NULL DEFAULT ''::citext,
    ip           text        NOT NULL DEFAULT '',
    data         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX form_submissions_form_idx ON form_submissions (form_id, id);
CREATE INDEX form_submissions_user_idx ON form_submissions (form_id, submitted_by);
CREATE INDEX form_submissions_ip_idx   ON form_submissions (form_id, ip);
