package files_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
)

func seedUser(t *testing.T, db *sqlx.DB, address string) {
	t.Helper()
	if err := store.NewUsers().Create(context.Background(), db, store.CreateUserRequest{
		Address: address, Source: policy.SourceLocal, DisplayName: address,
	}); err != nil {
		t.Fatalf("seeding %s: %v", address, err)
	}
}

func newService(t *testing.T, db *sqlx.DB, maxUpload int64) *files.Service {
	t.Helper()
	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("blob store: %v", err)
	}
	svc, err := files.New(files.Options{DB: db, Blobs: blobs, MaxUploadBytes: maxUpload})
	if err != nil {
		t.Fatalf("files service: %v", err)
	}
	return svc
}

func ptrInt64(v int64) *int64 { return &v }

func TestDriveRootIsMadeOnce(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()

	first, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("Root: %v", err)
	}
	if first.ID == 0 || first.ParentID != nil || first.Owner != "alice@example.com" {
		t.Fatalf("root = %+v", first)
	}
	again, err := svc.Root(ctx, "alice@example.com")
	if err != nil || again.ID != first.ID {
		t.Fatalf("second Root = %+v, %v", again, err)
	}
}

// Files share the mailbox quota with mail: an upload moves the same
// quota_usage counter the mail path reads, and the trash keeps the bytes until
// the item is permanently removed.
func TestDriveSharesMailboxQuota(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	limit := int64(2 << 20)
	if err := store.NewUsers().SetQuota(ctx, db, "alice@example.com", ptrInt64(limit)); err != nil {
		t.Fatalf("setting quota: %v", err)
	}
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	first := bytesOf(1 << 20)
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "first.bin", "", first)
	if err != nil {
		t.Fatalf("first upload: %v", err)
	}
	usage, err := store.NewQuotas().Get(ctx, db, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if usage.UsedBytes != int64(len(first)) {
		t.Errorf("quota usage = %d, want %d", usage.UsedBytes, len(first))
	}

	// Another 1.5 MiB would cross the 2 MiB shared quota.
	if _, err := svc.Upload(ctx, "alice@example.com", root.ID, "second.bin", "",
		bytesOf(3<<19)); !errors.Is(err, files.ErrQuota) {
		t.Errorf("upload over quota = %v, want ErrQuota", err)
	}
	if err := svc.Delete(ctx, "alice@example.com", file.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	usage, err = store.NewQuotas().Get(ctx, db, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if usage.UsedBytes != int64(len(first)) {
		t.Errorf("quota after trashing = %d, want %d (bytes stay in the trash)", usage.UsedBytes, len(first))
	}
	if err := svc.PurgeFile(ctx, "alice@example.com", file.ID); err != nil {
		t.Fatalf("PurgeFile: %v", err)
	}
	usage, err = store.NewQuotas().Get(ctx, db, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if usage.UsedBytes != 0 {
		t.Errorf("quota after purge = %d, want 0", usage.UsedBytes)
	}
}

func TestDriveSharesAndPublicLink(t *testing.T) {
	db := testdb.Migrated(t)
	for _, address := range []string{"alice@example.com", "bob@example.com", "carol@example.com"} {
		seedUser(t, db, address)
	}
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := svc.CreateFolder(ctx, "alice@example.com", root.ID, "Reports")
	if err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", folder.ID, "q1.txt", "text/plain",
		[]byte("first quarter"))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}

	// A read share lets bob browse and download but not write.
	if _, err := svc.ShareUser(ctx, "alice@example.com", folder.ID, "bob@example.com", store.DriveShareRead); err != nil {
		t.Fatalf("read share: %v", err)
	}
	browsed, err := svc.Browse(ctx, "bob@example.com", folder.ID)
	if err != nil {
		t.Fatalf("bob browsing = %v", err)
	}
	if browsed.Level != store.DriveShareRead || len(browsed.Files) != 1 {
		t.Errorf("bob's view = %+v", browsed)
	}
	if _, err := svc.Upload(ctx, "bob@example.com", folder.ID, "x.txt", "", []byte("x")); !errors.Is(err, files.ErrDenied) {
		t.Errorf("read share write = %v, want ErrDenied", err)
	}
	// Carol has no grant at all.
	if _, err := svc.Browse(ctx, "carol@example.com", folder.ID); !errors.Is(err, files.ErrDenied) {
		t.Errorf("stranger browsing = %v, want ErrDenied", err)
	}

	// A write share lets bob add a file.
	if _, err := svc.ShareUser(ctx, "alice@example.com", folder.ID, "bob@example.com", store.DriveShareWrite); err != nil {
		t.Fatalf("write share: %v", err)
	}
	if _, err := svc.Upload(ctx, "bob@example.com", folder.ID, "bob.txt", "text/plain", []byte("bob")); err != nil {
		t.Fatalf("write-share upload: %v", err)
	}

	// A public link opens the folder and its file without a session.
	link, err := svc.ShareLink(ctx, "alice@example.com", folder.ID)
	if err != nil {
		t.Fatalf("ShareLink: %v", err)
	}
	public, err := svc.BrowseLink(ctx, link.Token, 0)
	if err != nil {
		t.Fatalf("BrowseLink: %v", err)
	}
	if public.Folder.ID != folder.ID || len(public.Files) != 2 {
		t.Fatalf("public view = %+v", public)
	}
	got, data, err := svc.DownloadLink(ctx, link.Token, file.ID)
	if err != nil {
		t.Fatalf("DownloadLink: %v", err)
	}
	if got.Name != "q1.txt" || string(data) != "first quarter" {
		t.Errorf("public download = %q/%q", got.Name, data)
	}
	if _, _, err := svc.DownloadLink(ctx, link.Token, 999999); !errors.Is(err, files.ErrNotFound) {
		t.Errorf("missing public file = %v, want ErrNotFound", err)
	}
}

func TestDriveUploadRenameDeleteAndNestedAccess(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	seedUser(t, db, "bob@example.com")
	svc := newService(t, db, 16)
	ctx := context.Background()
	root, _ := svc.Root(ctx, "alice@example.com")
	folder, err := svc.CreateFolder(ctx, "alice@example.com", root.ID, "Project")
	if err != nil {
		t.Fatal(err)
	}
	nested, err := svc.CreateFolder(ctx, "alice@example.com", folder.ID, "Deep")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", nested.ID, "plan.md", "text/markdown",
		[]byte("# plan"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ShareUser(ctx, "alice@example.com", folder.ID, "bob@example.com", store.DriveShareRead); err != nil {
		t.Fatal(err)
	}
	// The share on the parent covers the nested folder and its file.
	if _, err := svc.Browse(ctx, "bob@example.com", nested.ID); err != nil {
		t.Fatalf("bob nested browse = %v", err)
	}
	if _, _, err := svc.Get(ctx, "bob@example.com", file.ID); err != nil {
		t.Fatalf("bob download through parent share = %v", err)
	}
	// Too large for the configured upload bound.
	if _, err := svc.Upload(ctx, "alice@example.com", root.ID, "big.bin", "", bytesOf(32)); !errors.Is(err, files.ErrInvalid) {
		t.Errorf("oversized upload = %v, want ErrInvalid", err)
	}
	if err := svc.Delete(ctx, "alice@example.com", file.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := svc.Get(ctx, "alice@example.com", file.ID); !errors.Is(err, files.ErrNotFound) {
		t.Errorf("deleted file read = %v, want ErrNotFound", err)
	}
}

func bytesOf(n int) []byte { return []byte(strings.Repeat("x", n)) }

// A tree somebody else shared appears in the recipient's panel, and favourites
// are per account: the same shared folder can be starred by the recipient
// without starring it for the owner.
func TestDriveSharedFoldersAndFavorites(t *testing.T) {
	db := testdb.Migrated(t)
	for _, address := range []string{"alice@example.com", "bob@example.com", "carol@example.com"} {
		seedUser(t, db, address)
	}
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := svc.CreateFolder(ctx, "alice@example.com", root.ID, "Reports")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", folder.ID, "q1.txt", "text/plain",
		[]byte("first quarter"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ShareUser(ctx, "alice@example.com", folder.ID, "bob@example.com",
		store.DriveShareRead); err != nil {
		t.Fatal(err)
	}

	shared, err := svc.SharedFolders(ctx, "bob@example.com")
	if err != nil {
		t.Fatalf("SharedFolders: %v", err)
	}
	if len(shared) != 1 || shared[0].Folder.ID != folder.ID ||
		shared[0].Folder.Owner != "alice@example.com" || shared[0].Level != store.DriveShareRead {
		t.Fatalf("bob's shared folders = %+v", shared)
	}
	own, err := svc.SharedFolders(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 0 {
		t.Errorf("own folders must not be listed as shared: %+v", own)
	}

	if err := svc.SetFavorite(ctx, "bob@example.com", files.FavoriteFolder, folder.ID, true); err != nil {
		t.Fatalf("starring the shared folder: %v", err)
	}
	if err := svc.SetFavorite(ctx, "bob@example.com", files.FavoriteFile, file.ID, true); err != nil {
		t.Fatalf("starring the shared file: %v", err)
	}
	favs, err := svc.Favorites(ctx, "bob@example.com")
	if err != nil {
		t.Fatalf("Favorites: %v", err)
	}
	if len(favs.Folders) != 1 || favs.Folders[0].ID != folder.ID || len(favs.Files) != 1 ||
		favs.Files[0].ID != file.ID {
		t.Fatalf("bob's favourites = %+v", favs)
	}
	aliceFavs, err := svc.Favorites(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(aliceFavs.Folders) != 0 || len(aliceFavs.Files) != 0 {
		t.Errorf("favourites must be per account, alice sees %+v", aliceFavs)
	}

	// A stranger cannot star a folder no grant reaches.
	if err := svc.SetFavorite(ctx, "carol@example.com", files.FavoriteFolder, folder.ID, true); !errors.Is(err, files.ErrDenied) {
		t.Errorf("stranger favourite = %v, want ErrDenied", err)
	}

	// Unstarring removes both rows.
	if err := svc.SetFavorite(ctx, "bob@example.com", files.FavoriteFolder, folder.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetFavorite(ctx, "bob@example.com", files.FavoriteFile, file.ID, false); err != nil {
		t.Fatal(err)
	}
	favs, err = svc.Favorites(ctx, "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(favs.Folders) != 0 || len(favs.Files) != 0 {
		t.Errorf("favourites after unstar = %+v", favs)
	}
}

func TestCraftAppForExtensions(t *testing.T) {
	db := testdb.Migrated(t)
	svc := newService(t, db, 0)
	// SolidCraft's own document extension is .sc; .scad belongs to SCADCraft and
	// .mthc to MathCraft.
	for name, app := range map[string]string{
		"notes.docx":      "wordcraft",
		"notes.txt":       "wordcraft",
		"notes.md":        "marktext",
		"notes.markdown":  "marktext",
		"sheet.xlsx":      "gridcraft",
		"plan.dxf":        "cadcraft",
		"model.sc":        "solidcraft",
		"model.scad":      "scadcraft",
		"notebook.mthc":   "mathcraft",
		"wiring.ecsch":    "electcraft",
		"paper.lyx":       "latexcraft",
		"model.fc":        "fieldcraft",
		"old.fieldcraft":  "fieldcraft",
		"job.camproj":     "camcraft",
		"drawing.vsdx":    "layoutcraft",
		"plan.vssx":       "layoutcraft",
		"old.drawing.vsd": "layoutcraft",
		"scene.blend":     "blender",
		"plan.dwg":        "cadcraft",
		"model.stl":       "solidcraft",
	} {
		got, _ := svc.CraftAppFor(name)
		if got != app {
			t.Errorf("CraftAppFor(%q) = %q, want %q", name, got, app)
		}
	}
}

func TestDriveTrashRestoreAndBrowse(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "draft.txt", "text/plain", bytesOf(64))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := svc.Delete(ctx, "alice@example.com", file.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	result, err := svc.Browse(ctx, "alice@example.com", root.ID)
	if err != nil {
		t.Fatalf("browse: %v", err)
	}
	for _, f := range result.Files {
		if f.ID == file.ID {
			t.Fatalf("trashed file still in browse: %+v", f)
		}
	}
	trash, err := svc.Trash(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("trash: %v", err)
	}
	if len(trash.Files) != 1 || trash.Files[0].ID != file.ID {
		t.Fatalf("trash files = %+v", trash.Files)
	}
	if trash.RetainDays <= 0 {
		t.Fatalf("retain days = %d", trash.RetainDays)
	}
	restored, err := svc.RestoreFile(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.ID != file.ID || restored.TrashedAt != nil {
		t.Fatalf("restored = %+v", restored)
	}
	result, err = svc.Browse(ctx, "alice@example.com", root.ID)
	if err != nil {
		t.Fatalf("browse after restore: %v", err)
	}
	found := false
	for _, f := range result.Files {
		if f.ID == file.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("restored file is not back in the folder")
	}
}

func TestDriveFolderTrashKeepsTreeAndPurgesQuota(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	folder, err := svc.CreateFolder(ctx, "alice@example.com", root.ID, "Archive")
	if err != nil {
		t.Fatalf("folder: %v", err)
	}
	if _, err := svc.Upload(ctx, "alice@example.com", folder.ID, "inside.bin", "", bytesOf(512)); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := svc.DeleteFolder(ctx, "alice@example.com", folder.ID); err != nil {
		t.Fatalf("delete folder: %v", err)
	}
	if _, err := svc.Browse(ctx, "alice@example.com", folder.ID); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("browse trashed folder = %v, want ErrNotFound", err)
	}
	restored, err := svc.RestoreFolder(ctx, "alice@example.com", folder.ID)
	if err != nil {
		t.Fatalf("restore folder: %v", err)
	}
	if restored.TrashedAt != nil {
		t.Fatalf("restored folder = %+v", restored)
	}
	result, err := svc.Browse(ctx, "alice@example.com", folder.ID)
	if err != nil {
		t.Fatalf("browse restored folder: %v", err)
	}
	if len(result.Files) != 1 {
		t.Fatalf("restored folder files = %+v", result.Files)
	}
	if err := svc.DeleteFolder(ctx, "alice@example.com", folder.ID); err != nil {
		t.Fatalf("delete folder again: %v", err)
	}
	if err := svc.PurgeFolder(ctx, "alice@example.com", folder.ID); err != nil {
		t.Fatalf("purge folder: %v", err)
	}
	usage, err := store.NewQuotas().Get(ctx, db, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if usage.UsedBytes != 0 {
		t.Errorf("quota after folder purge = %d, want 0", usage.UsedBytes)
	}
}

func TestDriveVersionsKeepAndRestore(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	first := bytesOf(300)
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "notes.txt", "text/plain", first)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if _, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(400), nil); err != nil {
		t.Fatalf("replace 1: %v", err)
	}
	// Move the first version outside the coalescing window so the second save
	// stacks its own version; this test is about keeping and restoring, not
	// about the burst behaviour covered by TestDriveVersionsCoalesce.
	if _, err := db.ExecContext(ctx, `
		UPDATE drive_file_versions SET created_at = now() - interval '1 hour'`); err != nil {
		t.Fatalf("backdating versions: %v", err)
	}
	if _, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(500), nil); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	current, versions, err := svc.Versions(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatalf("versions: %v", err)
	}
	if current.Size != 500 || len(versions) != 2 {
		t.Fatalf("current = %+v, versions = %d, want size 500 and 2 versions", current, len(versions))
	}
	oldest := versions[len(versions)-1]
	if _, data, err := svc.VersionData(ctx, "alice@example.com", file.ID, oldest.ID); err != nil || int64(len(data)) != 300 {
		t.Fatalf("oldest version = %d bytes, %v", len(data), err)
	}
	// Push the newest version outside the window so the restore's own save
	// stacks a version rather than coalescing into the newest one.
	if _, err := db.ExecContext(ctx, `
		UPDATE drive_file_versions SET created_at = now() - interval '1 hour'
		WHERE id = (SELECT max(id) FROM drive_file_versions WHERE file_id = $1)`, file.ID); err != nil {
		t.Fatalf("backdating newest version: %v", err)
	}
	restored, err := svc.RestoreVersion(ctx, "alice@example.com", file.ID, oldest.ID)
	if err != nil {
		t.Fatalf("restore version: %v", err)
	}
	if restored.Size != 300 {
		t.Fatalf("restored size = %d, want 300", restored.Size)
	}
	// A restore itself becomes a version, so the current bytes stay reachable.
	_, versions, err = svc.Versions(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 3 {
		t.Fatalf("versions after restore = %d, want 3", len(versions))
	}
}

func TestDriveVersionsPruneAboveMediumSize(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := files.New(files.Options{
		DB: db, Blobs: blobs,
		// Keep only 4 versions below 20 MiB, none above it.
		VersionSmallMaxBytes: 5 << 20, VersionSmallKeep: 32,
		VersionMediumMaxBytes: 20 << 20, VersionMediumKeep: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "big.bin", "", bytesOf(21<<20))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if _, err := svc.Replace(ctx, "alice@example.com", file.ID, "", bytesOf(21<<20), nil); err != nil {
		t.Fatalf("replace: %v", err)
	}
	_, versions, err := svc.Versions(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 0 {
		t.Fatalf("versions for a file above the medium threshold = %d, want 0", len(versions))
	}
}

func TestDriveBrowsePages(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 205; i++ {
		if _, err := svc.Upload(ctx, "alice@example.com", root.ID, fmt.Sprintf("f%03d.txt", i), "text/plain", bytesOf(8)); err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
	}
	first, err := svc.BrowsePage(ctx, "alice@example.com", root.ID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Files) != 200 || first.FilesTotal != 205 {
		t.Fatalf("first page = %d files, total %d", len(first.Files), first.FilesTotal)
	}
	second, err := svc.BrowsePage(ctx, "alice@example.com", root.ID, 200, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Files) != 5 || second.FilesTotal != 205 {
		t.Fatalf("second page = %d files, total %d", len(second.Files), second.FilesTotal)
	}
}

func TestDriveFileLinkAndMailAttachment(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "report.pdf", "application/pdf", bytesOf(128))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	link, err := svc.FileLink(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatalf("file link: %v", err)
	}
	again, err := svc.FileLink(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatalf("second file link: %v", err)
	}
	if again.Token != link.Token {
		t.Fatalf("link token changed: %q then %q", link.Token, again.Token)
	}
	got, data, err := svc.FileLinkData(ctx, link.Token)
	if err != nil || got.ID != file.ID || len(data) != 128 {
		t.Fatalf("file link data = %+v, %d bytes, %v", got, len(data), err)
	}
	mailFile, mailLink, err := svc.UploadMailAttachment(ctx, "alice@example.com", "report.pdf", "application/pdf", bytesOf(256))
	if err != nil {
		t.Fatalf("mail attachment: %v", err)
	}
	if mailFile.Name != "report.pdf" || mailLink.Token == "" {
		t.Fatalf("mail attachment = %+v link %+v", mailFile, mailLink)
	}
	if _, err := svc.Replace(ctx, "alice@example.com", mailFile.ID, "", bytesOf(100), nil); err != nil {
		t.Fatalf("replace mail attachment: %v", err)
	}
	if err := svc.Delete(ctx, "alice@example.com", mailFile.ID); err != nil {
		t.Fatalf("trash mail attachment: %v", err)
	}
	if _, _, err := svc.FileLinkData(ctx, mailLink.Token); err == nil {
		t.Fatal("file link after trash = nil error, want not found")
	}
}

func TestDriveCraftSettings(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	if raw, err := svc.CraftSettings(ctx, "alice@example.com", "wordcraft"); err != nil || raw != nil {
		t.Fatalf("empty craft settings = %q, %v", raw, err)
	}
	if err := svc.SetCraftSettings(ctx, "alice@example.com", "wordcraft", []byte(`{"theme":"dark","font":"16"}`)); err != nil {
		t.Fatalf("set craft settings: %v", err)
	}
	raw, err := svc.CraftSettings(ctx, "alice@example.com", "wordcraft")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"dark"`) == false {
		t.Fatalf("craft settings = %s", raw)
	}
	if err := svc.SetCraftSettings(ctx, "alice@example.com", "wordcraft", []byte(`[]`)); !errors.Is(err, files.ErrInvalid) {
		t.Fatalf("non-object settings = %v, want ErrInvalid", err)
	}
}

func TestDrivePurgeTrashRetention(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := files.New(files.Options{DB: db, Blobs: blobs, TrashRetainDays: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "old.bin", "", bytesOf(128))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := svc.Delete(ctx, "alice@example.com", file.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// The item is recent enough to stay: the purge must not remove it.
	if err := svc.PurgeTrash(ctx); err != nil {
		t.Fatalf("purge recent: %v", err)
	}
	if _, err := store.NewDriveFiles().Get(ctx, db, file.ID); err != nil {
		t.Fatalf("recent trash file was purged: %v", err)
	}
	// Move it past the one-day window and purge again.
	if _, err := db.ExecContext(ctx, `
		UPDATE drive_files SET trashed_at = now() - interval '2 days' WHERE id = $1`, file.ID); err != nil {
		t.Fatalf("backdating trash: %v", err)
	}
	if err := svc.PurgeTrash(ctx); err != nil {
		t.Fatalf("purge expired: %v", err)
	}
	if _, err := store.NewDriveFiles().Get(ctx, db, file.ID); err == nil {
		t.Fatal("expired trash file was not purged")
	}
	usage, err := store.NewQuotas().Get(ctx, db, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if usage.UsedBytes != 0 {
		t.Errorf("quota after purge = %d, want 0", usage.UsedBytes)
	}
}

func TestDriveVersionsCoalesce(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "edits.txt", "text/plain", bytesOf(10))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	// Two saves inside the ten-minute window collapse into one version.
	if _, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(20), nil); err != nil {
		t.Fatalf("replace 1: %v", err)
	}
	if _, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(30), nil); err != nil {
		t.Fatalf("replace 2: %v", err)
	}
	_, versions, err := svc.Versions(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 1 {
		t.Fatalf("versions after two coalesced saves = %d, want 1", len(versions))
	}
	// The single version holds the state before the latest save (20 bytes).
	if _, data, err := svc.VersionData(ctx, "alice@example.com", file.ID, versions[0].ID); err != nil || int64(len(data)) != 20 {
		t.Fatalf("coalesced version = %d bytes, %v", len(data), err)
	}
	// Push the version past the window; the next save stacks a new one.
	if _, err := db.ExecContext(ctx, `
		UPDATE drive_file_versions SET created_at = now() - interval '1 hour' WHERE id = $1`, versions[0].ID); err != nil {
		t.Fatalf("backdating version: %v", err)
	}
	if _, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(40), nil); err != nil {
		t.Fatalf("replace after window: %v", err)
	}
	_, versions, err = svc.Versions(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 {
		t.Fatalf("versions after window = %d, want 2", len(versions))
	}
}

// The revision check makes a save conditional on the file not having changed
// since the caller read it: the check happens inside the save transaction
// against the locked row, so a stale save is refused with ErrPrecondition and
// the stored answer survives, while a save that names the current revision —
// or none at all — goes through.
func TestDriveReplaceRevisionConflict(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := newService(t, db, 0)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	file, err := svc.Upload(ctx, "alice@example.com", root.ID, "notes.txt", "text/plain", bytesOf(100))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	base := append([]byte(nil), file.BlobSHA256...)

	// Somebody else saves first: the file moves to a new revision.
	second, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(200), base)
	if err != nil {
		t.Fatalf("first replace: %v", err)
	}

	// A save that started from the old revision is refused, and the stored
	// bytes are untouched — the other saver's answer stands. The refusal also
	// leaves the history alone: the transaction rolled back before any version
	// was written.
	_, versionsBefore, err := svc.Versions(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(300), base)
	if !errors.Is(err, files.ErrPrecondition) {
		t.Fatalf("stale replace = %v, want ErrPrecondition", err)
	}
	current, _, err := svc.Get(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Size != 200 {
		t.Errorf("size after refused save = %d, want 200", current.Size)
	}
	_, versionsAfter, err := svc.Versions(ctx, "alice@example.com", file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versionsAfter) != len(versionsBefore) {
		t.Errorf("refused save added a version: %d before, %d after", len(versionsBefore), len(versionsAfter))
	}

	// The same save against the revision that is actually stored goes through.
	third, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(300), second.BlobSHA256)
	if err != nil {
		t.Fatalf("current-revision replace: %v", err)
	}
	if third.Size != 300 {
		t.Errorf("size = %d, want 300", third.Size)
	}

	// An unconditional save (no revision named) still goes through: the old
	// last-writer-wins behaviour is preserved for callers that ask for nothing.
	fourth, err := svc.Replace(ctx, "alice@example.com", file.ID, "text/plain", bytesOf(400), nil)
	if err != nil {
		t.Fatalf("unconditional replace: %v", err)
	}
	if fourth.Size != 400 {
		t.Errorf("size = %d, want 400", fourth.Size)
	}
}
