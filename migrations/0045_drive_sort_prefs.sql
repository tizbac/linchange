-- linchange 0045: remember, per account and folder, which column the Files list
-- was sorted by and in which direction, so reopening the folder restores the
-- view the user left it in. The preference belongs to the account, not the
-- browser, so it follows the user across devices.

CREATE TABLE drive_sort_prefs (
    owner      text        NOT NULL,
    folder_id  bigint      NOT NULL,
    sort_key   text        NOT NULL,
    sort_dir   text        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, folder_id)
);