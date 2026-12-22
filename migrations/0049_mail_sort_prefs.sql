-- linchange 0049: remember, per account and folder, how the webmail message
-- list was sorted, so reopening the folder restores the view the user left it
-- in. The preference belongs to the account, not the browser, so it follows
-- the user across devices — the same contract the Files list already keeps.

CREATE TABLE mail_sort_prefs (
    owner      text        NOT NULL,
    mailbox_id bigint      NOT NULL,
    sort_key   text        NOT NULL,
    sort_dir   text        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, mailbox_id),
    CONSTRAINT mail_sort_dir_check CHECK (sort_dir IN ('asc', 'desc'))
);