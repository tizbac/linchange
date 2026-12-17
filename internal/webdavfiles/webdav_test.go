package webdavfiles_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/config"
	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/auth/password"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
	"github.com/linchange/linchange/internal/webdavfiles"
)

const webdavPassword = "correct horse battery staple"

func setup(t *testing.T) (*httptest.Server, *sqlx.DB) {
	t.Helper()
	db := testdb.Migrated(t)
	ctx := context.Background()
	if err := store.NewUsers().Create(ctx, db, store.CreateUserRequest{
		Address: "alice@example.com", Source: policy.SourceLocal, DisplayName: "Alice",
	}); err != nil {
		t.Fatalf("seeding user: %v", err)
	}
	hash, err := password.Hash(webdavPassword, config.Argon2Params{
		MemoryKib: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.NewCredentials().Set(ctx, db, "alice@example.com", hash); err != nil {
		t.Fatal(err)
	}
	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := files.New(files.Options{DB: db, Blobs: blobs})
	if err != nil {
		t.Fatal(err)
	}
	srv := webdavfiles.NewServer("/webdav", svc, mailauth.New(db, nil, nil))
	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	return httpSrv, db
}

func dav(t *testing.T, srv *httptest.Server, method, path, body string, auth bool) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if auth {
		req.SetBasicAuth("alice@example.com", webdavPassword)
	}
	if method == "PROPFIND" {
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
		req.Header.Set("Depth", "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestWebDAVDrive(t *testing.T) {
	srv, db := setup(t)

	if code, _ := dav(t, srv, "OPTIONS", "/webdav/", "", false); code != http.StatusOK {
		t.Fatalf("OPTIONS = %d, want 200", code)
	}
	// Mobile clients use HEAD on the drive root as an existence check.
	if code, _ := dav(t, srv, "HEAD", "/webdav/", "", true); code != http.StatusOK {
		t.Fatalf("HEAD root = %d, want 200", code)
	}
	if code, _ := dav(t, srv, "PROPFIND", "/webdav/", "", false); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PROPFIND = %d, want 401", code)
	}
	code, body := dav(t, srv, "PROPFIND", "/webdav/", "", true)
	if code != http.StatusMultiStatus {
		t.Fatalf("PROPFIND root = %d (%s), want 207", code, body)
	}

	code, _ = dav(t, srv, "MKCOL", "/webdav/notes/", "", true)
	if code != http.StatusCreated {
		t.Fatalf("MKCOL = %d, want 201", code)
	}
	code, _ = dav(t, srv, "PUT", "/webdav/notes/plan.txt", "hello webdav", true)
	if code != http.StatusCreated && code != http.StatusNoContent {
		t.Fatalf("PUT = %d, want 201/204", code)
	}
	code, got := dav(t, srv, "GET", "/webdav/notes/plan.txt", "", true)
	if code != http.StatusOK || got != "hello webdav" {
		t.Fatalf("GET = %d %q", code, got)
	}
	// Empty files are legal: a zero-byte placeholder (the kind a sync client
	// carries, e.g. devices.idx) must upload and download like any other file
	// instead of being refused.
	code, _ = dav(t, srv, "PUT", "/webdav/notes/empty.idx", "", true)
	if code != http.StatusCreated && code != http.StatusNoContent {
		t.Fatalf("PUT empty = %d, want 201/204", code)
	}
	code, got = dav(t, srv, "GET", "/webdav/notes/empty.idx", "", true)
	if code != http.StatusOK || got != "" {
		t.Fatalf("GET empty = %d %q, want 200 and no body", code, got)
	}
	code, listing := dav(t, srv, "PROPFIND", "/webdav/notes/", "", true)
	if code != http.StatusMultiStatus || !strings.Contains(listing, "plan.txt") {
		t.Fatalf("PROPFIND folder = %d, listing %q", code, listing)
	}
	// Hrefs must start at the DAV mount; the desktop client drops any href
	// that does not begin with "/webdav/".
	if !strings.Contains(listing, `<href>/webdav/notes/`) {
		t.Errorf("hrefs do not start at /webdav/: %s", listing)
	}

	// The upload moved the shared quota counter.
	var used int64
	if err := db.Get(&used, `SELECT used_bytes FROM quota_usage WHERE owner = 'alice@example.com'`); err != nil {
		t.Fatal(err)
	}
	if used != int64(len("hello webdav")) {
		t.Errorf("quota used = %d, want %d", used, len("hello webdav"))
	}

	// A move by WebDAV keeps the bytes and the quota in place.
	req, _ := http.NewRequest("MOVE", srv.URL+"/webdav/notes/plan.txt", nil)
	req.SetBasicAuth("alice@example.com", webdavPassword)
	req.Header.Set("Destination", "/webdav/notes/final.txt")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("MOVE = %d", resp.StatusCode)
	}
	if code, got := dav(t, srv, "GET", "/webdav/notes/final.txt", "", true); code != http.StatusOK || got != "hello webdav" {
		t.Fatalf("GET moved file = %d %q", code, got)
	}
}
