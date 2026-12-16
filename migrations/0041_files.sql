-- linchange 0041: the document drive.
--
-- A drive is a folder tree owned by one account. Files hold their bytes in the
-- content-addressed blob store, exactly like message bodies, so a file shared
-- with several people is stored once. Shares name a folder (and, through it,
-- its descendants): a named colleague, an organization group, or an
-- unguessable public link.

CREATE TABLE drive_folders (
    id         bigserial   PRIMARY KEY,
    owner      citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    -- NULL is the drive's root, which every account has exactly one of.
    parent_id  bigint      REFERENCES drive_folders (id) ON DELETE CASCADE,
    name       text        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Exactly one root per owner, and one name per parent (case-insensitively).
CREATE UNIQUE INDEX drive_folders_root_idx
    ON drive_folders (owner) WHERE parent_id IS NULL;
CREATE UNIQUE INDEX drive_folders_name_idx
    ON drive_folders (owner, parent_id, lower(name)) WHERE parent_id IS NOT NULL;
CREATE INDEX drive_folders_owner_parent_idx ON drive_folders (owner, parent_id);

CREATE TABLE drive_files (
    id          bigserial   PRIMARY KEY,
    folder_id   bigint      NOT NULL REFERENCES drive_folders (id) ON DELETE CASCADE,
    name        text        NOT NULL,
    mime        text        NOT NULL DEFAULT '',
    size        bigint      NOT NULL,
    blob_sha256 bytea       NOT NULL,
    created_by  citext      NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX drive_files_name_idx ON drive_files (folder_id, lower(name));
CREATE INDEX drive_files_folder_idx       ON drive_files (folder_id);
CREATE INDEX drive_files_blob_idx         ON drive_files (blob_sha256);

CREATE TABLE drive_shares (
    id                bigserial   PRIMARY KEY,
    folder_id         bigint      NOT NULL REFERENCES drive_folders (id) ON DELETE CASCADE,
    -- A share names one person, one organization group, or a public link.
    subject_kind      text        NOT NULL,
    subject_address   citext,
    subject_group_id  bigint      REFERENCES workgroup_groups (id) ON DELETE CASCADE,
    -- read or write. A write share may add, change and remove files.
    level             text        NOT NULL DEFAULT 'read',
    -- The bearer secret for a public link. Only the link share has one.
    token             text,
    created_by        citext      NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT drive_shares_subject CHECK (
        subject_kind IN ('user', 'group', 'link')
        AND ((subject_kind = 'user' AND subject_address IS NOT NULL AND subject_group_id IS NULL)
          OR (subject_kind = 'group' AND subject_group_id IS NOT NULL)
          OR (subject_kind = 'link' AND token IS NOT NULL))
    ),
    CONSTRAINT drive_shares_level CHECK (level IN ('read', 'write'))
);

CREATE UNIQUE INDEX drive_shares_user_idx
    ON drive_shares (folder_id, subject_address) WHERE subject_kind = 'user';
CREATE UNIQUE INDEX drive_shares_group_idx
    ON drive_shares (folder_id, subject_group_id) WHERE subject_kind = 'group';
CREATE UNIQUE INDEX drive_shares_token_idx
    ON drive_shares (token) WHERE token IS NOT NULL;
CREATE INDEX drive_shares_folder_idx ON drive_shares (folder_id);
