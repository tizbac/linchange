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

func setup(t *testing.T) (*httptest.Server, *sqlx.DB, *files.Service) {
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
	return httpSrv, db, svc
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
	srv, db, _ := setup(t)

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

// davReq issues a request with extra headers, the way a sync client sends a
// conditional PUT, and returns the status and the ETag the answer carries.
func davReq(t *testing.T, srv *httptest.Server, method, path, body string, headers map[string]string) (int, string, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("alice@example.com", webdavPassword)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), resp.Header.Get("ETag")
}

// The standard conditional PUT: a client that read the file's ETag sends it
// back as If-Match, and a write whose revision has gone stale is refused with
// 412 instead of overwriting the stored answer silently.
func TestWebDAVConditionalPut(t *testing.T) {
	srv, _, _ := setup(t)

	code, _, etag := davReq(t, srv, "PUT", "/webdav/plan.txt", "first", nil)
	if code != http.StatusCreated && code != http.StatusNoContent {
		t.Fatalf("PUT = %d", code)
	}
	if etag == "" {
		t.Fatal("the create carried no ETag")
	}

	// A write against the revision that is stored goes through.
	code, _, _ = davReq(t, srv, "PUT", "/webdav/plan.txt", "second",
		map[string]string{"If-Match": etag})
	if code != http.StatusNoContent && code != http.StatusCreated {
		t.Fatalf("conditional PUT = %d, want 204/201", code)
	}

	// The ETag moved: the old one is stale, and a write naming it is refused.
	code, _, _ = davReq(t, srv, "PUT", "/webdav/plan.txt", "third",
		map[string]string{"If-Match": etag})
	if code != http.StatusPreconditionFailed {
		t.Fatalf("stale conditional PUT = %d, want 412", code)
	}
	code, got, _ := davReq(t, srv, "GET", "/webdav/plan.txt", "", nil)
	if code != http.StatusOK || got != "second" {
		t.Fatalf("bytes after refused write = %d %q, want the stored answer", code, got)
	}

	// If-Match on a file that does not exist: there is no revision to match,
	// so the write is refused rather than creating one.
	code, _, _ = davReq(t, srv, "PUT", "/webdav/never.txt", "x",
		map[string]string{"If-Match": `"0000000000000000000000000000000000000000000000000000000000000000"`})
	if code != http.StatusPreconditionFailed {
		t.Fatalf("If-Match on missing file = %d, want 412", code)
	}

	// If-None-Match: * still means bare create, and an existing file is a 412.
	code, _, _ = davReq(t, srv, "PUT", "/webdav/plan.txt", "fourth",
		map[string]string{"If-None-Match": "*"})
	if code != http.StatusPreconditionFailed {
		t.Fatalf("If-None-Match:* on existing = %d, want 412", code)
	}
}

func TestWebDAVCraftFolderToken(t *testing.T) {
	srv, _, svc := setup(t)
	ctx := context.Background()
	root, err := svc.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	docs, err := svc.CreateFolder(ctx, "alice@example.com", root.ID, "docs")
	if err != nil {
		t.Fatal(err)
	}
	fig, err := svc.Upload(ctx, "alice@example.com", docs.ID, "figure.png", "image/png", []byte("PNGDATA"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(ctx, "alice@example.com", root.ID, "outside.txt", "text/plain", []byte("secret")); err != nil {
		t.Fatal(err)
	}
	token, err := svc.CraftWebDAVToken(ctx, "alice@example.com", fig.ID)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/webdav/figure.png", nil)
	req.Header.Set("X-Linchange-WebDAV-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(raw) != "PNGDATA" {
		t.Fatalf("token GET = %d %q", resp.StatusCode, raw)
	}
	// The capability is scoped to the document folder: a sibling of the folder is not reachable.
	req, _ = http.NewRequest("GET", srv.URL+"/webdav/outside.txt", nil)
	req.Header.Set("X-Linchange-WebDAV-Token", token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("token outside folder = %d, want 404", resp.StatusCode)
	}
	// It is read-only.
	req, _ = http.NewRequest("PUT", srv.URL+"/webdav/figure.png", strings.NewReader("changed"))
	req.Header.Set("X-Linchange-WebDAV-Token", token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("token PUT = %d, want 403", resp.StatusCode)
	}
	// A bad token is refused.
	req, _ = http.NewRequest("GET", srv.URL+"/webdav/figure.png?token=bad", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token GET = %d, want 401", resp.StatusCode)
	}
}
