package httpapi_test

import (
	"net/http"
	"strconv"
	"testing"
)

// The theme catalogue is administration, not a per-user preference. A normal
// mailbox user must not be able to list, upload or delete deployment-wide
// themes.
func TestThemeAdminRoutesRefuseNonAdmins(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	if code, body := do(t, srv, http.MethodGet, "/api/v1/admin/themes/", nil, admin); code != http.StatusOK {
		t.Fatalf("admin listing themes = %d %v, want 200", code, body)
	}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/admin/themes/", nil},
		{http.MethodPost, "/api/v1/admin/themes/", map[string]any{}},
		{http.MethodDelete, "/api/v1/admin/themes/some-uid", nil},
	} {
		code, body := do(t, srv, tc.method, tc.path, tc.body, alice)
		if code != http.StatusForbidden {
			t.Errorf("%s %s as a normal user = %d %v, want 403", tc.method, tc.path, code, body)
		}
	}
}

// Creating a book inside an organization is an administration action. A
// normal member must not be able to inject one into somebody else's org.
func TestWorkgroupAddressBookCreationRequiresAdmin(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups", map[string]any{
		"name":   "acme",
		"domain": "example.com",
	}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating a workgroup = %d %v", code, body)
	}
	id := num(body, "id")
	if id == 0 {
		t.Fatalf("workgroup response has no id: %v", body)
	}

	path := "/api/v1/admin/workgroups/" + strconv.FormatInt(id, 10) + "/address-books"
	if code, body := do(t, srv, http.MethodPost, path, map[string]any{"name": "Injected"}, alice); code != http.StatusForbidden {
		t.Fatalf("non-admin creating an organization book = %d %v, want 403", code, body)
	}
}

func TestMustChangePasswordBlocksMailAPI(t *testing.T) {
	db := testMigratedDB(t)
	seedUser(t, db, "alice@example.com", "local", true, true)
	setPassword(t, db, "alice@example.com", "correct horse battery staple")
	exec(t, db, `UPDATE users SET must_change_password = true WHERE address = 'alice@example.com'`)
	srv := newServer(t, db)
	headers := adminToken(t, srv, "alice@example.com")

	if code, body := do(t, srv, http.MethodGet, "/api/v1/mail/folders", nil, headers); code != http.StatusForbidden {
		t.Fatalf("mail folders with a forced password change = %d %v, want 403", code, body)
	}
	if code, body := do(t, srv, http.MethodGet, "/api/v1/auth/me", nil, headers); code != http.StatusOK {
		t.Fatalf("auth/me with a forced password change = %d %v, want 200", code, body)
	}
}

// A refresh token is single-use. The old one stops working as soon as the new
// pair is issued, which is what makes a stolen refresh token detectable.
func TestRefreshRotatesAndBurnsTheOldToken(t *testing.T) {
	db := testMigratedDB(t)
	seedUser(t, db, "alice@example.com", "local", true, true)
	setPassword(t, db, "alice@example.com", "correct horse battery staple")
	srv := newServer(t, db)

	code, body := do(t, srv, http.MethodPost, "/api/v1/auth/login",
		map[string]string{"login": "alice@example.com", "password": "correct horse battery staple"}, nil)
	if code != http.StatusOK {
		t.Fatalf("login failed: status %d", code)
	}
	old := str(body, "refresh_token")
	if old == "" {
		t.Fatal("login response did not issue a refresh token")
	}

	code, body = do(t, srv, http.MethodPost, "/api/v1/auth/refresh",
		map[string]string{"refresh_token": old}, nil)
	if code != http.StatusOK {
		t.Fatalf("first refresh failed: status %d", code)
	}
	rotated := str(body, "refresh_token")
	if rotated == "" {
		t.Fatal("first refresh response did not issue a refresh token")
	}
	if rotated == old {
		t.Fatal("first refresh did not rotate the refresh token")
	}

	// The rotated token works once more and rotates again.
	code, body = do(t, srv, http.MethodPost, "/api/v1/auth/refresh",
		map[string]string{"refresh_token": rotated}, nil)
	if code != http.StatusOK {
		t.Fatalf("second refresh failed: status %d", code)
	}
	// Reusing the burned token is treated as theft and revokes the session.
	code, _ = do(t, srv, http.MethodPost, "/api/v1/auth/refresh",
		map[string]string{"refresh_token": old}, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("reused refresh failed: status %d, want %d", code, http.StatusUnauthorized)
	}
}

// Removing a share must be scoped to the calendar or book in the path: owning
// one calendar or address book does not authorise deleting a share that
// happens to belong to somebody else's.
func TestUnshareIsScopedToTheCalendarOrBook(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")
	seedUser(t, db, "carol@example.com", "local", true, true)
	setPassword(t, db, "carol@example.com", "correct horse battery staple")

	// Calendars: bob shares his calendar with carol; alice tries to delete
	// that share through her own calendar's path.
	code, aliceCal := do(t, srv, http.MethodPost, "/api/v1/calendars", map[string]any{"name": "Alice"}, alice)
	if code != http.StatusCreated {
		t.Fatalf("alice creating a calendar = %d %v", code, aliceCal)
	}
	code, bobCal := do(t, srv, http.MethodPost, "/api/v1/calendars", map[string]any{"name": "Bob"}, bob)
	if code != http.StatusCreated {
		t.Fatalf("bob creating a calendar = %d %v", code, bobCal)
	}
	bobCalID := int64(bobCal["id"].(float64))
	aliceCalID := int64(aliceCal["id"].(float64))
	bobShares := "/api/v1/calendars/" + itoa(bobCalID) + "/shares"
	code, shared := do(t, srv, http.MethodPost, bobShares, map[string]any{
		"subject_kind": "user", "subject_address": "carol@example.com", "level": "read",
	}, bob)
	if code != http.StatusCreated {
		t.Fatalf("bob sharing his calendar = %d %v", code, shared)
	}
	shareID := int64(shared["id"].(float64))

	path := "/api/v1/calendars/" + itoa(aliceCalID) + "/shares/" + itoa(shareID)
	if code, body := do(t, srv, http.MethodDelete, path, nil, alice); code != http.StatusNotFound {
		t.Fatalf("deleting a foreign calendar share = %d %v, want 404", code, body)
	}
	code, listed := do(t, srv, http.MethodGet, bobShares, nil, bob)
	if code != http.StatusOK {
		t.Fatalf("listing bob's calendar shares = %d %v", code, listed)
	}
	if rows, _ := listed["shares"].([]any); len(rows) != 1 {
		t.Fatalf("bob's calendar share was deleted through alice's path: %v", listed)
	}

	// Address books: the same attempt against a personal book.
	code, aliceBook := do(t, srv, http.MethodPost, "/api/v1/address-books", map[string]any{"name": "Alice"}, alice)
	if code != http.StatusCreated {
		t.Fatalf("alice creating a book = %d %v", code, aliceBook)
	}
	code, bobBook := do(t, srv, http.MethodPost, "/api/v1/address-books", map[string]any{"name": "Bob"}, bob)
	if code != http.StatusCreated {
		t.Fatalf("bob creating a book = %d %v", code, bobBook)
	}
	aliceBookID := int64(aliceBook["id"].(float64))
	bobBookID := int64(bobBook["id"].(float64))
	bobBookShares := "/api/v1/address-books/" + itoa(bobBookID) + "/shares"
	code, bookShare := do(t, srv, http.MethodPost, bobBookShares, map[string]any{
		"subject_kind": "user", "subject_address": "carol@example.com", "level": "read",
	}, bob)
	if code != http.StatusCreated {
		t.Fatalf("bob sharing his book = %d %v", code, bookShare)
	}
	bookShareID := int64(bookShare["id"].(float64))

	path = "/api/v1/address-books/" + itoa(aliceBookID) + "/shares/" + itoa(bookShareID)
	if code, body := do(t, srv, http.MethodDelete, path, nil, alice); code != http.StatusNotFound {
		t.Fatalf("deleting a foreign address book share = %d %v, want 404", code, body)
	}
	code, listed = do(t, srv, http.MethodGet, bobBookShares, nil, bob)
	if code != http.StatusOK {
		t.Fatalf("listing bob's book shares = %d %v", code, listed)
	}
	if rows, _ := listed["shares"].([]any); len(rows) != 1 {
		t.Fatalf("bob's book share was deleted through alice's path: %v", listed)
	}
}

// An organization's address-book routes must only reach books that belong to
// that organization; a personal book cannot be shared through them.
func TestWorkgroupAddressBookRoutesRefusePersonalBooks(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Example", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the organization = %d %v", code, wg)
	}
	wgID := int64(wg["id"].(float64))

	code, book := do(t, srv, http.MethodPost, "/api/v1/address-books", map[string]any{"name": "Private"}, alice)
	if code != http.StatusCreated {
		t.Fatalf("alice creating a book = %d %v", code, book)
	}
	bookID := int64(book["id"].(float64))
	path := "/api/v1/admin/workgroups/" + itoa(wgID) + "/address-books/" + itoa(bookID) + "/shares"
	if code, body := do(t, srv, http.MethodPost, path, map[string]any{
		"subject_kind": "user", "subject_address": "alice@example.com", "level": "read",
	}, admin); code != http.StatusBadRequest {
		t.Fatalf("sharing a personal book through the organization = %d %v, want 400", code, body)
	}
	if code, body := do(t, srv, http.MethodGet, path, nil, admin); code != http.StatusBadRequest {
		t.Fatalf("listing a personal book through the organization = %d %v, want 400", code, body)
	}
}

// An address-book offer can only be answered by the person it names. Another
// user guessing the share id must not be able to record an answer or read the
// offer back through the response.
func TestAddressBookOfferCannotBeAnsweredByAStranger(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")
	seedUser(t, db, "carol@example.com", "local", true, true)
	setPassword(t, db, "carol@example.com", "correct horse battery staple")

	code, book := do(t, srv, http.MethodPost, "/api/v1/address-books", map[string]any{"name": "Team"}, alice)
	if code != http.StatusCreated {
		t.Fatalf("alice creating a book = %d %v", code, book)
	}
	bookID := int64(book["id"].(float64))
	shares := "/api/v1/address-books/" + itoa(bookID) + "/shares"
	code, shared := do(t, srv, http.MethodPost, shares, map[string]any{
		"subject_kind": "user", "subject_address": "carol@example.com", "level": "read",
	}, alice)
	if code != http.StatusCreated {
		t.Fatalf("alice sharing her book = %d %v", code, shared)
	}
	shareID := int64(shared["id"].(float64))

	path := "/api/v1/address-books/offers/" + itoa(shareID) + "/accept"
	if code, body := do(t, srv, http.MethodPost, path, nil, bob); code != http.StatusNotFound {
		t.Fatalf("a stranger accepting an offer = %d %v, want 404", code, body)
	}
	// The offer is still waiting for carol.
	carol := adminToken(t, srv, "carol@example.com")
	code, offers := do(t, srv, http.MethodGet, "/api/v1/address-books/offers", nil, carol)
	if code != http.StatusOK {
		t.Fatalf("carol reading offers = %d %v", code, offers)
	}
	if rows, _ := offers["offers"].([]any); len(rows) != 1 {
		t.Fatalf("carol's offer disappeared after bob's attempt: %v", offers)
	}
}

// A signed access token is a cache of the user's rights. Demoting an admin must
// take effect on the next request, not when the token happens to expire.
func TestAdminDemotionAppliesToLiveToken(t *testing.T) {
	db := testMigratedDB(t)
	seedUser(t, db, "alice@example.com", "local", true, true)
	setPassword(t, db, "alice@example.com", "correct horse battery staple")
	exec(t, db, `UPDATE users SET is_domain_admin = true WHERE address = 'alice@example.com'`)
	srv := newServer(t, db)
	headers := adminToken(t, srv, "alice@example.com")

	if code, body := do(t, srv, http.MethodGet, "/api/v1/admin/domains", nil, headers); code != http.StatusOK {
		t.Fatalf("admin read before demotion = %d %v, want 200", code, body)
	}
	exec(t, db, `UPDATE users SET is_domain_admin = false WHERE address = 'alice@example.com'`)
	if code, body := do(t, srv, http.MethodGet, "/api/v1/admin/domains", nil, headers); code != http.StatusForbidden {
		t.Fatalf("admin read after demotion = %d %v, want 403", code, body)
	}
}
