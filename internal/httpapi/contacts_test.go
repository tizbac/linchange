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

// The composer's suggest endpoint answers with the books merged with the
// caller's own mail-history cache, and never with another account's cache:
// the cache is one account's correspondence, scoped by its owner column.
func TestContactSuggestEndpoint(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")

	seedCacheRow := func(owner, address, name string) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO address_cache (owner, address, display_name, sent_count, total_count, last_used_at)
			VALUES ($1, $2, $3, 4, 4, now())`, owner, address, name); err != nil {
			t.Fatalf("seeding cache: %v", err)
		}
	}
	seedCacheRow("alice@example.com", "carol@outside.example", "Carol Supplier")
	seedCacheRow("bob@example.com", "dave@onlybob.example", "Dave Onlybob")

	code, body := do(t, srv, http.MethodGet, "/api/v1/contacts/suggest?q=carol", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("suggest = %d %v, want 200", code, body)
	}
	suggestions, _ := body["suggestions"].([]any)
	if len(suggestions) != 1 {
		t.Fatalf("alice's suggestions = %+v, want exactly carol", suggestions)
	}
	first := suggestions[0].(map[string]any)
	if first["address"] != "carol@outside.example" {
		t.Errorf("address = %v, want carol", first["address"])
	}
	if source, _ := first["source"].(string); source != "mail" {
		t.Errorf("source = %v, want the mail cache", source)
	}

	// Alice never sees the cache row that belongs to bob, and bob never sees
	// alice's.
	if code, body = do(t, srv, http.MethodGet, "/api/v1/contacts/suggest?q=dave", nil, alice); code != http.StatusOK {
		t.Fatalf("suggest = %d %v, want 200", code, body)
	}
	if suggestions, _ := body["suggestions"].([]any); len(suggestions) != 0 {
		t.Errorf("alice's suggestions for dave = %+v, want nothing: that is bob's cache", suggestions)
	}
	if code, body = do(t, srv, http.MethodGet, "/api/v1/contacts/suggest?q=dave", nil, bob); code != http.StatusOK {
		t.Fatalf("suggest = %d %v, want 200", code, body)
	}
	if suggestions, _ := body["suggestions"].([]any); len(suggestions) != 1 {
		t.Errorf("bob's suggestions for dave = %+v, want his own cache row", suggestions)
	}

	// And nobody anonymous.
	if code, _ := do(t, srv, http.MethodGet, "/api/v1/contacts/suggest?q=carol", nil, nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous suggest = %d, want 401", code)
	}
}

// The lookup endpoint is what the composer's context menu asks before
// offering "add to contacts": the card an address already has, if the caller
// can read it, and an honest "unknown" when it has none.
func TestContactLookupEndpoint(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodGet, "/api/v1/address-books/", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("listing books = %d %v, want 200", code, body)
	}
	books, _ := body["books"].([]any)
	if len(books) == 0 {
		t.Fatal("alice has no personal book")
	}
	bookID := int64(num(books[0].(map[string]any), "id"))

	code, body = do(t, srv, http.MethodPost,
		"/api/v1/address-books/"+itoa(bookID)+"/contacts", map[string]any{
			"displayName": "Carol Supplier",
			"emails":      []map[string]string{{"value": "carol@outside.example"}},
		}, alice)
	if code != http.StatusCreated {
		t.Fatalf("creating card = %d %v, want 201", code, body)
	}

	code, body = do(t, srv, http.MethodGet,
		"/api/v1/contacts/lookup?address=CAROL@outside.example", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("lookup = %d %v, want 200", code, body)
	}
	if known, _ := body["known"].(bool); !known {
		t.Errorf("known = %v, want true for a card in alice's personal book", body["known"])
	}
	contact, _ := body["contact"].(map[string]any)
	if contact == nil {
		t.Fatalf("lookup returned no contact: %v", body)
	}
	if name, _ := contact["displayName"].(string); name != "Carol Supplier" {
		t.Errorf("displayName = %v, want the card's", contact["displayName"])
	}

	code, body = do(t, srv, http.MethodGet,
		"/api/v1/contacts/lookup?address=stranger@outside.example", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("lookup = %d %v, want 200", code, body)
	}
	if known, _ := body["known"].(bool); known {
		t.Error("a stranger is known, want false")
	}
	if _, ok := body["contact"]; ok {
		t.Errorf("lookup carries a contact for a stranger: %v", body)
	}

	if code, _ := do(t, srv, http.MethodGet,
		"/api/v1/contacts/lookup?address=carol@outside.example", nil, nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous lookup = %d, want 401", code)
	}
}
