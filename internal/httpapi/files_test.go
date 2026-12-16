package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/httpapi"
)

func uploadDrive(t *testing.T, srv *httpapi.Server, folderID int64, name, content string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, content)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/files/folders/"+itoa(folderID)+"/files", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	var out map[string]any
	if rr.Body.Len() > 0 {
		_ = json.NewDecoder(rr.Body).Decode(&out)
	}
	return rr.Code, out
}

func rawRequest(t *testing.T, srv *httpapi.Server, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

// The drive API moves a file through upload, download, share, public link and
// the shared quota, with read shares unable to write.
func TestDriveHTTPFlow(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")
	carol := mailUser(t, srv, db, "carol@example.com")

	code, body := do(t, srv, http.MethodGet, "/api/v1/files/", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("drive home = %d %v, want 200", code, body)
	}
	rootView := body["folder"].(map[string]any)
	rootID := int64(num(rootView, "id"))
	if str(rootView, "name") != "My files" {
		t.Errorf("root name = %q", str(rootView, "name"))
	}

	code, body = do(t, srv, http.MethodPost, "/api/v1/files/folders",
		map[string]any{"parent_id": rootID, "name": "Reports"}, alice)
	if code != http.StatusCreated {
		t.Fatalf("create folder = %d %v, want 201", code, body)
	}
	folderID := int64(num(body, "id"))

	code, uploaded := uploadDrive(t, srv, folderID, "q1.txt", "first quarter", alice)
	if code != http.StatusCreated {
		t.Fatalf("upload = %d %v, want 201", code, uploaded)
	}
	fileID := int64(num(uploaded, "id"))
	if uploaded["mime"] == "" || num(uploaded, "size") != int64(len("first quarter")) {
		t.Errorf("uploaded file = %v", uploaded)
	}

	rr := rawRequest(t, srv, "/api/v1/files/files/"+itoa(fileID)+"/download", alice)
	if rr.Code != http.StatusOK || rr.Body.String() != "first quarter" {
		t.Fatalf("download = %d %q", rr.Code, rr.Body.String())
	}

	// Craft apps without a host bridge fetch a short-lived capability URL,
	// which must work without the SPA's bearer token.
	code, availability := do(t, srv, http.MethodGet,
		"/api/v1/files/craft/wordcraft/available", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("craft availability = %d %v", code, availability)
	}
	if _, ok := availability["available"]; !ok {
		t.Fatalf("craft availability = %v, want an available flag", availability)
	}
	code, craftLink := do(t, srv, http.MethodPost,
		"/api/v1/files/files/"+itoa(fileID)+"/craft-link", nil, alice)
	if code != http.StatusCreated || !strings.HasPrefix(str(craftLink, "url"), "/api/v1/craft/open/") {
		t.Fatalf("craft link = %d %v", code, craftLink)
	}
	rr = rawRequest(t, srv, str(craftLink, "url"), nil)
	if rr.Code != http.StatusOK || rr.Body.String() != "first quarter" {
		t.Fatalf("craft open = %d %q", rr.Code, rr.Body.String())
	}

	// Files count against the mailbox quota, the same counter mail reads.
	var used int64
	if err := db.Get(&used, `SELECT used_bytes FROM quota_usage WHERE owner = 'alice@example.com'`); err != nil {
		t.Fatal(err)
	}
	if used != int64(len("first quarter")) {
		t.Errorf("quota used = %d, want %d", used, len("first quarter"))
	}

	code, body = do(t, srv, http.MethodPost,
		"/api/v1/files/folders/"+itoa(folderID)+"/shares",
		map[string]any{"subject_kind": "user", "subject_address": "bob@example.com", "level": "read"}, alice)
	if code != http.StatusCreated {
		t.Fatalf("share = %d %v, want 201", code, body)
	}
	code, body = do(t, srv, http.MethodGet,
		"/api/v1/files/folders/"+itoa(folderID), nil, bob)
	if code != http.StatusOK || str(body, "level") != "read" {
		t.Fatalf("share holder view = %d %v, want read", code, body)
	}
	if code, body := uploadDrive(t, srv, folderID, "x.txt", "x", bob); code != http.StatusForbidden {
		t.Fatalf("read-share upload = %d %v, want 403", code, body)
	}

	// The recipient's home carries the tree shared with them, and a favourite
	// is per account: bob stars the folder and the file, alice does not.
	code, body = do(t, srv, http.MethodGet, "/api/v1/files/", nil, bob)
	if code != http.StatusOK {
		t.Fatalf("bob home = %d %v", code, body)
	}
	shared, _ := body["shared"].([]any)
	if len(shared) != 1 || str(shared[0].(map[string]any), "name") != "Reports" {
		t.Fatalf("bob shared = %v, want Reports", body["shared"])
	}
	if level := str(shared[0].(map[string]any), "level"); level != "read" {
		t.Errorf("shared level = %q, want read", level)
	}
	if code, _ := do(t, srv, http.MethodPut,
		"/api/v1/files/folders/"+itoa(folderID)+"/favorite", nil, bob); code != http.StatusNoContent {
		t.Fatalf("star folder = %d", code)
	}
	if code, _ := do(t, srv, http.MethodPut,
		"/api/v1/files/files/"+itoa(fileID)+"/favorite", nil, bob); code != http.StatusNoContent {
		t.Fatalf("star file = %d", code)
	}
	code, body = do(t, srv, http.MethodGet, "/api/v1/files/folders/"+itoa(folderID), nil, bob)
	if code != http.StatusOK {
		t.Fatalf("browse after star = %d %v", code, body)
	}
	if folders, _ := body["favorite_folders"].([]any); len(folders) != 1 {
		t.Errorf("favourite folders = %v, want the shared tree", body["favorite_folders"])
	}
	files, _ := body["files"].([]any)
	if len(files) != 1 || !files[0].(map[string]any)["favorite"].(bool) {
		t.Errorf("files = %v, want q1.txt starred", files)
	}
	if code, body := do(t, srv, http.MethodGet, "/api/v1/files/", nil, alice); code != http.StatusOK ||
		len(body["favorite_folders"].([]any)) != 0 {
		t.Errorf("alice favourites = %d %v, want none", code, body["favorite_folders"])
	}
	if code, _ := do(t, srv, http.MethodDelete,
		"/api/v1/files/folders/"+itoa(folderID)+"/favorite", nil, bob); code != http.StatusNoContent {
		t.Fatalf("unstar folder = %d", code)
	}
	code, body = do(t, srv, http.MethodGet, "/api/v1/files/", nil, bob)
	if code != http.StatusOK || len(body["favorite_folders"].([]any)) != 0 {
		t.Fatalf("unstarred folders = %d %v", code, body["favorite_folders"])
	}
	if code, _ := do(t, srv, http.MethodGet,
		"/api/v1/files/folders/"+itoa(folderID), nil, carol); code != http.StatusForbidden {
		t.Fatalf("stranger browse = %d, want 403", code)
	}

	// Drive-wide search finds the file by name.
	code, body = do(t, srv, http.MethodGet, "/api/v1/files/search?q=q1", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("search = %d %v", code, body)
	}
	if items, _ := body["files"].([]any); len(items) != 1 {
		t.Errorf("search files = %v, want q1.txt", body["files"])
	}

	// A folder archive streams as a ZIP.
	rr = rawRequest(t, srv, "/api/v1/files/folders/"+itoa(folderID)+"/zip", alice)
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Body.String(), "PK\x03\x04") {
		t.Fatalf("folder zip = %d %q", rr.Code, rr.Body.String()[:4])
	}
	if cd := rr.Header().Get("Content-Disposition"); !strings.Contains(cd, ".zip") {
		t.Errorf("zip disposition = %q", cd)
	}

	// A public link works without a session, and its HTML page lists the file.
	code, body = do(t, srv, http.MethodPost,
		"/api/v1/files/folders/"+itoa(folderID)+"/link", map[string]any{}, alice)
	if code != http.StatusCreated {
		t.Fatalf("create link = %d %v, want 201", code, body)
	}
	link := str(body, "url")
	token := strings.TrimPrefix(link, "/share/")
	if token == "" || token == link {
		t.Fatalf("link url = %q", link)
	}
	code, public := do(t, srv, http.MethodGet, "/api/v1/public/files/"+token, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("public browse = %d %v", code, public)
	}
	if len(public["files"].([]any)) != 1 {
		t.Errorf("public files = %v", public["files"])
	}
	rr = rawRequest(t, srv, link, nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "q1.txt") {
		t.Fatalf("share page = %d %q", rr.Code, rr.Body.String())
	}
	rr = rawRequest(t, srv, "/api/v1/public/files/"+token+"/files/"+itoa(fileID), nil)
	if rr.Code != http.StatusOK || rr.Body.String() != "first quarter" {
		t.Fatalf("public download = %d %q", rr.Code, rr.Body.String())
	}
	rr = rawRequest(t, srv, "/api/v1/public/files/"+token+"/folders/"+itoa(folderID)+"/zip", nil)
	if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Body.String(), "PK\x03\x04") {
		t.Fatalf("public zip = %d", rr.Code)
	}
}
