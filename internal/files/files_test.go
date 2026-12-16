package files_test

import (
	"context"
	"errors"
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
// quota_usage counter the mail path reads, a delete releases it, and an upload
// over the limit is refused.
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
	if usage.UsedBytes != 0 {
		t.Errorf("quota after delete = %d, want 0", usage.UsedBytes)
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
	// SolidCraft's own document extension is .sc as well as its interchange
	// formats; the other apps keep their document extensions.
	for name, app := range map[string]string{
		"notes.docx": "wordcraft",
		"sheet.xlsx": "gridcraft",
		"plan.dxf":   "cadcraft",
		"model.sc":   "solidcraft",
		"model.scad": "solidcraft",
		"model.stl":  "solidcraft",
	} {
		got, _ := svc.CraftAppFor(name)
		if got != app {
			t.Errorf("CraftAppFor(%q) = %q, want %q", name, got, app)
		}
	}
}
