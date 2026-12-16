-- linchange 0042: favourites in the document drive.
--
-- An account can star folders and files it may read, including trees shared
-- with it by somebody else. A favourite is per account, so one folder shared
-- with several people can be starred by some and not by others. Exactly one
-- of folder_id and file_id is set per row.

CREATE TABLE drive_favorites (
    id         bigserial   PRIMARY KEY,
    owner      citext      NOT NULL REFERENCES users (address) ON DELETE CASCADE,
    folder_id  bigint      REFERENCES drive_folders (id) ON DELETE CASCADE,
    file_id    bigint      REFERENCES drive_files (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT drive_favorites_one CHECK ((folder_id IS NOT NULL) <> (file_id IS NOT NULL))
);

CREATE UNIQUE INDEX drive_favorites_owner_folder_idx
    ON drive_favorites (owner, folder_id) WHERE folder_id IS NOT NULL;
CREATE UNIQUE INDEX drive_favorites_owner_file_idx
    ON drive_favorites (owner, file_id) WHERE file_id IS NOT NULL;
CREATE INDEX drive_favorites_owner_idx ON drive_favorites (owner);
