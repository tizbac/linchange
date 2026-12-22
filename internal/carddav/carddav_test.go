package carddav_test

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-vcard"
	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/config"
	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/auth/password"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/carddav"
	"github.com/linchange/linchange/internal/contacts"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
)

const passwordText = "correct horse battery staple"

var testArgon = config.Argon2Params{
	MemoryKib: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
}

func seedUser(t *testing.T, db *sqlx.DB, address string) {
	t.Helper()
	ctx := context.Background()
	if err := store.NewUsers().Create(ctx, db, store.CreateUserRequest{
		Address: address, Source: policy.SourceLocal, DisplayName: address,
	}); err != nil {
		t.Fatalf("seeding %s: %v", address, err)
	}
	hash, err := password.Hash(passwordText, testArgon)
	if err != nil {
		t.Fatalf("hashing %s: %v", address, err)
	}
	if err := store.NewCredentials().Set(ctx, db, address, hash); err != nil {
		t.Fatalf("storing the credential for %s: %v", address, err)
	}
}

func call(t *testing.T, client *http.Client, base, method, path, body, user string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		t.Fatalf("building %s %s: %v", method, path, err)
	}
	req.SetBasicAuth(user, passwordText)
	if method == "PUT" {
		req.Header.Set("Content-Type", "text/vcard; charset=utf-8")
	} else {
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	}
	if method == "PROPFIND" || method == "REPORT" {
		req.Header.Set("Depth", "1")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

const card = `BEGIN:VCARD
VERSION:3.0
UID:bob-card
FN:Bob Example
N:Example;Bob;;;
EMAIL;TYPE=work:bob@example.com
TEL;TYPE=work:+39 02 1234
END:VCARD`

// A client that has signed in nowhere has one look at the server before it decides
// whether a password is worth typing: the OPTIONS answer and the 401. A 401 with no
// compliance header is what a mail filter's web front answers to every path, and a
// careful client will not offer a password to that.
func TestTheServiceAdvertisesAddressbookAccessBeforeAnyLogin(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := contacts.New(db, nil)
	verifier := mailauth.New(db, nil, nil)
	srv := carddav.NewServer("/carddav", svc, db, verifier)
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()
	client := &http.Client{Timeout: 10 * time.Second}

	options, err := client.Do(mustRequest(t, "OPTIONS", httpSrv.URL+"/carddav/", ""))
	if err != nil {
		t.Fatalf("OPTIONS /carddav/: %v", err)
	}
	defer options.Body.Close()
	if options.StatusCode != http.StatusOK {
		t.Fatalf("OPTIONS gave %d, want 200", options.StatusCode)
	}
	if !strings.Contains(options.Header.Get("DAV"), "addressbook") {
		t.Errorf("OPTIONS carries DAV: %q, which does not say this is an address book server", options.Header.Get("DAV"))
	}

	refused, err := client.Do(mustRequest(t, "PROPFIND", httpSrv.URL+"/carddav/", ""))
	if err != nil {
		t.Fatalf("PROPFIND /carddav/ without credentials: %v", err)
	}
	defer refused.Body.Close()
	if refused.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an unauthenticated PROPFIND gave %d, want 401", refused.StatusCode)
	}
	if !strings.Contains(refused.Header.Get("DAV"), "addressbook") {
		t.Errorf("the 401 carries DAV: %q, which does not say this is an address book server", refused.Header.Get("DAV"))
	}
	if !strings.Contains(refused.Header.Get("WWW-Authenticate"), "Basic") {
		t.Errorf("the 401 carries no challenge: %q", refused.Header.Get("WWW-Authenticate"))
	}
}

func mustRequest(t *testing.T, method, url, body string) *http.Request {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("building %s %s: %v", method, url, err)
	}
	return req
}

func TestCardDAVLifecycle(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	seedUser(t, db, "bob@example.com")
	svc := contacts.New(db, nil)
	verifier := mailauth.New(db, nil, nil)
	srv := carddav.NewServer("/carddav", svc, db, verifier)
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()
	client := &http.Client{Timeout: 10 * time.Second}

	// Discovery: the root reports the principal for the authenticated user.
	code, body := call(t, client, httpSrv.URL, "PROPFIND", "/carddav/", `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:current-user-principal/></d:prop></d:propfind>`, "alice@example.com")
	if code != http.StatusMultiStatus || !strings.Contains(body, "/carddav/alice@example.com") {
		t.Fatalf("root PROPFIND = %d %s", code, body)
	}

	// The home lists the personal book the user has by default.
	code, body = call(t, client, httpSrv.URL, "PROPFIND", "/carddav/alice@example.com/contacts/", `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:"><d:allprop/></d:propfind>`, "alice@example.com")
	if code != http.StatusMultiStatus || !strings.Contains(body, "/carddav/alice@example.com/contacts/personal/") {
		t.Fatalf("home PROPFIND = %d %s", code, body)
	}

	// PUT a card, then read it back.
	code, body = call(t, client, httpSrv.URL, "PUT",
		"/carddav/alice@example.com/contacts/personal/bob-card.vcf", card, "alice@example.com")
	if code != http.StatusCreated && code != http.StatusNoContent {
		t.Fatalf("PUT = %d %s", code, body)
	}
	code, body = call(t, client, httpSrv.URL, "GET",
		"/carddav/alice@example.com/contacts/personal/bob-card.vcf", "", "alice@example.com")
	if code != http.StatusOK || !strings.Contains(body, "FN:Bob Example") {
		t.Fatalf("GET = %d %s", code, body)
	}

	// addressbook-query finds it by a property filter.
	code, body = call(t, client, httpSrv.URL, "REPORT", "/carddav/alice@example.com/contacts/personal/", `<?xml version="1.0"?>
<c:addressbook-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav">
  <d:prop><d:getetag/><c:address-data/></d:prop>
  <c:filter><c:prop-filter name="FN"><c:text-match>Bob</c:text-match></c:prop-filter></c:filter>
</c:addressbook-query>`, "alice@example.com")
	if code != http.StatusMultiStatus || !strings.Contains(body, "bob@example.com") {
		t.Fatalf("REPORT = %d %s", code, body)
	}

	// A new book can be made over CardDAV.
	code, body = call(t, client, httpSrv.URL, "MKCOL", "/carddav/alice@example.com/contacts/team", `<?xml version="1.0"?>
<d:mkcol xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:carddav">
  <d:set><d:prop><d:resourcetype><d:collection/><c:addressbook/></d:resourcetype>
  <d:displayname>Team</d:displayname></d:prop></d:set>
</d:mkcol>`, "alice@example.com")
	if code != http.StatusCreated {
		t.Fatalf("MKCOL = %d %s", code, body)
	}
	code, body = call(t, client, httpSrv.URL, "PROPFIND", "/carddav/alice@example.com/contacts/", `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:displayname/></d:prop></d:propfind>`, "alice@example.com")
	if code != http.StatusMultiStatus || !strings.Contains(body, "/carddav/alice@example.com/contacts/team/") {
		t.Fatalf("home after MKCOL = %d %s", code, body)
	}

	// Share the new book with bob at read level; after he accepts it appears
	// under his own home, and he can read the card but not write one.
	book, err := svc.CreateBook(context.Background(), "alice@example.com", "Team contacts", "the team")
	if err != nil {
		t.Fatalf("CreateBook: %v", err)
	}
	share, err := svc.Share(context.Background(), "alice@example.com", book.ID,
		store.ShareSubjectUser, "bob@example.com", 0, store.AddressBookShareRead)
	if err != nil {
		t.Fatalf("Share: %v", err)
	}
	if _, err := svc.Decide(context.Background(), "bob@example.com", share.ID, "accepted"); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if _, err := svc.PutCard(context.Background(), "alice@example.com", book.ID, "shared-card",
		mustCard(t)); err != nil {
		t.Fatalf("PutCard: %v", err)
	}

	code, body = call(t, client, httpSrv.URL, "PROPFIND", "/carddav/bob@example.com/contacts/", `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:displayname/></d:prop></d:propfind>`, "bob@example.com")
	if code != http.StatusMultiStatus || !strings.Contains(body, "~book-") {
		t.Fatalf("bob's home = %d %s", code, body)
	}
	alias := "/carddav/bob@example.com/contacts/~book-" + strconv.FormatInt(book.ID, 10) + "/"
	code, body = call(t, client, httpSrv.URL, "PROPFIND", alias, `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:current-user-privilege-set/></d:prop></d:propfind>`, "bob@example.com")
	if code != http.StatusMultiStatus || !strings.Contains(body, "<read") || strings.Contains(body, "<write") {
		t.Fatalf("bob's privilege on a read-only share = %d %s, want read only", code, body)
	}
	if err := xml.Unmarshal([]byte(body), new(struct{})); err != nil {
		t.Fatalf("the corrected privileges are not well-formed XML: %v\n%s", err, body)
	}
	code, body = call(t, client, httpSrv.URL, "PROPFIND", "/carddav/bob@example.com/contacts/personal/", `<?xml version="1.0"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:current-user-privilege-set/></d:prop></d:propfind>`, "bob@example.com")
	if code != http.StatusMultiStatus || !strings.Contains(body, "<read") || !strings.Contains(body, "<write") {
		t.Fatalf("bob's privilege on his own book = %d %s, want read and write", code, body)
	}
	code, body = call(t, client, httpSrv.URL, "GET", alias+"shared-card.vcf", "", "bob@example.com")
	if code != http.StatusOK || !strings.Contains(body, "FN:Bob Example") {
		t.Fatalf("bob GET shared card = %d %s", code, body)
	}
	code, body = call(t, client, httpSrv.URL, "PUT", alias+"other.vcf", card, "bob@example.com")
	if code != http.StatusForbidden {
		t.Fatalf("bob PUT to a read-only share = %d %s, want 403", code, body)
	}
	code, body = call(t, client, httpSrv.URL, "PUT", alias+"shared-card.vcf", card, "bob@example.com")
	if code != http.StatusForbidden {
		t.Fatalf("bob changing a card in a read-only share = %d %s, want 403", code, body)
	}
	code, body = call(t, client, httpSrv.URL, "DELETE", alias+"shared-card.vcf", "", "bob@example.com")
	if code != http.StatusForbidden {
		t.Fatalf("bob deleting a card in a read-only share = %d %s, want 403", code, body)
	}
}

func mustCard(t *testing.T) vcard.Card {
	t.Helper()
	decoded, err := vcard.NewDecoder(strings.NewReader(card)).Decode()
	if err != nil {
		t.Fatalf("decoding the test card: %v", err)
	}
	return decoded
}

// callH issues a request with extra headers and returns the status, body and
// the ETag the answer carries — the conditional-write tests need both.
func callH(t *testing.T, client *http.Client, base, method, path, body string, user string, headers map[string]string) (int, string, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		t.Fatalf("building %s %s: %v", method, path, err)
	}
	req.SetBasicAuth(user, passwordText)
	req.Header.Set("Content-Type", "text/vcard; charset=utf-8")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), resp.Header.Get("ETag")
}

// The standard conditional card write, as CalDAV already does it: a client
// that read the card's ETag sends it back as If-Match, and a write whose
// revision has gone stale is refused with 412 instead of clobbering the
// stored card. If-None-Match: * remains a bare create.
func TestCardDAVConditionalWrite(t *testing.T) {
	db := testdb.Migrated(t)
	seedUser(t, db, "alice@example.com")
	svc := contacts.New(db, nil)
	verifier := mailauth.New(db, nil, nil)
	srv := carddav.NewServer("/carddav", svc, db, verifier)
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()
	client := &http.Client{Timeout: 10 * time.Second}
	const path = "/carddav/alice@example.com/contacts/personal/cond.vcf"

	// A bare create carries an ETag, quoted exactly once: the tag on the wire
	// is what a client sends back, and doubly-quoted tags never match.
	code, _, etag := callH(t, client, httpSrv.URL, "PUT", path, card, "alice@example.com", nil)
	if code != http.StatusCreated && code != http.StatusNoContent {
		t.Fatalf("PUT = %d", code)
	}
	if etag != `"`+digitsOf(etag)+`"` || strings.Contains(etag, `\`) {
		t.Fatalf("ETag on the wire = %s, want a singly quoted tag", etag)
	}

	// A write against the revision that is stored goes through.
	updated := strings.Replace(card, "Bob Example", "Bob Example Jr", 1)
	code, _, _ = callH(t, client, httpSrv.URL, "PUT", path, updated, "alice@example.com",
		map[string]string{"If-Match": etag})
	if code != http.StatusNoContent && code != http.StatusCreated {
		t.Fatalf("conditional PUT = %d, want 204/201", code)
	}

	// The old tag is stale: the write is refused and the stored card stands.
	code, _, _ = callH(t, client, httpSrv.URL, "PUT", path, card, "alice@example.com",
		map[string]string{"If-Match": etag})
	if code != http.StatusPreconditionFailed {
		t.Fatalf("stale conditional PUT = %d, want 412", code)
	}
	code, body, _ := callH(t, client, httpSrv.URL, "GET", path, "", "alice@example.com", nil)
	if code != http.StatusOK || !strings.Contains(body, "Bob Example Jr") {
		t.Fatalf("card after refused write = %d %q", code, body)
	}

	// If-Match on a card that does not exist: there is no revision to match.
	code, _, _ = callH(t, client, httpSrv.URL, "PUT",
		"/carddav/alice@example.com/contacts/personal/never.vcf", card, "alice@example.com",
		map[string]string{"If-Match": `"123"`})
	if code != http.StatusPreconditionFailed {
		t.Fatalf("If-Match on missing card = %d, want 412", code)
	}

	// If-None-Match: * is still a bare create, and an existing card refuses.
	code, _, _ = callH(t, client, httpSrv.URL, "PUT", path, card, "alice@example.com",
		map[string]string{"If-None-Match": "*"})
	if code != http.StatusPreconditionFailed {
		t.Fatalf("If-None-Match:* on existing = %d, want 412", code)
	}
	code, _, _ = callH(t, client, httpSrv.URL, "PUT",
		"/carddav/alice@example.com/contacts/personal/fresh.vcf", card, "alice@example.com",
		map[string]string{"If-None-Match": "*"})
	if code != http.StatusCreated && code != http.StatusNoContent {
		t.Fatalf("If-None-Match:* on missing = %d, want 201/204", code)
	}
}

// digitsOf keeps the numeric part of a tag, for the wire-form assertion.
func digitsOf(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
