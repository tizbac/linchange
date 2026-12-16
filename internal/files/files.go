// Package files is linchange's document drive: folder trees, stored files,
// shares to organization members and public links, and the rules that keep
// file storage inside the same quota as mail.
//
// Bytes live in the blob store, addressed by digest, exactly like message
// bodies: a file shared with several people is stored once, and quota
// arithmetic is a counter rather than a sum over rows.
package files

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/config"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/store"
)

// Errors returned by this package.
var (
	// ErrInvalid is a request the caller can fix.
	ErrInvalid = errors.New("files: invalid request")
	// ErrDenied means the caller has no grant on the folder.
	ErrDenied = errors.New("files: denied")
	// ErrNotFound means the folder, file or share does not exist, or does not
	// exist for this caller.
	ErrNotFound = errors.New("files: not found")
	// ErrQuota means the upload would push the account past its mailbox quota.
	// Files share that quota with mail, so one counter decides both.
	ErrQuota = errors.New("files: quota exceeded")
	// ErrConflict means a folder or file of that name already exists.
	ErrConflict = errors.New("files: already exists")
)

// ErrZipTooLarge means a folder archive would exceed the streaming bound.
var ErrZipTooLarge = errors.New("files: the folder is too large for one archive")

// maxZipBytes bounds one folder archive. Streaming keeps memory flat, but an
// archive still costs bandwidth and download time, so it is capped rather than
// letting a click on an enormous tree run unbounded.
const maxZipBytes = int64(512 << 20)

// defaultMaxUploadBytes is the upload bound when configuration leaves it unset.
const defaultMaxUploadBytes = 100 << 20

// defaultQuotaBytes is the fallback mailbox quota when an account inherits
// nothing, matching the mail delivery path.
const defaultQuotaBytes = 10_737_418_240

// CraftApps maps a file extension to the StoryTold craft app that can edit it.
// Empty URLs mean that app is not configured for this deployment.
type CraftApps struct {
	WordCraftURL     string
	GridCraftURL     string
	CADCraftURL      string
	DeckCraftURL     string
	PdfCraftURL      string
	PhotoCraftURL    string
	VectorCraftURL   string
	FilmCraftURL     string
	LightCraftURL    string
	EffectCraftURL   string
	DesignCraftURL   string
	FigCraftURL      string
	TextureCraftURL  string
	MaterialCraftURL string
	SoundCraftURL    string
	CraftAnythingURL string
	SolidCraftURL    string
}

// Service implements the drive over the database and blob store.
type Service struct {
	db        *sqlx.DB
	blobs     *blobstore.Store
	log       *slog.Logger
	maxUpload int64
	craft     CraftApps
	folders   *store.DriveFolders
	files     *store.DriveFiles
	shares    *store.DriveShares
	favs      *store.DriveFavorites
	groups    *store.Groups
	quotas    *store.Quotas
	users     *store.Users

	// Craft app open grants: a short-lived capability URL lets a web app that
	// has no host bridge (SolidCraft) fetch a file without the SPA's bearer
	// token. The map is per-process, which is enough for one open.
	mu         sync.Mutex
	openGrants map[string]openGrant
}

type openGrant struct {
	owner   string
	fileID  int64
	expires time.Time
}

const craftOpenTTL = 10 * time.Minute

// Options configures a Service.
type Options struct {
	DB             *sqlx.DB
	Blobs          *blobstore.Store
	MaxUploadBytes int64
	Craft          config.Craft
	Logger         *slog.Logger
}

// New builds the drive service.
func New(opts Options) (*Service, error) {
	if opts.DB == nil {
		return nil, errors.New("files: a database handle is required")
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	maxUpload := opts.MaxUploadBytes
	if maxUpload <= 0 {
		maxUpload = defaultMaxUploadBytes
	}
	return &Service{
		db:        opts.DB,
		blobs:     opts.Blobs,
		log:       log,
		maxUpload: maxUpload,
		craft: CraftApps{
			WordCraftURL:     opts.Craft.WordCraftURL,
			GridCraftURL:     opts.Craft.GridCraftURL,
			CADCraftURL:      opts.Craft.CADCraftURL,
			DeckCraftURL:     opts.Craft.DeckCraftURL,
			PdfCraftURL:      opts.Craft.PdfCraftURL,
			PhotoCraftURL:    opts.Craft.PhotoCraftURL,
			VectorCraftURL:   opts.Craft.VectorCraftURL,
			FilmCraftURL:     opts.Craft.FilmCraftURL,
			LightCraftURL:    opts.Craft.LightCraftURL,
			EffectCraftURL:   opts.Craft.EffectCraftURL,
			DesignCraftURL:   opts.Craft.DesignCraftURL,
			FigCraftURL:      opts.Craft.FigCraftURL,
			TextureCraftURL:  opts.Craft.TextureCraftURL,
			MaterialCraftURL: opts.Craft.MaterialCraftURL,
			SoundCraftURL:    opts.Craft.SoundCraftURL,
			CraftAnythingURL: opts.Craft.CraftAnythingURL,
			SolidCraftURL:    opts.Craft.SolidCraftURL,
		},
		folders:    store.NewDriveFolders(),
		files:      store.NewDriveFiles(),
		shares:     store.NewDriveShares(),
		favs:       store.NewDriveFavorites(),
		groups:     store.NewGroups(),
		quotas:     store.NewQuotas(),
		users:      store.NewUsers(),
		openGrants: map[string]openGrant{},
	}, nil
}

// MaxUploadBytes is the configured bound on one stored file.
func (s *Service) MaxUploadBytes() int64 { return s.maxUpload }

// Root returns the caller's drive root.
func (s *Service) Root(ctx context.Context, owner string) (store.DriveFolder, error) {
	return s.folders.EnsureRoot(ctx, s.db, owner)
}

// CraftAppURL returns the configured URL for a craft app id. It is used when
// creating a new document, which has no file name yet.
func (s *Service) CraftAppURL(app string) string {
	switch app {
	case "wordcraft":
		return s.craft.WordCraftURL
	case "gridcraft":
		return s.craft.GridCraftURL
	case "cadcraft":
		return s.craft.CADCraftURL
	case "deckcraft":
		return s.craft.DeckCraftURL
	case "pdfcraft":
		return s.craft.PdfCraftURL
	case "photocraft":
		return s.craft.PhotoCraftURL
	case "vectorcraft":
		return s.craft.VectorCraftURL
	case "filmcraft":
		return s.craft.FilmCraftURL
	case "lightcraft":
		return s.craft.LightCraftURL
	case "effectcraft":
		return s.craft.EffectCraftURL
	case "designcraft":
		return s.craft.DesignCraftURL
	case "figcraft":
		return s.craft.FigCraftURL
	case "texturecraft":
		return s.craft.TextureCraftURL
	case "materialcraft":
		return s.craft.MaterialCraftURL
	case "soundcraft":
		return s.craft.SoundCraftURL
	case "craft-anything":
		return s.craft.CraftAnythingURL
	case "solidcraft":
		return s.craft.SolidCraftURL
	}
	return ""
}

// CraftAppFor returns the craft app id and URL for a file name. The URL is
// empty when the deployment has not configured that app.
func (s *Service) CraftAppFor(name string) (app, url string) {
	ext := strings.ToLower(strings.TrimSpace(filepathExt(name)))
	switch ext {
	case ".docx", ".doc", ".odt", ".rtf", ".md", ".markdown", ".txt":
		return "wordcraft", s.craft.WordCraftURL
	case ".xlsx", ".xls", ".ods", ".csv", ".tsv":
		return "gridcraft", s.craft.GridCraftURL
	case ".dxf", ".dwg":
		return "cadcraft", s.craft.CADCraftURL
	case ".pptx", ".potx", ".ppsx", ".ppt", ".pot", ".pps", ".deckcraft":
		return "deckcraft", s.craft.DeckCraftURL
	case ".pdf":
		return "pdfcraft", s.craft.PdfCraftURL
	case ".psd", ".psb", ".png", ".jpg", ".jpeg", ".webp", ".bmp", ".gif", ".tif", ".tiff":
		return "photocraft", s.craft.PhotoCraftURL
	case ".vectorcraft", ".svg", ".svgz", ".ai", ".eps":
		return "vectorcraft", s.craft.VectorCraftURL
	case ".fcproj", ".mp4", ".mov", ".mkv", ".avi", ".webm", ".m4v", ".mts", ".m2ts":
		return "filmcraft", s.craft.FilmCraftURL
	case ".lightcraft", ".cr2", ".cr3", ".nef", ".arw", ".dng", ".orf", ".rw2", ".raf", ".raw":
		return "lightcraft", s.craft.LightCraftURL
	case ".ecproj":
		return "effectcraft", s.craft.EffectCraftURL
	case ".designcraft", ".idml":
		return "designcraft", s.craft.DesignCraftURL
	case ".figcraft", ".fig":
		return "figcraft", s.craft.FigCraftURL
	case ".texturecraft", ".obj", ".fbx", ".glb", ".gltf":
		return "texturecraft", s.craft.TextureCraftURL
	case ".sbs", ".mtl":
		return "materialcraft", s.craft.MaterialCraftURL
	case ".soundcraft", ".wav", ".mp3", ".flac", ".ogg", ".m4a", ".aiff", ".aif", ".mid", ".midi":
		return "soundcraft", s.craft.SoundCraftURL
	case ".craftanything":
		return "craft-anything", s.craft.CraftAnythingURL
	case ".sc", ".scad", ".stl", ".step", ".solidcraft":
		return "solidcraft", s.craft.SolidCraftURL
	}
	return "", ""
}

func filepathExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}

// level reports the caller's grant on a folder: "write" when the folder is
// theirs or a write share covers it, "read" for a read share, and an error
// when no grant applies. Shares on any ancestor cover the descendants.
func (s *Service) level(ctx context.Context, owner string, folderID int64) (string, error) {
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(folder.Owner, owner) {
		return store.DriveShareWrite, nil
	}
	groups, err := s.groups.ForMember(ctx, s.db, owner)
	if err != nil {
		return "", fmt.Errorf("files: reading group membership: %w", err)
	}
	groupIDs := make(map[int64]bool, len(groups))
	for _, g := range groups {
		groupIDs[g.ID] = true
	}
	chain, err := s.folders.Ancestors(ctx, s.db, folderID)
	if err != nil {
		return "", err
	}
	best := ""
	for _, ancestor := range chain {
		shares, err := s.shares.ListShares(ctx, s.db, ancestor.ID)
		if err != nil {
			return "", err
		}
		for _, share := range shares {
			switch share.SubjectKind {
			case store.DriveShareUser:
				if share.SubjectAddress != nil && strings.EqualFold(*share.SubjectAddress, owner) {
					if share.Level == store.DriveShareWrite || best == "" {
						best = share.Level
					}
				}
			case store.DriveShareGroup:
				if share.SubjectGroupID != nil && groupIDs[*share.SubjectGroupID] {
					if share.Level == store.DriveShareWrite || best == "" {
						best = share.Level
					}
				}
			}
		}
	}
	if best == "" {
		return "", ErrDenied
	}
	return best, nil
}

// requireWrite refuses a caller who only has read access.
func (s *Service) requireWrite(ctx context.Context, owner string, folderID int64) error {
	level, err := s.level(ctx, owner, folderID)
	if err != nil {
		if errors.Is(err, ErrDenied) || errors.Is(err, store.ErrNotFound) {
			return ErrDenied
		}
		return err
	}
	if level != store.DriveShareWrite {
		return ErrDenied
	}
	return nil
}

// Browse returns one folder, its breadcrumb, its children and, for the owner,
// the shares on it. It is what the explorer's one page needs.
type BrowseResult struct {
	Folder     store.DriveFolder
	Breadcrumb []store.DriveFolder
	Folders    []store.DriveFolder
	Files      []store.DriveFile
	Shares     []store.DriveShare
	Level      string
	// Owner is the account whose drive this is.
	Owner string
}

// Browse returns a folder the caller may read.
func (s *Service) Browse(ctx context.Context, owner string, folderID int64) (BrowseResult, error) {
	level, err := s.level(ctx, owner, folderID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return BrowseResult{}, ErrNotFound
		}
		return BrowseResult{}, err
	}
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, err
	}
	out := BrowseResult{
		Folder:  folder,
		Level:   level,
		Owner:   folder.Owner,
		Folders: []store.DriveFolder{},
		Files:   []store.DriveFile{},
	}
	children, err := s.folders.Children(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, err
	}
	out.Folders = children
	list, err := s.files.Files(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, err
	}
	out.Files = list
	chain, err := s.folders.Ancestors(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, err
	}
	// Ancestors are leaf-first; the breadcrumb reads root-first.
	for i := len(chain) - 1; i >= 0; i-- {
		out.Breadcrumb = append(out.Breadcrumb, chain[i])
	}
	if strings.EqualFold(folder.Owner, owner) {
		shares, err := s.shares.ListShares(ctx, s.db, folderID)
		if err != nil {
			return BrowseResult{}, err
		}
		out.Shares = shares
	}
	return out, nil
}

// CreateFolder adds a child folder. A share with write access may add folders
// to somebody else's drive; the folder still belongs to the drive's owner, so
// the tree cannot end up with two owners.
func (s *Service) CreateFolder(ctx context.Context, owner string, parentID int64, name string) (store.DriveFolder, error) {
	if err := s.requireWrite(ctx, owner, parentID); err != nil {
		return store.DriveFolder{}, err
	}
	parent, err := s.folders.Get(ctx, s.db, parentID)
	if err != nil {
		return store.DriveFolder{}, translate(err)
	}
	name = cleanName(name)
	if name == "" {
		return store.DriveFolder{}, fmt.Errorf("%w: a folder needs a name", ErrInvalid)
	}
	if len([]rune(name)) > maxNameRunes {
		return store.DriveFolder{}, fmt.Errorf("%w: the name is too long", ErrInvalid)
	}
	folder, err := s.folders.CreateFolder(ctx, s.db, parent.Owner, parentID, name)
	if err != nil {
		return store.DriveFolder{}, translate(err)
	}
	return folder, nil
}

// UpdateFolder renames a folder and optionally moves it. Moving the root, or a
// folder into its own subtree, is refused.
func (s *Service) UpdateFolder(ctx context.Context, owner string, folderID int64, name string, parentID *int64) (store.DriveFolder, error) {
	if err := s.requireWrite(ctx, owner, folderID); err != nil {
		return store.DriveFolder{}, err
	}
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return store.DriveFolder{}, translate(err)
	}
	if folder.ParentID == nil {
		// The root cannot be renamed or moved by a share; it is the drive.
		if !strings.EqualFold(folder.Owner, owner) {
			return store.DriveFolder{}, ErrDenied
		}
		return store.DriveFolder{}, fmt.Errorf("%w: the drive root cannot be moved or renamed", ErrInvalid)
	}
	name = cleanName(name)
	if name == "" {
		return store.DriveFolder{}, fmt.Errorf("%w: a folder needs a name", ErrInvalid)
	}
	if parentID != nil {
		if err := s.requireWrite(ctx, owner, *parentID); err != nil {
			return store.DriveFolder{}, err
		}
		dest, err := s.folders.Get(ctx, s.db, *parentID)
		if err != nil {
			return store.DriveFolder{}, translate(err)
		}
		if dest.Owner != folder.Owner {
			return store.DriveFolder{}, fmt.Errorf("%w: a folder cannot cross drives", ErrInvalid)
		}
		chain, err := s.folders.Ancestors(ctx, s.db, *parentID)
		if err != nil {
			return store.DriveFolder{}, err
		}
		for _, ancestor := range chain {
			if ancestor.ID == folderID {
				return store.DriveFolder{}, fmt.Errorf("%w: a folder cannot be moved into itself", ErrInvalid)
			}
		}
	}
	if err := s.folders.UpdateFolder(ctx, s.db, folderID, name, parentID); err != nil {
		return store.DriveFolder{}, translate(err)
	}
	return s.folders.Get(ctx, s.db, folderID)
}

// DeleteFolder removes a folder, its descendants and their files.
func (s *Service) DeleteFolder(ctx context.Context, owner string, folderID int64) error {
	if err := s.requireWrite(ctx, owner, folderID); err != nil {
		return err
	}
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return translate(err)
	}
	if folder.ParentID == nil {
		return fmt.Errorf("%w: the drive root cannot be deleted", ErrInvalid)
	}
	// Collect the bytes this subtree holds so the shared quota is released in
	// the same transaction as the rows.
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		bytes, err := s.subtreeBytes(ctx, tx, folderID)
		if err != nil {
			return err
		}
		if err := s.folders.DeleteFolder(ctx, tx, folderID); err != nil {
			return err
		}
		if bytes > 0 {
			if _, err := s.quotas.AdjustBytes(ctx, tx, folder.Owner, -bytes); err != nil {
				return err
			}
		}
		return nil
	})
	return translate(err)
}

// subtreeBytes sums the file sizes under a folder, including descendants.
func (s *Service) subtreeBytes(ctx context.Context, q store.Querier, folderID int64) (int64, error) {
	var bytes int64
	err := q.GetContext(ctx, &bytes, `
		WITH RECURSIVE sub AS (
		    SELECT id FROM drive_folders WHERE id = $1
		    UNION ALL
		    SELECT f.id FROM drive_folders f JOIN sub s ON f.parent_id = s.id
		)
		SELECT COALESCE(sum(size), 0) FROM drive_files WHERE folder_id IN (SELECT id FROM sub)`, folderID)
	if err != nil {
		return 0, fmt.Errorf("files: summing a folder's bytes: %w", err)
	}
	return bytes, nil
}

// Upload stores one new file in a folder.
func (s *Service) Upload(ctx context.Context, owner string, folderID int64, name, mime string, data []byte) (store.DriveFile, error) {
	if err := s.requireWrite(ctx, owner, folderID); err != nil {
		return store.DriveFile{}, err
	}
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return store.DriveFile{}, translate(err)
	}
	name = cleanName(name)
	if name == "" {
		return store.DriveFile{}, fmt.Errorf("%w: a file needs a name", ErrInvalid)
	}
	if len([]rune(name)) > maxNameRunes {
		return store.DriveFile{}, fmt.Errorf("%w: the name is too long", ErrInvalid)
	}
	if len(data) == 0 {
		return store.DriveFile{}, fmt.Errorf("%w: a file cannot be empty", ErrInvalid)
	}
	if int64(len(data)) > s.maxUpload {
		return store.DriveFile{}, fmt.Errorf("%w: the file is larger than the configured upload limit", ErrInvalid)
	}
	if s.blobs == nil {
		return store.DriveFile{}, errors.New("files: no blob store is configured")
	}
	mime = strings.TrimSpace(mime)
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	digest, size, err := s.blobs.Put(data)
	if err != nil {
		return store.DriveFile{}, fmt.Errorf("files: storing the file: %w", err)
	}
	var out store.DriveFile
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		if err := s.checkQuota(ctx, tx, folder.Owner, size); err != nil {
			return err
		}
		row, err := s.files.CreateFile(ctx, tx, store.DriveFile{
			FolderID:   folderID,
			Name:       name,
			MIME:       mime,
			Size:       size,
			BlobSHA256: digest[:],
			CreatedBy:  owner,
		})
		if err != nil {
			return err
		}
		if _, err := s.quotas.AdjustBytes(ctx, tx, folder.Owner, size); err != nil {
			return err
		}
		out = row
		return nil
	})
	if err != nil {
		return store.DriveFile{}, translate(err)
	}
	return out, nil
}

// Replace overwrites a file's bytes. The quota is moved by the size difference,
// so a replacement either charges the difference or releases it.
func (s *Service) Replace(ctx context.Context, owner string, fileID int64, mime string, data []byte) (store.DriveFile, error) {
	file, err := s.files.Get(ctx, s.db, fileID)
	if err != nil {
		return store.DriveFile{}, translate(err)
	}
	if err := s.requireWrite(ctx, owner, file.FolderID); err != nil {
		return store.DriveFile{}, err
	}
	folder, err := s.folders.Get(ctx, s.db, file.FolderID)
	if err != nil {
		return store.DriveFile{}, translate(err)
	}
	if len(data) == 0 {
		return store.DriveFile{}, fmt.Errorf("%w: a file cannot be empty", ErrInvalid)
	}
	if int64(len(data)) > s.maxUpload {
		return store.DriveFile{}, fmt.Errorf("%w: the file is larger than the configured upload limit", ErrInvalid)
	}
	if s.blobs == nil {
		return store.DriveFile{}, errors.New("files: no blob store is configured")
	}
	mime = strings.TrimSpace(mime)
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	digest, size, err := s.blobs.Put(data)
	if err != nil {
		return store.DriveFile{}, fmt.Errorf("files: storing the file: %w", err)
	}
	delta := size - file.Size
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		if delta > 0 {
			if err := s.checkQuota(ctx, tx, folder.Owner, delta); err != nil {
				return err
			}
		}
		if err := s.files.UpdateFile(ctx, tx, fileID, "", nil, mime, size, digest[:]); err != nil {
			return err
		}
		if delta != 0 {
			if _, err := s.quotas.AdjustBytes(ctx, tx, folder.Owner, delta); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return store.DriveFile{}, translate(err)
	}
	return s.files.Get(ctx, s.db, fileID)
}

// UpdateFile renames and/or moves a file.
func (s *Service) UpdateFile(ctx context.Context, owner string, fileID int64, name string, folderID *int64) (store.DriveFile, error) {
	file, err := s.files.Get(ctx, s.db, fileID)
	if err != nil {
		return store.DriveFile{}, translate(err)
	}
	if err := s.requireWrite(ctx, owner, file.FolderID); err != nil {
		return store.DriveFile{}, err
	}
	name = cleanName(name)
	if name != "" && len([]rune(name)) > maxNameRunes {
		return store.DriveFile{}, fmt.Errorf("%w: the name is too long", ErrInvalid)
	}
	if folderID != nil {
		if err := s.requireWrite(ctx, owner, *folderID); err != nil {
			return store.DriveFile{}, err
		}
		dest, err := s.folders.Get(ctx, s.db, *folderID)
		if err != nil {
			return store.DriveFile{}, translate(err)
		}
		source, err := s.folders.Get(ctx, s.db, file.FolderID)
		if err != nil {
			return store.DriveFile{}, translate(err)
		}
		if dest.Owner != source.Owner {
			return store.DriveFile{}, fmt.Errorf("%w: a file cannot cross drives", ErrInvalid)
		}
	}
	if err := s.files.UpdateFile(ctx, s.db, fileID, name, folderID, "", 0, nil); err != nil {
		return store.DriveFile{}, translate(err)
	}
	return s.files.Get(ctx, s.db, fileID)
}

// Delete removes a file and releases its bytes from the shared quota.
func (s *Service) Delete(ctx context.Context, owner string, fileID int64) error {
	file, err := s.files.Get(ctx, s.db, fileID)
	if err != nil {
		return translate(err)
	}
	if err := s.requireWrite(ctx, owner, file.FolderID); err != nil {
		return err
	}
	folder, err := s.folders.Get(ctx, s.db, file.FolderID)
	if err != nil {
		return translate(err)
	}
	err = store.InTx(ctx, s.db, func(tx *sqlx.Tx) error {
		if err := s.files.DeleteFile(ctx, tx, fileID); err != nil {
			return err
		}
		if file.Size > 0 {
			if _, err := s.quotas.AdjustBytes(ctx, tx, folder.Owner, -file.Size); err != nil {
				return err
			}
		}
		return nil
	})
	return translate(err)
}

// Get returns a file and its bytes if the caller may read its folder.
func (s *Service) Get(ctx context.Context, owner string, fileID int64) (store.DriveFile, []byte, error) {
	file, err := s.files.Get(ctx, s.db, fileID)
	if err != nil {
		return store.DriveFile{}, nil, translate(err)
	}
	if _, err := s.level(ctx, owner, file.FolderID); err != nil {
		if errors.Is(err, ErrDenied) || errors.Is(err, store.ErrNotFound) {
			return store.DriveFile{}, nil, ErrDenied
		}
		return store.DriveFile{}, nil, err
	}
	if s.blobs == nil {
		return store.DriveFile{}, nil, errors.New("files: no blob store is configured")
	}
	digest, err := digestFromBytes(file.BlobSHA256)
	if err != nil {
		return store.DriveFile{}, nil, err
	}
	data, err := s.blobs.Get(digest)
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			return store.DriveFile{}, nil, ErrNotFound
		}
		return store.DriveFile{}, nil, fmt.Errorf("files: reading the file: %w", err)
	}
	return file, data, nil
}

// checkQuota refuses an upload that would push an account past its shared
// mailbox quota. Zero (or a nil quota) is unlimited, exactly as the mail path
// spells it.
func (s *Service) checkQuota(ctx context.Context, q store.Querier, owner string, adding int64) error {
	limit, err := s.quotaLimit(ctx, q, owner)
	if err != nil {
		return err
	}
	if limit <= 0 {
		return nil
	}
	exceeded, err := s.quotas.Exceeded(ctx, q, owner, limit, adding)
	if err != nil {
		return err
	}
	if exceeded {
		return fmt.Errorf("%w: this upload would exceed the mailbox quota shared with mail", ErrQuota)
	}
	return nil
}

func (s *Service) quotaLimit(ctx context.Context, q store.Querier, owner string) (int64, error) {
	usr, err := s.users.Get(ctx, q, owner)
	if err != nil {
		return 0, fmt.Errorf("files: reading the quota for %s: %w", owner, err)
	}
	if usr.QuotaBytes == nil {
		return defaultQuotaBytes, nil
	}
	return *usr.QuotaBytes, nil
}

// ListShares returns the grants on a folder. Only the owner may manage them.
func (s *Service) ListShares(ctx context.Context, owner string, folderID int64) ([]store.DriveShare, error) {
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return nil, translate(err)
	}
	if !strings.EqualFold(folder.Owner, owner) {
		return nil, ErrDenied
	}
	return s.shares.ListShares(ctx, s.db, folderID)
}

// ShareUser grants one account read or write access to a folder. The owner
// manages shares; write access may also be granted by a write share holder? No:
// sharing a tree is an owner decision, so it stays with the owner.
func (s *Service) ShareUser(ctx context.Context, owner string, folderID int64, address, level string) (store.DriveShare, error) {
	if err := s.canShare(ctx, owner, folderID); err != nil {
		return store.DriveShare{}, err
	}
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" {
		return store.DriveShare{}, fmt.Errorf("%w: a share needs a person", ErrInvalid)
	}
	if _, err := store.LoadPrincipal(ctx, s.db, address); err != nil {
		return store.DriveShare{}, fmt.Errorf("%w: %s is not an account here", ErrInvalid, address)
	}
	if level != store.DriveShareRead && level != store.DriveShareWrite {
		return store.DriveShare{}, fmt.Errorf("%w: a share level is read or write", ErrInvalid)
	}
	share, err := s.shares.CreateShare(ctx, s.db, store.DriveShare{
		FolderID:       folderID,
		SubjectKind:    store.DriveShareUser,
		SubjectAddress: &address,
		Level:          level,
		CreatedBy:      owner,
	})
	if errors.Is(err, store.ErrConflict) {
		// Sharing the same person again changes the level rather than
		// refusing; the unique index is the subject, not the request.
		list, lerr := s.shares.ListShares(ctx, s.db, folderID)
		if lerr != nil {
			return store.DriveShare{}, lerr
		}
		for _, existing := range list {
			if existing.SubjectKind == store.DriveShareUser && existing.SubjectAddress != nil &&
				strings.EqualFold(*existing.SubjectAddress, address) {
				if err := s.shares.UpdateShareLevel(ctx, s.db, folderID, existing.ID, level); err != nil {
					return store.DriveShare{}, err
				}
				existing.Level = level
				return existing, nil
			}
		}
	}
	return share, translate(err)
}

// ShareGroup grants an organization group access to a folder.
func (s *Service) ShareGroup(ctx context.Context, owner string, folderID, groupID int64, level string) (store.DriveShare, error) {
	if err := s.canShare(ctx, owner, folderID); err != nil {
		return store.DriveShare{}, err
	}
	if _, err := s.groups.Get(ctx, s.db, groupID); err != nil {
		return store.DriveShare{}, fmt.Errorf("%w: no such group", ErrInvalid)
	}
	if level != store.DriveShareRead && level != store.DriveShareWrite {
		return store.DriveShare{}, fmt.Errorf("%w: a share level is read or write", ErrInvalid)
	}
	share, err := s.shares.CreateShare(ctx, s.db, store.DriveShare{
		FolderID:       folderID,
		SubjectKind:    store.DriveShareGroup,
		SubjectGroupID: &groupID,
		Level:          level,
		CreatedBy:      owner,
	})
	if errors.Is(err, store.ErrConflict) {
		list, lerr := s.shares.ListShares(ctx, s.db, folderID)
		if lerr != nil {
			return store.DriveShare{}, lerr
		}
		for _, existing := range list {
			if existing.SubjectKind == store.DriveShareGroup && existing.SubjectGroupID != nil &&
				*existing.SubjectGroupID == groupID {
				if err := s.shares.UpdateShareLevel(ctx, s.db, folderID, existing.ID, level); err != nil {
					return store.DriveShare{}, err
				}
				existing.Level = level
				return existing, nil
			}
		}
	}
	return share, translate(err)
}

// ShareLink makes the folder reachable by anybody holding the returned token.
// A link is read-only: external parties can browse and download but not write.
func (s *Service) ShareLink(ctx context.Context, owner string, folderID int64) (store.DriveShare, error) {
	if err := s.canShare(ctx, owner, folderID); err != nil {
		return store.DriveShare{}, err
	}
	token, err := newToken()
	if err != nil {
		return store.DriveShare{}, err
	}
	share, err := s.shares.CreateShare(ctx, s.db, store.DriveShare{
		FolderID:    folderID,
		SubjectKind: store.DriveShareLink,
		Level:       store.DriveShareRead,
		Token:       token,
		CreatedBy:   owner,
	})
	return share, translate(err)
}

func (s *Service) canShare(ctx context.Context, owner string, folderID int64) error {
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return translate(err)
	}
	if !strings.EqualFold(folder.Owner, owner) {
		return ErrDenied
	}
	return nil
}

// DeleteShare removes one grant.
func (s *Service) DeleteShare(ctx context.Context, owner string, folderID, shareID int64) error {
	if err := s.canShare(ctx, owner, folderID); err != nil {
		return err
	}
	return translate(s.shares.DeleteShare(ctx, s.db, folderID, shareID))
}

// LinkScope resolves a public link token and reports the folder it opens.
func (s *Service) LinkScope(ctx context.Context, token string) (store.DriveShare, store.DriveFolder, error) {
	share, err := s.shares.ByToken(ctx, s.db, token)
	if err != nil {
		return store.DriveShare{}, store.DriveFolder{}, translate(err)
	}
	folder, err := s.folders.Get(ctx, s.db, share.FolderID)
	if err != nil {
		return store.DriveShare{}, store.DriveFolder{}, translate(err)
	}
	return share, folder, nil
}

// BrowseLink returns a folder through a public link. folderID may be the share
// folder itself or a descendant; anything outside the shared tree is refused.
func (s *Service) BrowseLink(ctx context.Context, token string, folderID int64) (BrowseResult, error) {
	share, root, err := s.LinkScope(ctx, token)
	if err != nil {
		return BrowseResult{}, err
	}
	if folderID == 0 {
		folderID = root.ID
	}
	if !s.folderIn(ctx, root.ID, folderID) {
		return BrowseResult{}, ErrNotFound
	}
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, translate(err)
	}
	children, err := s.folders.Children(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, err
	}
	list, err := s.files.Files(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, err
	}
	chain, err := s.folders.Ancestors(ctx, s.db, folderID)
	if err != nil {
		return BrowseResult{}, err
	}
	out := BrowseResult{
		Folder: folder, Level: store.DriveShareRead, Owner: folder.Owner,
		Folders: children, Files: list,
	}
	// The breadcrumb starts at the folder the link names, never above it.
	start := -1
	for i, f := range chain {
		if f.ID == share.FolderID {
			start = i
			break
		}
	}
	for i := start; i >= 0; i-- {
		out.Breadcrumb = append(out.Breadcrumb, chain[i])
	}
	return out, nil
}

// folderIn reports whether target is root itself or a descendant of root.
func (s *Service) folderIn(ctx context.Context, rootID, targetID int64) bool {
	chain, err := s.folders.Ancestors(ctx, s.db, targetID)
	if err != nil {
		return false
	}
	for _, folder := range chain {
		if folder.ID == rootID {
			return true
		}
	}
	return false
}

// DownloadLink returns a file through a public link, if the link's tree holds
// it.
func (s *Service) DownloadLink(ctx context.Context, token string, fileID int64) (store.DriveFile, []byte, error) {
	_, root, err := s.LinkScope(ctx, token)
	if err != nil {
		return store.DriveFile{}, nil, err
	}
	if s.blobs == nil {
		return store.DriveFile{}, nil, errors.New("files: no blob store is configured")
	}
	file, err := s.files.Get(ctx, s.db, fileID)
	if err != nil {
		return store.DriveFile{}, nil, translate(err)
	}
	if !s.folderIn(ctx, root.ID, file.FolderID) {
		return store.DriveFile{}, nil, ErrNotFound
	}
	digest, err := digestFromBytes(file.BlobSHA256)
	if err != nil {
		return store.DriveFile{}, nil, err
	}
	data, err := s.blobs.Get(digest)
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			return store.DriveFile{}, nil, ErrNotFound
		}
		return store.DriveFile{}, nil, err
	}
	return file, data, nil
}

// ---------------------------------------------------------------------------
// Path helpers (WebDAV)
// ---------------------------------------------------------------------------

// FolderByName returns a child folder by name, or ErrNotFound.
func (s *Service) FolderByName(ctx context.Context, parentID int64, name string) (store.DriveFolder, error) {
	folder, err := s.folders.GetByName(ctx, s.db, parentID, name)
	if err != nil {
		return store.DriveFolder{}, translate(err)
	}
	return folder, nil
}

// FileByName returns a file by its folder and name.
func (s *Service) FileByName(ctx context.Context, folderID int64, name string) (store.DriveFile, error) {
	file, err := s.files.GetByName(ctx, s.db, folderID, name)
	if err != nil {
		return store.DriveFile{}, translate(err)
	}
	return file, nil
}

// List returns a folder's children, optionally recursively.
func (s *Service) List(ctx context.Context, folderID int64, recursive bool) ([]store.DriveFolder, []store.DriveFile, error) {
	folders, err := s.folders.Children(ctx, s.db, folderID)
	if err != nil {
		return nil, nil, err
	}
	files, err := s.files.Files(ctx, s.db, folderID)
	if err != nil {
		return nil, nil, err
	}
	if !recursive {
		return folders, files, nil
	}
	allFolders := folders
	allFiles := files
	for _, child := range folders {
		cf, cfiles, err := s.List(ctx, child.ID, true)
		if err != nil {
			return nil, nil, err
		}
		allFolders = append(allFolders, cf...)
		allFiles = append(allFiles, cfiles...)
	}
	return allFolders, allFiles, nil
}

// Mkdir creates a folder at a parent by name, refusing to overwrite.
func (s *Service) Mkdir(ctx context.Context, owner string, parentID int64, name string) (store.DriveFolder, error) {
	return s.CreateFolder(ctx, owner, parentID, name)
}

// UploadPath stores a file by folder and name, overwriting an existing file.
func (s *Service) UploadPath(ctx context.Context, owner string, folderID int64, name string, data []byte, overwrite bool) (store.DriveFile, bool, error) {
	existing, err := s.files.GetByName(ctx, s.db, folderID, name)
	switch {
	case err == nil:
		if !overwrite {
			return store.DriveFile{}, false, ErrConflict
		}
		updated, err := s.Replace(ctx, owner, existing.ID, "", data)
		return updated, false, err
	case errors.Is(err, store.ErrNotFound):
	default:
		return store.DriveFile{}, false, err
	}
	created, err := s.Upload(ctx, owner, folderID, name, "", data)
	if err != nil {
		return store.DriveFile{}, false, err
	}
	return created, true, nil
}

// DeletePath removes a file by id.
func (s *Service) DeletePath(ctx context.Context, owner string, fileID int64) error {
	return s.Delete(ctx, owner, fileID)
}

// Quota reports the bytes this account holds and the quota it shares with
// mail. LimitBytes zero means unlimited, as the mail path spells it.
func (s *Service) Quota(ctx context.Context, owner string) (used, limit int64, err error) {
	usage, err := s.quotas.Get(ctx, s.db, owner)
	if err != nil {
		return 0, 0, err
	}
	limit, err = s.quotaLimit(ctx, s.db, owner)
	if err != nil {
		return 0, 0, err
	}
	return usage.UsedBytes, limit, nil
}

// requireRead accepts either a read or a write grant.
func (s *Service) requireRead(ctx context.Context, owner string, folderID int64) error {
	_, err := s.level(ctx, owner, folderID)
	if err != nil {
		if errors.Is(err, ErrDenied) || errors.Is(err, store.ErrNotFound) {
			return ErrDenied
		}
		return err
	}
	return nil
}

// SearchResult is the folders and files whose names match a query.
type SearchResult struct {
	Folders []store.DriveFolder
	Files   []store.DriveFile
}

// Search finds names across the caller's own drive and the trees shared with
// them. It is one recursive query over the roots those grants name, so a deep
// folder is found without walking every folder in Go.
func (s *Service) Search(ctx context.Context, owner, query string, limit int) (SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchResult{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	root, err := s.Root(ctx, owner)
	if err != nil {
		return SearchResult{}, err
	}
	roots := []int64{root.ID}
	groups, err := s.groups.ForMember(ctx, s.db, owner)
	if err != nil {
		return SearchResult{}, err
	}
	groupIDs := make([]int64, 0, len(groups))
	for _, g := range groups {
		groupIDs = append(groupIDs, g.ID)
	}
	shares, err := s.shares.SharesForSubject(ctx, s.db, owner, groupIDs)
	if err != nil {
		return SearchResult{}, err
	}
	seen := map[int64]bool{root.ID: true}
	for _, share := range shares {
		if !seen[share.FolderID] {
			seen[share.FolderID] = true
			roots = append(roots, share.FolderID)
		}
	}
	var out SearchResult
	pattern := "%" + strings.ToLower(query) + "%"
	err = s.db.SelectContext(ctx, &out.Folders, `
		WITH RECURSIVE sub AS (
		    SELECT id FROM drive_folders WHERE id = ANY($1)
		    UNION ALL
		    SELECT f.id FROM drive_folders f JOIN sub s ON f.parent_id = s.id
		)
		SELECT id, owner, parent_id, name, created_at, updated_at
		FROM drive_folders
		WHERE id IN (SELECT id FROM sub) AND lower(name) LIKE $2
		ORDER BY lower(name)
		LIMIT $3`, roots, pattern, limit)
	if err != nil {
		return SearchResult{}, fmt.Errorf("files: searching folders: %w", err)
	}
	err = s.db.SelectContext(ctx, &out.Files, `
		WITH RECURSIVE sub AS (
		    SELECT id FROM drive_folders WHERE id = ANY($1)
		    UNION ALL
		    SELECT f.id FROM drive_folders f JOIN sub s ON f.parent_id = s.id
		)
		SELECT id, folder_id, name, mime, size, blob_sha256,
		       created_by, created_at, updated_at
		FROM drive_files
		WHERE folder_id IN (SELECT id FROM sub) AND lower(name) LIKE $2
		ORDER BY lower(name)
		LIMIT $3`, roots, pattern, limit)
	if err != nil {
		return SearchResult{}, fmt.Errorf("files: searching files: %w", err)
	}
	return out, nil
}

// SharedFolder is a folder somebody else opened to the caller, with the grant
// the share carries.
type SharedFolder struct {
	Folder store.DriveFolder
	Level  string
}

// SharedFolders returns the trees other accounts have shared with the caller,
// personally or through one of their groups. The caller's own folders are
// never part of the list.
func (s *Service) SharedFolders(ctx context.Context, owner string) ([]SharedFolder, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	groups, err := s.groups.ForMember(ctx, s.db, owner)
	if err != nil {
		return nil, fmt.Errorf("files: reading group membership: %w", err)
	}
	groupIDs := make([]int64, 0, len(groups))
	for _, g := range groups {
		groupIDs = append(groupIDs, g.ID)
	}
	shares, err := s.shares.SharesForSubject(ctx, s.db, owner, groupIDs)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	out := make([]SharedFolder, 0, len(shares))
	for _, share := range shares {
		if seen[share.FolderID] {
			continue
		}
		seen[share.FolderID] = true
		folder, err := s.folders.Get(ctx, s.db, share.FolderID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if strings.EqualFold(folder.Owner, owner) {
			continue
		}
		out = append(out, SharedFolder{Folder: folder, Level: share.Level})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Folder.Name) < strings.ToLower(out[j].Folder.Name)
	})
	return out, nil
}

// Favorites is the folders and files one account has starred. Grants can be
// revoked later, so a favourite that the caller can no longer read is left
// out rather than failing the whole sidebar.
type Favorites struct {
	Folders []store.DriveFolder
	Files   []store.DriveFile
}

// Kind values SetFavorite accepts.
const (
	FavoriteFolder = "folder"
	FavoriteFile   = "file"
)

// Favorites returns the caller's starred folders and files.
func (s *Service) Favorites(ctx context.Context, owner string) (Favorites, error) {
	folders, err := s.favs.FavoriteFolders(ctx, s.db, owner)
	if err != nil {
		return Favorites{}, err
	}
	var out Favorites
	for _, folder := range folders {
		if _, err := s.level(ctx, owner, folder.ID); err != nil {
			continue
		}
		out.Folders = append(out.Folders, folder)
	}
	files, err := s.favs.FavoriteFiles(ctx, s.db, owner)
	if err != nil {
		return Favorites{}, err
	}
	for _, file := range files {
		if _, err := s.level(ctx, owner, file.FolderID); err != nil {
			continue
		}
		out.Files = append(out.Files, file)
	}
	return out, nil
}

// SetFavorite stars or unstars one folder or file. Starring needs read access,
// so a stale link cannot add somebody else's tree to a sidebar.
func (s *Service) SetFavorite(ctx context.Context, owner, kind string, id int64, favorite bool) error {
	switch kind {
	case FavoriteFolder:
		if err := s.requireRead(ctx, owner, id); err != nil {
			return err
		}
		if favorite {
			return s.favs.AddFolder(ctx, s.db, owner, id)
		}
		return s.favs.RemoveFolder(ctx, s.db, owner, id)
	case FavoriteFile:
		file, err := s.files.Get(ctx, s.db, id)
		if err != nil {
			return translate(err)
		}
		if err := s.requireRead(ctx, owner, file.FolderID); err != nil {
			return err
		}
		if favorite {
			return s.favs.AddFile(ctx, s.db, owner, id)
		}
		return s.favs.RemoveFile(ctx, s.db, owner, id)
	default:
		return fmt.Errorf("%w: a favourite is a folder or a file", ErrInvalid)
	}
}

// CraftOpenToken makes one file readable by a craft web app that cannot use
// the SPA's bearer token (SolidCraft fetches ?open=<url> itself). The token is
// a capability: anyone holding it can read that file until it expires.
func (s *Service) CraftOpenToken(ctx context.Context, owner string, fileID int64) (string, error) {
	file, err := s.files.Get(ctx, s.db, fileID)
	if err != nil {
		return "", translate(err)
	}
	if err := s.requireRead(ctx, owner, file.FolderID); err != nil {
		return "", err
	}
	token, err := newToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	s.mu.Lock()
	for key, grant := range s.openGrants {
		if now.After(grant.expires) {
			delete(s.openGrants, key)
		}
	}
	s.openGrants[token] = openGrant{owner: owner, fileID: fileID, expires: now.Add(craftOpenTTL)}
	s.mu.Unlock()
	return token, nil
}

// CraftOpenData resolves a craft open token and returns the file's bytes.
func (s *Service) CraftOpenData(ctx context.Context, token string) (store.DriveFile, []byte, error) {
	s.mu.Lock()
	grant, ok := s.openGrants[token]
	s.mu.Unlock()
	if !ok || time.Now().After(grant.expires) {
		return store.DriveFile{}, nil, ErrNotFound
	}
	file, err := s.files.Get(ctx, s.db, grant.fileID)
	if err != nil {
		return store.DriveFile{}, nil, translate(err)
	}
	data, err := s.blobBytes(file)
	if err != nil {
		return store.DriveFile{}, nil, err
	}
	return file, data, nil
}

// ZipNameLink validates a folder archive through a public link and returns
// the file name to suggest.
func (s *Service) ZipNameLink(ctx context.Context, token string, folderID int64) (string, error) {
	_, root, err := s.LinkScope(ctx, token)
	if err != nil {
		return "", err
	}
	if !s.folderIn(ctx, root.ID, folderID) {
		return "", ErrNotFound
	}
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return "", translate(err)
	}
	return cleanName(folder.Name) + ".zip", nil
}

// WriteZipLink streams a folder tree named by a public link.
func (s *Service) WriteZipLink(ctx context.Context, token string, folderID int64, w io.Writer) error {
	_, root, err := s.LinkScope(ctx, token)
	if err != nil {
		return err
	}
	if !s.folderIn(ctx, root.ID, folderID) {
		return ErrNotFound
	}
	var total int64
	if err := s.zipFolder(ctx, folderID, &total); err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	if err := s.writeZipFolderLink(ctx, folderID, "", zw); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}

// writeZipFolderLink is writeZipFolder without an authenticated owner: the
// link's scope was checked by the caller.
func (s *Service) writeZipFolderLink(ctx context.Context, folderID int64, prefix string, zw *zip.Writer) error {
	folders, files, err := s.List(ctx, folderID, false)
	if err != nil {
		return err
	}
	for _, f := range files {
		file, err := s.files.Get(ctx, s.db, f.ID)
		if err != nil {
			return translate(err)
		}
		data, err := s.blobBytes(file)
		if err != nil {
			return err
		}
		entry, err := zw.CreateHeader(&zip.FileHeader{Name: prefix + file.Name, Method: zip.Store, Modified: file.UpdatedAt})
		if err != nil {
			return err
		}
		if _, err := entry.Write(data); err != nil {
			return err
		}
	}
	for _, f := range folders {
		if _, err := zw.CreateHeader(&zip.FileHeader{Name: prefix + f.Name + "/", Method: zip.Store, Modified: f.UpdatedAt}); err != nil {
			return err
		}
		if err := s.writeZipFolderLink(ctx, f.ID, prefix+f.Name+"/", zw); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) blobBytes(file store.DriveFile) ([]byte, error) {
	if s.blobs == nil {
		return nil, errors.New("files: no blob store is configured")
	}
	digest, err := digestFromBytes(file.BlobSHA256)
	if err != nil {
		return nil, err
	}
	data, err := s.blobs.Get(digest)
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("files: reading the file: %w", err)
	}
	return data, nil
}

// ZipName validates a folder archive and returns the file name to suggest.
func (s *Service) ZipName(ctx context.Context, owner string, folderID int64) (string, error) {
	if err := s.requireRead(ctx, owner, folderID); err != nil {
		return "", err
	}
	folder, err := s.folders.Get(ctx, s.db, folderID)
	if err != nil {
		return "", translate(err)
	}
	return cleanName(folder.Name) + ".zip", nil
}

// WriteZip streams a folder and its descendants as one ZIP archive. It writes
// each file's bytes into the archive as it goes, so memory stays flat however
// many files the tree holds; the caller's handler goroutine does the work and
// no server-wide lock is taken.
func (s *Service) WriteZip(ctx context.Context, owner string, folderID int64, w io.Writer) error {
	if err := s.requireRead(ctx, owner, folderID); err != nil {
		return err
	}
	var total int64
	if err := s.zipFolder(ctx, folderID, &total); err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	if err := s.writeZipFolder(ctx, owner, folderID, "", zw); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}

// zipFolder sums the tree's bytes without writing anything, so the handler can
// refuse an oversized archive before it starts streaming.
func (s *Service) zipFolder(ctx context.Context, folderID int64, total *int64) error {
	folders, files, err := s.List(ctx, folderID, false)
	if err != nil {
		return err
	}
	for _, f := range files {
		*total += f.Size
		if *total > maxZipBytes {
			return ErrZipTooLarge
		}
	}
	for _, f := range folders {
		if err := s.zipFolder(ctx, f.ID, total); err != nil {
			return err
		}
	}
	return nil
}

// writeZipFolder streams one folder and its descendants into zw.
func (s *Service) writeZipFolder(ctx context.Context, owner string, folderID int64, prefix string, zw *zip.Writer) error {
	folders, files, err := s.List(ctx, folderID, false)
	if err != nil {
		return err
	}
	for _, f := range files {
		file, data, err := s.Get(ctx, owner, f.ID)
		if err != nil {
			return err
		}
		header := &zip.FileHeader{Name: prefix + file.Name, Method: zip.Store, Modified: file.UpdatedAt}
		entry, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := entry.Write(data); err != nil {
			return err
		}
	}
	for _, f := range folders {
		header := &zip.FileHeader{Name: prefix + f.Name + "/", Method: zip.Store, Modified: f.UpdatedAt}
		if _, err := zw.CreateHeader(header); err != nil {
			return err
		}
		if err := s.writeZipFolder(ctx, owner, f.ID, prefix+f.Name+"/", zw); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

const maxNameRunes = 255

func cleanName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	if name == "." || name == "/" {
		return ""
	}
	if len([]rune(name)) > maxNameRunes {
		name = string([]rune(name)[:maxNameRunes])
	}
	return name
}

func translate(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if errors.Is(err, store.ErrConflict) {
		return ErrConflict
	}
	return err
}

func digestFromBytes(b []byte) (blobstore.Digest, error) {
	var d blobstore.Digest
	if len(b) != len(d) {
		return d, errors.New("files: the stored digest has the wrong length")
	}
	copy(d[:], b)
	return d, nil
}

func newToken() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("files: generating a link token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}
