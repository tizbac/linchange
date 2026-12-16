package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/httpapi"
)

// getRaw issues a request against the router and returns the recorder, for
// routes that answer with a file rather than JSON.
func getRaw(t *testing.T, srv *httpapi.Server, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

// The whole address book downloads as one vCard file, for any book the caller
// can read, and the administration API can export an organization's book.
func TestAddressBookVCardExport(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")

	code, body := do(t, srv, http.MethodGet, "/api/v1/address-books/", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("listing books = %d %v, want 200", code, body)
	}
	books, _ := body["books"].([]any)
	if len(books) == 0 {
		t.Fatal("alice has no personal book")
	}
	book := books[0].(map[string]any)
	bookID := int64(num(book, "id"))

	for _, in := range []map[string]any{
		{"displayName": "Bob Work", "emails": []map[string]string{{"value": "bob@example.com"}}},
		{"displayName": "Carol Supplier", "emails": []map[string]string{{"value": "carol@outside.example"}}},
	} {
		code, body = do(t, srv, http.MethodPost,
			"/api/v1/address-books/"+itoa(bookID)+"/contacts", in, alice)
		if code != http.StatusCreated {
			t.Fatalf("creating card = %d %v, want 201", code, body)
		}
	}

	rr := getRaw(t, srv, "/api/v1/address-books/"+itoa(bookID)+"/export", alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("export = %d %s, want 200", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/vcard") {
		t.Errorf("content type = %q, want text/vcard", ct)
	}
	if cd := rr.Header().Get("Content-Disposition"); !strings.Contains(cd, ".vcf") {
		t.Errorf("content disposition = %q, want a .vcf attachment", cd)
	}
	data := rr.Body.String()
	if got := strings.Count(data, "BEGIN:VCARD"); got != 2 {
		t.Errorf("export holds %d cards, want 2:\n%s", got, data)
	}
	if !strings.HasSuffix(strings.TrimSpace(data), "END:VCARD") {
		t.Error("the export does not end cleanly after the last card")
	}

	// Somebody with no access to the book cannot export it.
	if rr := getRaw(t, srv, "/api/v1/address-books/"+itoa(bookID)+"/export", bob); rr.Code != http.StatusForbidden {
		t.Errorf("stranger export = %d, want 403", rr.Code)
	}

	// An organization book exports through the administration route.
	code, body = do(t, srv, http.MethodPost, "/api/v1/admin/workgroups", map[string]any{
		"name": "Acme", "domain": "example.com", "display_name": "Acme",
	}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating workgroup = %d %v, want 201", code, body)
	}
	wgID := int64(num(body, "id"))
	code, body = do(t, srv, http.MethodPost,
		"/api/v1/admin/workgroups/"+itoa(wgID)+"/address-books", map[string]any{
			"name": "Suppliers",
		}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating workgroup book = %d %v, want 201", code, body)
	}
	bookID2 := int64(num(body, "id"))

	rr = getRaw(t, srv, "/api/v1/admin/workgroups/"+itoa(wgID)+"/address-books/"+itoa(bookID2)+"/export", admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("workgroup export = %d %s, want 200", rr.Code, rr.Body.String())
	}
	// An ordinary user is not an administrator and cannot reach that route.
	if rr := getRaw(t, srv, "/api/v1/admin/workgroups/"+itoa(wgID)+"/address-books/"+itoa(bookID2)+"/export", alice); rr.Code != http.StatusForbidden {
		t.Errorf("non-admin workgroup export = %d, want 403", rr.Code)
	}
}


