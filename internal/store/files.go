package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// DriveFolder is one folder of an account's drive. A folder with no parent is
// the drive's root; every account has exactly one.
type DriveFolder struct {
	ID        int64     `db:"id"`
	Owner     string    `db:"owner"`
	ParentID  *int64    `db:"parent_id"`
	Name      string    `db:"name"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
}

// DriveFile is one stored file. The bytes live in the blob store under
// BlobSHA256, exactly like a message body.
type DriveFile struct {
	ID         int64     `db:"id"`
	FolderID   int64     `db:"folder_id"`
	Name       string    `db:"name"`
	MIME       string    `db:"mime"`
	Size       int64     `db:"size"`
	BlobSHA256 []byte    `db:"blob_sha256"`
	CreatedBy  string    `db:"created_by"`
	CreatedAt  time.Time `db:"created_at"`
	UpdatedAt  time.Time `db:"updated_at"`
}

// DriveShare is one grant on a folder: a named person, an organization group,
// or an unguessable public link. A share covers the folder's descendants.
type DriveShare struct {
	ID             int64     `db:"id"`
	FolderID       int64     `db:"folder_id"`
	SubjectKind    string    `db:"subject_kind"`
	SubjectAddress *string   `db:"subject_address"`
	SubjectGroupID *int64    `db:"subject_group_id"`
	Level          string    `db:"level"`
	Token          string    `db:"token"`
	CreatedBy      string    `db:"created_by"`
	CreatedAt      time.Time `db:"created_at"`
}

// Share levels, matching the check constraint in migration 0041.
const (
	DriveShareRead  = "read"
	DriveShareWrite = "write"
)

// The kinds a drive share can name.
const (
	DriveShareUser  = "user"
	DriveShareGroup = "group"
	DriveShareLink  = "link"
)

// DriveFolders reads and writes drive_folders. It is stateless.
type DriveFolders struct{}

// NewDriveFolders returns the repository.
func NewDriveFolders() *DriveFolders { return &DriveFolders{} }

const driveFolderColumns = `id, owner, parent_id, name, created_at, updated_at`

// EnsureRoot returns an account's drive root, creating it on first use. Every
// account has one; asking twice must not make a second folder.
func (d *DriveFolders) EnsureRoot(ctx context.Context, q Querier, owner string) (DriveFolder, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	if owner == "" {
		return DriveFolder{}, fmt.Errorf("store: a drive needs an owner")
	}
	if _, err := q.ExecContext(ctx, `
		INSERT INTO drive_folders (owner, parent_id, name)
		VALUES ($1, NULL, 'My files')
		ON CONFLICT (owner) WHERE parent_id IS NULL DO NOTHING`, owner); err != nil {
		return DriveFolder{}, fmt.Errorf("store: creating the drive root: %w", err)
	}
	row, err := d.root(ctx, q, owner)
	if err != nil {
		return DriveFolder{}, err
	}
	return row, nil
}

// root returns the owner's root folder.
func (d *DriveFolders) root(ctx context.Context, q Querier, owner string) (DriveFolder, error) {
	var out DriveFolder
	err := q.GetContext(ctx, &out, `
		SELECT `+driveFolderColumns+`
		FROM drive_folders
		WHERE owner = $1 AND parent_id IS NULL`, owner)
	if err != nil {
		return DriveFolder{}, fmt.Errorf("store: reading the drive root: %w", err)
	}
	return out, nil
}

// Get returns one folder by id.
func (d *DriveFolders) Get(ctx context.Context, q Querier, id int64) (DriveFolder, error) {
	var out DriveFolder
	err := q.GetContext(ctx, &out, `
		SELECT `+driveFolderColumns+` FROM drive_folders WHERE id = $1`, id)
	if IsNotFound(err) {
		return DriveFolder{}, ErrNotFound
	}
	if err != nil {
		return DriveFolder{}, fmt.Errorf("store: reading a drive folder: %w", err)
	}
	return out, nil
}

// Children returns the subfolders of a folder, ordered by name.
func (d *DriveFolders) Children(ctx context.Context, q Querier, folderID int64) ([]DriveFolder, error) {
	var out []DriveFolder
	err := q.SelectContext(ctx, &out, `
		SELECT `+driveFolderColumns+`
		FROM drive_folders
		WHERE parent_id = $1
		ORDER BY lower(name)`, folderID)
	if err != nil {
		return nil, fmt.Errorf("store: listing drive folders: %w", err)
	}
	return out, nil
}

// GetByName returns a child folder by its parent and name.
func (d *DriveFolders) GetByName(ctx context.Context, q Querier, parentID int64, name string) (DriveFolder, error) {
	var out DriveFolder
	err := q.GetContext(ctx, &out, `
		SELECT `+driveFolderColumns+`
		FROM drive_folders
		WHERE parent_id = $1 AND lower(name) = lower($2)`, parentID, strings.TrimSpace(name))
	if IsNotFound(err) {
		return DriveFolder{}, ErrNotFound
	}
	if err != nil {
		return DriveFolder{}, fmt.Errorf("store: reading a drive folder by name: %w", err)
	}
	return out, nil
}

// CreateFolder stores one child folder.
func (d *DriveFolders) CreateFolder(ctx context.Context, q Querier, owner string, parent int64, name string) (DriveFolder, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return DriveFolder{}, fmt.Errorf("store: a drive folder needs a name")
	}
	var out DriveFolder
	err := q.QueryRowxContext(ctx, `
		INSERT INTO drive_folders (owner, parent_id, name)
		VALUES ($1, $2, $3)
		RETURNING `+driveFolderColumns,
		strings.ToLower(owner), parent, name).Scan(
		&out.ID, &out.Owner, &out.ParentID, &out.Name, &out.CreatedAt, &out.UpdatedAt)
	if IsConflict(err) {
		return DriveFolder{}, ErrConflict
	}
	if err != nil {
		return DriveFolder{}, fmt.Errorf("store: creating a drive folder: %w", err)
	}
	return out, nil
}

// UpdateFolder renames and/or moves a folder. A nil parent leaves the parent
// unchanged when name is the only change; callers pass a concrete parent when
// moving.
func (d *DriveFolders) UpdateFolder(ctx context.Context, q Querier, id int64, name string, parentID *int64) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("store: a drive folder needs a name")
	}
	res, err := q.ExecContext(ctx, `
		UPDATE drive_folders
		SET name = $2, parent_id = COALESCE($3, parent_id), updated_at = now()
		WHERE id = $1`, id, name, parentID)
	if err != nil {
		if IsConflict(err) {
			return ErrConflict
		}
		return fmt.Errorf("store: updating a drive folder: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteFolder removes a folder; descendants and files cascade.
func (d *DriveFolders) DeleteFolder(ctx context.Context, q Querier, id int64) error {
	res, err := q.ExecContext(ctx, `DELETE FROM drive_folders WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("store: deleting a drive folder: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Ancestors returns the folder and every ancestor up to the root, in that
// order. It is the chain a share may be attached to any member of.
func (d *DriveFolders) Ancestors(ctx context.Context, q Querier, id int64) ([]DriveFolder, error) {
	var out []DriveFolder
	err := q.SelectContext(ctx, &out, `
		WITH RECURSIVE chain AS (
		    SELECT id, owner, parent_id, name, created_at, updated_at
		    FROM drive_folders WHERE id = $1
		    UNION ALL
		    SELECT f.id, f.owner, f.parent_id, f.name, f.created_at, f.updated_at
		    FROM drive_folders f
		    JOIN chain c ON f.id = c.parent_id
		)
		SELECT * FROM chain`, id)
	if err != nil {
		return nil, fmt.Errorf("store: reading the drive ancestor chain: %w", err)
	}
	return out, nil
}

// DriveFiles reads and writes drive_files. It is stateless.
type DriveFiles struct{}

// NewDriveFiles returns the repository.
func NewDriveFiles() *DriveFiles { return &DriveFiles{} }

const driveFileColumns = `id, folder_id, name, mime, size, blob_sha256,
	created_by, created_at, updated_at`

// Files returns the files directly inside a folder, ordered by name.
func (f *DriveFiles) Files(ctx context.Context, q Querier, folderID int64) ([]DriveFile, error) {
	var out []DriveFile
	err := q.SelectContext(ctx, &out, `
		SELECT `+driveFileColumns+`
		FROM drive_files
		WHERE folder_id = $1
		ORDER BY lower(name)`, folderID)
	if err != nil {
		return nil, fmt.Errorf("store: listing drive files: %w", err)
	}
	return out, nil
}

// Get returns one file by id.
func (f *DriveFiles) Get(ctx context.Context, q Querier, id int64) (DriveFile, error) {
	var out DriveFile
	err := q.GetContext(ctx, &out, `
		SELECT `+driveFileColumns+` FROM drive_files WHERE id = $1`, id)
	if IsNotFound(err) {
		return DriveFile{}, ErrNotFound
	}
	if err != nil {
		return DriveFile{}, fmt.Errorf("store: reading a drive file: %w", err)
	}
	return out, nil
}

// GetByName returns a file by its folder and name, which is how the WebDAV
// path and upload overwrite find an existing entry.
func (f *DriveFiles) GetByName(ctx context.Context, q Querier, folderID int64, name string) (DriveFile, error) {
	var out DriveFile
	err := q.GetContext(ctx, &out, `
		SELECT `+driveFileColumns+`
		FROM drive_files
		WHERE folder_id = $1 AND name = $2`, folderID, strings.TrimSpace(name))
	if IsNotFound(err) {
		return DriveFile{}, ErrNotFound
	}
	if err != nil {
		return DriveFile{}, fmt.Errorf("store: reading a drive file by name: %w", err)
	}
	return out, nil
}

// CreateFile stores one file. The caller has already put the bytes in the blob
// store; this row references that digest.
func (f *DriveFiles) CreateFile(ctx context.Context, q Querier, in DriveFile) (DriveFile, error) {
	var out DriveFile
	err := q.QueryRowxContext(ctx, `
		INSERT INTO drive_files (folder_id, name, mime, size, blob_sha256, created_by)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+driveFileColumns,
		in.FolderID, in.Name, in.MIME, in.Size, in.BlobSHA256,
		strings.ToLower(in.CreatedBy)).Scan(
		&out.ID, &out.FolderID, &out.Name, &out.MIME, &out.Size, &out.BlobSHA256,
		&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt)
	if IsConflict(err) {
		return DriveFile{}, ErrConflict
	}
	if err != nil {
		return DriveFile{}, fmt.Errorf("store: creating a drive file: %w", err)
	}
	return out, nil
}

// UpdateFile replaces a file's name, folder, or bytes. Nil fields are left
// alone.
func (f *DriveFiles) UpdateFile(ctx context.Context, q Querier, id int64, name string, folderID *int64, mime string, size int64, digest []byte) error {
	query := `
		UPDATE drive_files
		SET name = COALESCE(NULLIF($2, ''), name),
		    folder_id = COALESCE($3, folder_id),
		    mime = COALESCE(NULLIF($4, ''), mime),
		    size = COALESCE(NULLIF($5, 0), size),
		    blob_sha256 = COALESCE($6, blob_sha256),
		    updated_at = now()
		WHERE id = $1`
	res, err := q.ExecContext(ctx, query, id, strings.TrimSpace(name), folderID, mime, size, digest)
	if err != nil {
		if IsConflict(err) {
			return ErrConflict
		}
		return fmt.Errorf("store: updating a drive file: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteFile removes one file; the blob is left to the store's retention.
func (f *DriveFiles) DeleteFile(ctx context.Context, q Querier, id int64) error {
	res, err := q.ExecContext(ctx, `DELETE FROM drive_files WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("store: deleting a drive file: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DriveShares reads and writes drive_shares. It is stateless.
type DriveShares struct{}

// NewDriveShares returns the repository.
func NewDriveShares() *DriveShares { return &DriveShares{} }

const driveShareColumns = `id, folder_id, subject_kind, subject_address,
	subject_group_id, level, COALESCE(token, '') AS token, created_by, created_at`

// ListShares returns the grants on a folder.
func (s *DriveShares) ListShares(ctx context.Context, q Querier, folderID int64) ([]DriveShare, error) {
	var out []DriveShare
	err := q.SelectContext(ctx, &out, `
		SELECT `+driveShareColumns+`
		FROM drive_shares
		WHERE folder_id = $1
		ORDER BY subject_kind, COALESCE(subject_address, ''), COALESCE(subject_group_id, 0)`, folderID)
	if err != nil {
		return nil, fmt.Errorf("store: listing drive shares: %w", err)
	}
	return out, nil
}

// SharesForSubject returns every share naming this address or one of its
// groups. It is how a search finds the trees somebody else has opened to the
// caller.
func (s *DriveShares) SharesForSubject(ctx context.Context, q Querier, address string, groupIDs []int64) ([]DriveShare, error) {
	query := `
		SELECT ` + driveShareColumns + `
		FROM drive_shares
		WHERE (subject_kind = 'user' AND subject_address = $1)`
	args := []any{strings.ToLower(strings.TrimSpace(address))}
	if len(groupIDs) > 0 {
		query += ` OR (subject_kind = 'group' AND subject_group_id = ANY($2))`
		args = append(args, groupIDs)
	}
	var out []DriveShare
	if err := q.SelectContext(ctx, &out, query, args...); err != nil {
		return nil, fmt.Errorf("store: listing drive shares for a subject: %w", err)
	}
	return out, nil
}

// CreateShare stores one grant.
func (s *DriveShares) CreateShare(ctx context.Context, q Querier, share DriveShare) (DriveShare, error) {
	var out DriveShare
	err := q.QueryRowxContext(ctx, `
		INSERT INTO drive_shares
		    (folder_id, subject_kind, subject_address, subject_group_id, level, token, created_by)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7)
		RETURNING `+driveShareColumns,
		share.FolderID, share.SubjectKind, share.SubjectAddress,
		share.SubjectGroupID, share.Level, share.Token,
		strings.ToLower(share.CreatedBy)).Scan(
		&out.ID, &out.FolderID, &out.SubjectKind, &out.SubjectAddress,
		&out.SubjectGroupID, &out.Level, &out.Token, &out.CreatedBy, &out.CreatedAt)
	if IsConflict(err) {
		return DriveShare{}, ErrConflict
	}
	if err != nil {
		return DriveShare{}, fmt.Errorf("store: creating a drive share: %w", err)
	}
	return out, nil
}

// UpdateShareLevel changes one grant's read/write level in place, which is
// what sharing the same folder with the same person again means.
func (s *DriveShares) UpdateShareLevel(ctx context.Context, q Querier, folderID, id int64, level string) error {
	res, err := q.ExecContext(ctx, `
		UPDATE drive_shares SET level = $3 WHERE id = $1 AND folder_id = $2`,
		id, folderID, level)
	if err != nil {
		return fmt.Errorf("store: updating a drive share: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteShare removes one grant.
func (s *DriveShares) DeleteShare(ctx context.Context, q Querier, folderID, id int64) error {
	res, err := q.ExecContext(ctx, `
		DELETE FROM drive_shares WHERE id = $1 AND folder_id = $2`, id, folderID)
	if err != nil {
		return fmt.Errorf("store: deleting a drive share: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ByToken returns the share a public link token names.
func (s *DriveShares) ByToken(ctx context.Context, q Querier, token string) (DriveShare, error) {
	var out DriveShare
	err := q.GetContext(ctx, &out, `
		SELECT `+driveShareColumns+`
		FROM drive_shares
		WHERE token = $1 AND subject_kind = 'link'`, strings.TrimSpace(token))
	if IsNotFound(err) {
		return DriveShare{}, ErrNotFound
	}
	if err != nil {
		return DriveShare{}, fmt.Errorf("store: reading a drive link: %w", err)
	}
	return out, nil
}

// DriveFavorites reads and writes drive_favorites. It is stateless.
type DriveFavorites struct{}

// NewDriveFavorites returns the repository.
func NewDriveFavorites() *DriveFavorites { return &DriveFavorites{} }

// FolderIDs returns the folders one account has starred.
func (f *DriveFavorites) FolderIDs(ctx context.Context, q Querier, owner string) ([]int64, error) {
	var out []int64
	err := q.SelectContext(ctx, &out, `
		SELECT folder_id FROM drive_favorites
		WHERE owner = $1 AND folder_id IS NOT NULL
		ORDER BY folder_id`, strings.ToLower(strings.TrimSpace(owner)))
	if err != nil {
		return nil, fmt.Errorf("store: listing favourite folders: %w", err)
	}
	return out, nil
}

// FileIDs returns the files one account has starred.
func (f *DriveFavorites) FileIDs(ctx context.Context, q Querier, owner string) ([]int64, error) {
	var out []int64
	err := q.SelectContext(ctx, &out, `
		SELECT file_id FROM drive_favorites
		WHERE owner = $1 AND file_id IS NOT NULL
		ORDER BY file_id`, strings.ToLower(strings.TrimSpace(owner)))
	if err != nil {
		return nil, fmt.Errorf("store: listing favourite files: %w", err)
	}
	return out, nil
}

// FavoriteFolders returns the starred folders that still exist.
func (f *DriveFavorites) FavoriteFolders(ctx context.Context, q Querier, owner string) ([]DriveFolder, error) {
	var out []DriveFolder
	err := q.SelectContext(ctx, &out, `
		SELECT `+driveFolderColumns+`
		FROM drive_folders
		WHERE id IN (SELECT folder_id FROM drive_favorites
		             WHERE owner = $1 AND folder_id IS NOT NULL)
		ORDER BY lower(name)`, strings.ToLower(strings.TrimSpace(owner)))
	if err != nil {
		return nil, fmt.Errorf("store: reading favourite folders: %w", err)
	}
	return out, nil
}

// FavoriteFiles returns the starred files that still exist.
func (f *DriveFavorites) FavoriteFiles(ctx context.Context, q Querier, owner string) ([]DriveFile, error) {
	var out []DriveFile
	err := q.SelectContext(ctx, &out, `
		SELECT f.id, f.folder_id, f.name, f.mime, f.size, f.blob_sha256,
		       f.created_by, f.created_at, f.updated_at
		FROM drive_files f
		WHERE f.id IN (SELECT file_id FROM drive_favorites
		               WHERE owner = $1 AND file_id IS NOT NULL)
		ORDER BY lower(f.name)`, strings.ToLower(strings.TrimSpace(owner)))
	if err != nil {
		return nil, fmt.Errorf("store: reading favourite files: %w", err)
	}
	return out, nil
}

// AddFolder stars a folder. Starring twice keeps one row.
func (f *DriveFavorites) AddFolder(ctx context.Context, q Querier, owner string, folderID int64) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO drive_favorites (owner, folder_id)
		VALUES ($1, $2)
		ON CONFLICT (owner, folder_id) WHERE folder_id IS NOT NULL DO NOTHING`,
		strings.ToLower(strings.TrimSpace(owner)), folderID)
	if err != nil {
		return fmt.Errorf("store: adding a favourite folder: %w", err)
	}
	return nil
}

// RemoveFolder unstars a folder. Removing one that was never starred is fine.
func (f *DriveFavorites) RemoveFolder(ctx context.Context, q Querier, owner string, folderID int64) error {
	_, err := q.ExecContext(ctx, `
		DELETE FROM drive_favorites WHERE owner = $1 AND folder_id = $2`,
		strings.ToLower(strings.TrimSpace(owner)), folderID)
	if err != nil {
		return fmt.Errorf("store: removing a favourite folder: %w", err)
	}
	return nil
}

// AddFile stars a file. Starring twice keeps one row.
func (f *DriveFavorites) AddFile(ctx context.Context, q Querier, owner string, fileID int64) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO drive_favorites (owner, file_id)
		VALUES ($1, $2)
		ON CONFLICT (owner, file_id) WHERE file_id IS NOT NULL DO NOTHING`,
		strings.ToLower(strings.TrimSpace(owner)), fileID)
	if err != nil {
		return fmt.Errorf("store: adding a favourite file: %w", err)
	}
	return nil
}

// RemoveFile unstars a file. Removing one that was never starred is fine.
func (f *DriveFavorites) RemoveFile(ctx context.Context, q Querier, owner string, fileID int64) error {
	_, err := q.ExecContext(ctx, `
		DELETE FROM drive_favorites WHERE owner = $1 AND file_id = $2`,
		strings.ToLower(strings.TrimSpace(owner)), fileID)
	if err != nil {
		return fmt.Errorf("store: removing a favourite file: %w", err)
	}
	return nil
}
