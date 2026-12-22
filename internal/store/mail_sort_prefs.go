package store

import (
	"context"
	"fmt"
)

// MailSortPref remembers, for one account and folder, which column the
// webmail message list was sorted by and in which direction, so reopening the
// folder restores the view the user left it in. It is the mail counterpart of
// the Files app's drive_sort_prefs row.
type MailSortPref struct {
	Owner     string `db:"owner"`
	MailboxID int64  `db:"mailbox_id"`
	SortKey   string `db:"sort_key"`
	SortDir   string `db:"sort_dir"`
}

// GetMailSortPref returns the saved sort for a folder, or ErrNotFound when the
// user has never sorted it.
func GetMailSortPref(ctx context.Context, q Querier, owner string, mailboxID int64) (MailSortPref, error) {
	var out MailSortPref
	err := q.GetContext(ctx, &out, `
		SELECT owner, mailbox_id, sort_key, sort_dir
		FROM mail_sort_prefs
		WHERE owner = $1 AND mailbox_id = $2`,
		owner, mailboxID)
	if IsNotFound(err) {
		return MailSortPref{}, ErrNotFound
	}
	if err != nil {
		return MailSortPref{}, fmt.Errorf("store: reading a mail sort preference: %w", err)
	}
	return out, nil
}

// SetMailSortPref upserts the saved sort for a folder.
func SetMailSortPref(ctx context.Context, q Querier, owner string, mailboxID int64, key, dir string) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO mail_sort_prefs (owner, mailbox_id, sort_key, sort_dir)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner, mailbox_id)
		DO UPDATE SET sort_key = EXCLUDED.sort_key, sort_dir = EXCLUDED.sort_dir, updated_at = now()`,
		owner, mailboxID, key, dir)
	if err != nil {
		return fmt.Errorf("store: saving a mail sort preference: %w", err)
	}
	return nil
}
