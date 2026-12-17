package store

import (
	"context"
	"fmt"
)

// SortPref remembers, for one account and folder, which column the Files list
// was sorted by and in which direction, so reopening the folder restores the
// view the user left it in.
type SortPref struct {
	Owner    string `db:"owner"`
	FolderID int64  `db:"folder_id"`
	SortKey  string `db:"sort_key"`
	SortDir  string `db:"sort_dir"`
}

// GetSortPref returns the saved sort for a folder, or ErrNotFound when the
// user has never sorted it.
func GetSortPref(ctx context.Context, q Querier, owner string, folderID int64) (SortPref, error) {
	var out SortPref
	err := q.GetContext(ctx, &out, `
		SELECT owner, folder_id, sort_key, sort_dir
		FROM drive_sort_prefs
		WHERE owner = $1 AND folder_id = $2`,
		owner, folderID)
	if IsNotFound(err) {
		return SortPref{}, ErrNotFound
	}
	if err != nil {
		return SortPref{}, fmt.Errorf("store: reading a sort preference: %w", err)
	}
	return out, nil
}

// SetSortPref upserts the saved sort for a folder.
func SetSortPref(ctx context.Context, q Querier, owner string, folderID int64, key, dir string) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO drive_sort_prefs (owner, folder_id, sort_key, sort_dir)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner, folder_id)
		DO UPDATE SET sort_key = EXCLUDED.sort_key, sort_dir = EXCLUDED.sort_dir, updated_at = now()`,
		owner, folderID, key, dir)
	if err != nil {
		return fmt.Errorf("store: saving a sort preference: %w", err)
	}
	return nil
}