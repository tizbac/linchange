-- linchange 0043: file versions, the trash, public file links and craft settings.
--
-- A deleted folder or file stays in the drive, hidden from every listing
-- (browse, search, WebDAV and public links) until it is restored or its
-- retention window ends. Keeping the row lets the trash show the item where it
-- was and lets a restore put it back without rebuilding the tree.
--
-- A version is a replaced copy of a file's bytes. The bytes themselves stay in
-- the content-addressed blob store, so a version costs no space when the same
-- digest is also referenced elsewhere. The number of versions kept follows the
-- file's size, configured under files.version_* in the server configuration.
--
-- A public file link is a capability token for one file, used by mail when an
-- attachment is too large to travel with the message. It is deliberately
-- separate from folder shares: a mail link must point at one file and not
-- expose the rest of the folder.

ALTER TABLE drive_folders ADD COLUMN trashed_at timestamptz;
ALTER TABLE drive_files   ADD COLUMN trashed_at timestamptz;

-- A trashed name must not collide with a live one: a user who deletes a file
-- and uploads the same name again gets a working file, and a restore reports a
-- conflict instead of silently merging two rows.
DROP INDEX IF EXISTS drive_folders_name_idx;
CREATE UNIQUE INDEX drive_folders_name_idx
    ON drive_folders (owner, parent_id, lower(name))
    WHERE parent_id IS NOT NULL AND trashed_at IS NULL;

DROP INDEX IF EXISTS drive_files_name_idx;
CREATE UNIQUE INDEX drive_files_name_idx
    ON drive_files (folder_id, lower(name))
    WHERE trashed_at IS NULL;

CREATE INDEX drive_folders_trash_idx ON drive_folders (owner, trashed_at)
    WHERE trashed_at IS NOT NULL;
CREATE INDEX drive_files_trash_idx ON drive_files (trashed_at)
    WHERE trashed_at IS NOT NULL;

CREATE TABLE drive_file_versions (
    id          bigserial   PRIMARY KEY,
    file_id     bigint      NOT NULL REFERENCES drive_files (id) ON DELETE CASCADE,
    mime        text        NOT NULL DEFAULT '',
    size        bigint      NOT NULL,
    blob_sha256 bytea       NOT NULL,
    created_by  citext      NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX drive_file_versions_file_idx
    ON drive_file_versions (file_id, created_at DESC);

CREATE TABLE drive_file_links (
    id         bigserial   PRIMARY KEY,
    file_id    bigint      NOT NULL REFERENCES drive_files (id) ON DELETE CASCADE,
    token      text        NOT NULL,
    created_by citext      NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX drive_file_links_token_idx ON drive_file_links (token);
CREATE UNIQUE INDEX drive_file_links_file_idx ON drive_file_links (file_id);

-- Per-account settings for a craft app, as a JSON object. The server never
-- interprets it: the app owns the shape and the Files page bridges it.
CREATE TABLE user_craft_settings (
    address    citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    app        text        NOT NULL,
    settings   jsonb       NOT NULL DEFAULT '{}'::jsonb,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (address, app)
);
