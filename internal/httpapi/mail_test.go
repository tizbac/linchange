package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/httpapi"
	"github.com/linchange/linchange/internal/imapd"
	"github.com/linchange/linchange/internal/mail"
)

// mailUser provisions a local user with a password and returns an authorization
// header for them. It is the same shape as seedAdmin, but for somebody who
// receives mail rather than administers it.
func mailUser(t *testing.T, srv *httpapi.Server, db *sqlx.DB, address string) map[string]string {
	t.Helper()
	seedUser(t, db, address, "local", true, true)
	setPassword(t, db, address, "correct horse battery staple")
	if err := imapd.NewMailboxRepo().EnsureFolders(context.Background(), db, address); err != nil {
		t.Fatalf("provisioning folders for %s: %v", address, err)
	}
	return adminToken(t, srv, address)
}

// seedMessage puts one message into a folder directly.
//
// The questions below are about counting and labelling, so the rows are written
// rather than delivered: a delivery would bring its own folder provisioning, its
// own threading and a whole outbox round trip along with the flag under test.
func seedMessage(t *testing.T, db *sqlx.DB, owner, folder string, uid int, flags []string) {
	t.Helper()
	var mailboxID int64
	if err := db.GetContext(context.Background(), &mailboxID,
		`SELECT id FROM mailboxes WHERE owner = $1 AND name = $2`, owner, folder); err != nil {
		t.Fatalf("reading the id of %s: %v", folder, err)
	}
	msgID := fmt.Sprintf("%s-%d", strings.ToLower(folder), uid)
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO messages (mailbox_id, uid, blob_sha256, size, internal_date,
		                      flags, subject, from_address, message_id, thread_key)
		VALUES ($1, $2, sha256($3::bytea), 42, now(), $4, 'a subject',
		        'someone@example.com', $3, $3)`,
		mailboxID, uid, msgID, textArray(flags)); err != nil {
		t.Fatalf("seeding a message into %s: %v", folder, err)
	}
}

// num reads an integer field out of a decoded JSON body, which is a float64.
func num(m map[string]any, k string) int64 {
	f, _ := m[k].(float64)
	return int64(f)
}

// textArray renders a slice as a PostgreSQL text[] literal, so a test can pass
// flags or none without hand-writing the braces.
//
// Backslashes are doubled because the backslash is the escape character in an
// array literal: IMAP's \Seen written as {\Seen} would be read back as "Seen"
// and would then match no flag at all, which fails as a missing count rather
// than as a quoting mistake.
func textArray(v []string) string {
	if len(v) == 0 {
		return "{}"
	}
	escaped := make([]string, len(v))
	for i, s := range v {
		escaped[i] = strings.ReplaceAll(s, `\`, `\\`)
	}
	return "{" + strings.Join(escaped, ",") + "}"
}

// foldersByName reads the folder list into a map keyed on the folder name, which
// is how the assertions below address folders: by what a user calls them rather
// than by the order the server happened to return them in.
func foldersByName(t *testing.T, srv *httpapi.Server, headers map[string]string) map[string]map[string]any {
	t.Helper()
	code, body := do(t, srv, http.MethodGet, "/api/v1/mail/folders", nil, headers)
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/mail/folders = %d %v, want 200", code, body)
	}
	list, _ := body["folders"].([]any)
	out := make(map[string]map[string]any, len(list))
	for _, raw := range list {
		f, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("folder entry is %T, want an object", raw)
		}
		out[str(f, "name")] = f
	}
	return out
}

// TestFolderCountsBelongToTheirOwnFolder pins the counts the web client shows
// next to each folder name.
//
// They used to be read from a slice that was index-aligned with the database's
// own ordering, while the folders themselves were sorted for display. INBOX
// sorts first and sorts last alphabetically, so the pairing was off by two
// positions and every folder reported its neighbour's numbers: an unread message
// in INBOX was counted as unread in Drafts. The counts are now looked up by
// mailbox id, which a sort cannot detach from the folder it belongs to, and this
// test is here to keep the two from being joined by position again.
func TestFolderCountsBelongToTheirOwnFolder(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	for _, f := range foldersByName(t, srv, headers) {
		if got := f["unread"]; got != float64(0) {
			t.Errorf("%s unread = %v, want 0 for an empty mailbox", str(f, "name"), got)
		}
		if got := f["total"]; got != float64(0) {
			t.Errorf("%s total = %v, want 0 for an empty mailbox", str(f, "name"), got)
		}
	}

	seedMessage(t, db, "alice@example.com", "INBOX", 1, nil)
	seedMessage(t, db, "alice@example.com", "INBOX", 2, nil)
	seedMessage(t, db, "alice@example.com", "INBOX", 3, []string{`\Seen`})
	seedMessage(t, db, "alice@example.com", "Sent", 1, []string{`\Seen`})

	folders := foldersByName(t, srv, headers)
	want := map[string]struct{ total, unread float64 }{
		"INBOX": {3, 2},
		"Sent":  {1, 0},
	}
	for name, exp := range want {
		f, ok := folders[name]
		if !ok {
			t.Errorf("no folder called %s in the folder list", name)
			continue
		}
		if got := f["total"]; got != exp.total {
			t.Errorf("%s total = %v, want %v", name, got, exp.total)
		}
		if got := f["unread"]; got != exp.unread {
			t.Errorf("%s unread = %v, want %v", name, got, exp.unread)
		}
	}
	// The reported symptom specifically: INBOX's unread count appearing on a
	// folder that has nothing in it.
	for _, name := range []string{"Drafts", "Junk", "Trash", "Archive"} {
		f, ok := folders[name]
		if !ok {
			continue
		}
		if got := f["unread"]; got != float64(0) {
			t.Errorf("%s unread = %v, want 0; a count from another folder has leaked onto it", name, got)
		}
		if got := f["total"]; got != float64(0) {
			t.Errorf("%s total = %v, want 0; a count from another folder has leaked onto it", name, got)
		}
	}
}

// A draft is a partly written message. The two things a sent message must have
// are the two things a draft most often does not, and refusing one for missing
// either throws away the user's own work for not being finished yet.
func TestSubfoldersCanBeCreatedAndStandardFoldersStayFixed(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	folders := foldersByName(t, srv, headers)
	inboxID := int64(folders["INBOX"]["id"].(float64))
	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/folders",
		map[string]any{"name": "Projects", "parent_id": inboxID}, headers)
	if code != http.StatusCreated {
		t.Fatalf("creating a subfolder = %d %v, want 201", code, body)
	}
	if str(body, "name") != "INBOX/Projects" {
		t.Errorf("subfolder name = %q, want INBOX/Projects", str(body, "name"))
	}
	if got := num(body, "parent_id"); got != inboxID {
		t.Errorf("subfolder parent = %d, want %d", got, inboxID)
	}
	projectsID := num(body, "id")

	// A grandchild proves the tree is more than one level deep.
	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/folders",
		map[string]any{"name": "2026", "parent_id": projectsID}, headers)
	if code != http.StatusCreated {
		t.Fatalf("creating a nested subfolder = %d %v, want 201", code, body)
	}
	if str(body, "name") != "INBOX/Projects/2026" {
		t.Errorf("nested name = %q, want INBOX/Projects/2026", str(body, "name"))
	}

	// Renaming the parent types only the leaf; the parent path and the child
	// paths have to be carried along.
	code, body = do(t, srv, http.MethodPatch, fmt.Sprintf("/api/v1/mail/folders/%d", projectsID),
		map[string]any{"name": "Events"}, headers)
	if code != http.StatusOK {
		t.Fatalf("renaming a subfolder = %d %v, want 200", code, body)
	}
	if str(body, "name") != "INBOX/Events" {
		t.Errorf("renamed subfolder = %q, want INBOX/Events", str(body, "name"))
	}
	folders = foldersByName(t, srv, headers)
	if _, ok := folders["INBOX/Events/2026"]; !ok {
		t.Errorf("the child kept the old path; folders are %v", folders)
	}
	if _, ok := folders["INBOX/Projects"]; ok {
		t.Error("the old parent path is still listed")
	}

	// The standard folders are named by protocol role and cannot be renamed.
	code, _ = do(t, srv, http.MethodPatch, fmt.Sprintf("/api/v1/mail/folders/%d", inboxID),
		map[string]any{"name": "Inbox renamed"}, headers)
	if code != http.StatusBadRequest {
		t.Errorf("renaming a standard folder = %d, want 400", code)
	}
}

func TestDraftsSaveWithoutARecipientOrABody(t *testing.T) {
	cases := []struct {
		name string
		body map[string]any
	}{
		{"a recipient and no body", map[string]any{
			"to": []map[string]any{{"address": "bob@example.com"}},
		}},
		{"a subject and no recipient", map[string]any{
			"subject": "notes for later",
		}},
		{"a body and no recipient", map[string]any{
			"text_body": "half a thought",
		}},
		{"a recipient in cc only", map[string]any{
			"cc": []map[string]any{{"address": "bob@example.com"}},
		}},
		{"an html body and no recipient", map[string]any{
			"html_body": "<p>bold <b>idea</b></p>",
		}},
		{"an attachment and nothing else", map[string]any{
			"attachments": []map[string]any{{
				"filename": "a.txt", "mime_type": "text/plain",
				"content": "data:text/plain;base64,aGk=",
			}},
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := testMigratedDB(t)
			srv := newServer(t, db)
			headers := mailUser(t, srv, db, "alice@example.com")

			code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", tc.body, headers)
			if code != http.StatusCreated {
				t.Fatalf("saving a draft with %s = %d %v, want 201", tc.name, code, body)
			}
			if num(body, "message_id") == 0 {
				t.Errorf("saving a draft with %s returned no message_id: %v", tc.name, body)
			}

			// It has to be a draft where Drafts belongs, with the flag a client
			// filters on, not merely accepted and dropped.
			var flags []string
			if err := db.GetContext(context.Background(), &flags, `
				SELECT flags FROM messages
				WHERE mailbox_id = (
					SELECT id FROM mailboxes WHERE owner = 'alice@example.com' AND name = 'Drafts')
				ORDER BY id DESC LIMIT 1`); err != nil {
				t.Fatalf("reading the stored draft: %v", err)
			}
			if len(flags) != 1 || flags[0] != `\Draft` {
				t.Errorf("stored draft flags = %v, want exactly [\\Draft]", flags)
			}
		})
	}
}

// The rules that are about being well-formed rather than being finished still
// apply to a draft: a mistyped address is wrong, not unfinished, and the user
// wants to hear about it while the draft is still open.
func TestDraftsStillRefuseWhatIsMalformed(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", map[string]any{
		"to":        []map[string]any{{"address": "not an address"}},
		"subject":   "x",
		"text_body": "y",
	}, headers)
	if code != http.StatusBadRequest {
		t.Errorf("saving a draft with a malformed address = %d %v, want 400", code, body)
	}

	// A subject that cannot be sent later either is refused now rather than at
	// send time, when the user is no longer in the message.
	long := strings.Repeat("x", 1000)
	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", map[string]any{
		"subject": long,
	}, headers)
	if code != http.StatusBadRequest {
		t.Errorf("saving a draft with a 1000-character subject = %d %v, want 400", code, body)
	}

	// A draft with nothing in it at all still has nothing to save.
	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", map[string]any{}, headers)
	if code != http.StatusBadRequest {
		t.Errorf("saving a completely empty draft = %d %v, want 400", code, body)
	}
}

// Saving a draft repeatedly replaces it instead of accumulating copies, and the
// grant of a draft id is how the client says which one it is replacing.
func TestSavingADraftTwiceReplacesIt(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", map[string]any{
		"subject": "first",
	}, headers)
	if code != http.StatusCreated {
		t.Fatalf("first save = %d %v, want 201", code, body)
	}
	first := num(body, "message_id")

	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", map[string]any{
		"subject": "second", "draft_id": first,
	}, headers)
	if code != http.StatusCreated {
		t.Fatalf("second save = %d %v, want 201", code, body)
	}

	var n int
	if err := db.GetContext(context.Background(), &n, `
		SELECT count(*) FROM messages
		WHERE mailbox_id = (
			SELECT id FROM mailboxes WHERE owner = 'alice@example.com' AND name = 'Drafts')`); err != nil {
		t.Fatalf("counting drafts: %v", err)
	}
	if n != 1 {
		t.Errorf("Drafts holds %d messages after saving the same draft twice, want 1", n)
	}
}

// Sending is the other half of the rule: a draft may be incomplete, but the
// message that goes out may not be.
func TestSendingStillNeedsARecipientAndABody(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
		"text_body": "now it is finished",
	}, headers)
	if code != http.StatusBadRequest {
		t.Errorf("sending with no recipient = %d %v, want 400", code, body)
	}

	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
		"to": []map[string]any{{"address": "bob@example.com"}},
	}, headers)
	if code != http.StatusBadRequest {
		t.Errorf("sending with no body = %d %v, want 400", code, body)
	}
}

// The Sent copy of a composed message is a message row like any other, so the
// quota charges it when it is filed and gives the bytes back exactly once
// when the copy is deleted. A Sent copy that was never counted would make a
// later delete take away space the counter never held.
func TestSentCopyCountsAgainstQuota(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
		"to":        []map[string]any{{"address": "bob@example.com"}},
		"text_body": "count me",
	}, headers)
	if code != http.StatusAccepted {
		t.Fatalf("send = %d %v, want 202", code, body)
	}
	sentID, _ := body["sent_message_id"].(float64)
	if sentID == 0 {
		t.Fatalf("the send did not report the Sent copy: %v", body)
	}

	var used, count int64
	if err := db.GetContext(context.Background(), &used,
		`SELECT used_bytes FROM quota_usage WHERE owner = 'alice@example.com'`); err != nil {
		t.Fatalf("reading used_bytes: %v", err)
	}
	if err := db.GetContext(context.Background(), &count,
		`SELECT message_count FROM quota_usage WHERE owner = 'alice@example.com'`); err != nil {
		t.Fatalf("reading message_count: %v", err)
	}
	if used == 0 || count != 1 {
		t.Errorf("quota after sending = %d bytes in %d messages, want the Sent copy counted", used, count)
	}

	// The Sent copy also teaches the composer's autocomplete: the recipient
	// is in alice's cache, counted as usage in Sent.
	var sentCount, cachedTotal int64
	if err := db.GetContext(context.Background(), &sentCount, `
		SELECT sent_count FROM address_cache
		WHERE owner = 'alice@example.com' AND address = 'bob@example.com'`); err != nil {
		t.Fatalf("reading the cache: %v", err)
	}
	if err := db.GetContext(context.Background(), &cachedTotal, `
		SELECT total_count FROM address_cache
		WHERE owner = 'alice@example.com' AND address = 'bob@example.com'`); err != nil {
		t.Fatalf("reading the cache: %v", err)
	}
	if sentCount != 1 || cachedTotal != 1 {
		t.Errorf("cache for bob@example.com = %d sent / %d total, want 1 / 1", sentCount, cachedTotal)
	}

	// Deleting the Sent copy gives the bytes back, exactly once.
	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/messages/delete", map[string]any{
		"ids": []int64{int64(sentID)},
	}, headers)
	if code != http.StatusOK {
		t.Fatalf("delete = %d %v, want 200", code, body)
	}
	if n, _ := body["used_bytes"].(float64); n != 0 {
		t.Errorf("used_bytes after deleting the Sent copy = %v, want 0", body["used_bytes"])
	}
	if n, _ := body["message_count"].(float64); n != 0 {
		t.Errorf("message_count after deleting the Sent copy = %v, want 0", body["message_count"])
	}
}

// downloadMessagePart fetches a binary response from the mail API with the
// caller's authorization header, for checks that the bytes really survived.
func downloadMessagePart(t *testing.T, srv *httpapi.Server, headers map[string]string, path string) []byte {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", path, rec.Code)
	}
	return rec.Body.Bytes()
}

// A draft can be saved while incomplete, replaced with the full message,
// reopened with its cleaned HTML/plain text/attachment intact, and then sent.
// Sending the reopened content uses the same HTML policy as sending the
// original request directly.
func TestDraftReplacementReopenAndSendShareTheEditablePolicy(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", map[string]any{
		"subject": "partial",
	}, headers)
	if code != http.StatusCreated {
		t.Fatalf("saving partial draft = %d %v, want 201", code, body)
	}
	partialID := num(body, "message_id")

	plainText := "plain body\nsecond line"
	rawHTML := `<p style="color:#b00" onclick="steal()">Hello <b>bold</b></p>` +
		`<script>alert(1)</script><a href="javascript:alert(1)">bad link</a>` +
		`<img src="` + logoDataURI() + `" alt="logo">`
	attachment := map[string]any{
		"filename":  "note.txt",
		"mime_type": "text/plain",
		"content":   "data:text/plain;base64,aGVsbG8=", // "hello"
	}
	payload := map[string]any{
		"draft_id":    partialID,
		"to":          []map[string]any{{"address": "bob@example.com"}},
		"subject":     "replaced draft",
		"text_body":   plainText,
		"html_body":   rawHTML,
		"attachments": []map[string]any{attachment},
	}
	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/compose/draft", payload, headers)
	if code != http.StatusCreated {
		t.Fatalf("replacing draft = %d %v, want 201", code, body)
	}
	draftID := num(body, "message_id")
	if draftID == partialID || draftID == 0 {
		t.Fatalf("replacement draft id = %d, want a new non-zero id (old %d)", draftID, partialID)
	}

	var draftCount int
	if err := db.GetContext(context.Background(), &draftCount, `
		SELECT count(*) FROM messages
		WHERE mailbox_id = (
			SELECT id FROM mailboxes WHERE owner = 'alice@example.com' AND name = 'Drafts')`); err != nil {
		t.Fatalf("counting drafts: %v", err)
	}
	if draftCount != 1 {
		t.Errorf("Drafts holds %d messages after replacing, want 1", draftCount)
	}

	code, detail := do(t, srv, http.MethodGet,
		fmt.Sprintf("/api/v1/mail/messages/%d", draftID), nil, headers)
	if code != http.StatusOK {
		t.Fatalf("reopening draft = %d %v, want 200", code, detail)
	}

	cleaned, err := mail.CleanEditableHTML(rawHTML)
	if err != nil {
		t.Fatalf("CleanEditableHTML: %v", err)
	}
	draftHTML := str(detail, "html_body")
	if draftHTML != cleaned {
		t.Errorf("draft HTML differs from the editable policy:\ngot:  %q\nwant: %q", draftHTML, cleaned)
	}
	lowerDraft := strings.ToLower(draftHTML)
	for _, gone := range []string{"onclick", "<script", "javascript:"} {
		if strings.Contains(lowerDraft, gone) {
			t.Errorf("draft HTML still carries %q: %q", gone, draftHTML)
		}
	}
	if !strings.Contains(draftHTML, `style="color:#b00"`) ||
		!strings.Contains(draftHTML, "<b>bold</b>") ||
		!strings.Contains(draftHTML, logoDataURI()) {
		t.Errorf("draft HTML lost supported formatting/image: %q", draftHTML)
	}
	if got := str(detail, "text_body"); strings.ReplaceAll(got, "\r\n", "\n") != plainText {
		t.Errorf("reopened draft text = %q, want %q", got, plainText)
	}
	attachments, _ := detail["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("reopened draft has %d attachments, want 1: %v", len(attachments), detail["attachments"])
	}
	att, _ := attachments[0].(map[string]any)
	if str(att, "filename") != "note.txt" || str(att, "mime_type") != "text/plain" || num(att, "size") != 5 {
		t.Errorf("reopened draft attachment = %v, want note.txt text/plain size 5", att)
	}
	content := downloadMessagePart(t, srv, headers,
		fmt.Sprintf("/api/v1/mail/messages/%d/attachments/0", draftID))
	if !bytes.Equal(content, []byte("hello")) {
		t.Errorf("reopened draft attachment bytes = %q, want hello", content)
	}

	// Send once directly from the raw request and once from what the reopened
	// draft returned. Both copies must be filed in Sent with the same HTML.
	direct := map[string]any{
		"to":          payload["to"],
		"subject":     "sent directly",
		"text_body":   plainText,
		"html_body":   rawHTML,
		"attachments": payload["attachments"],
	}
	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", direct, headers)
	if code != http.StatusAccepted {
		t.Fatalf("direct send = %d %v, want 202", code, body)
	}

	reopened := map[string]any{
		"to":          payload["to"],
		"subject":     "sent from draft",
		"text_body":   str(detail, "text_body"),
		"html_body":   draftHTML,
		"attachments": payload["attachments"],
	}
	code, body = do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", reopened, headers)
	if code != http.StatusAccepted {
		t.Fatalf("sending reopened draft = %d %v, want 202", code, body)
	}

	var sentIDs []int64
	if err := db.SelectContext(context.Background(), &sentIDs, `
		SELECT m.id FROM messages m
		JOIN mailboxes b ON b.id = m.mailbox_id
		WHERE b.owner = 'alice@example.com' AND b.name = 'Sent'
		ORDER BY m.id`); err != nil {
		t.Fatalf("reading sent message ids: %v", err)
	}
	if len(sentIDs) != 2 {
		t.Fatalf("Sent folder holds %d messages, want 2", len(sentIDs))
	}
	var sentHTML []string
	for _, id := range sentIDs {
		code, sent := do(t, srv, http.MethodGet,
			fmt.Sprintf("/api/v1/mail/messages/%d", id), nil, headers)
		if code != http.StatusOK {
			t.Fatalf("reading sent message %d = %d %v", id, code, sent)
		}
		sentHTML = append(sentHTML, str(sent, "html_body"))
		if got := strings.ReplaceAll(str(sent, "text_body"), "\r\n", "\n"); !strings.Contains(got, plainText) {
			t.Errorf("sent message %d lost plain text: %q", id, got)
		}
		atts, _ := sent["attachments"].([]any)
		if len(atts) != 1 {
			t.Errorf("sent message %d has %d attachments, want 1", id, len(atts))
		}
	}
	if sentHTML[0] != cleaned || sentHTML[1] != cleaned {
		t.Errorf("sent messages use different HTML policies:\ndirect:   %q\nreopened: %q\nwant:     %q",
			sentHTML[0], sentHTML[1], cleaned)
	}
}

// Recipient caps and the daily send cap must be enforced by the shared send
// path, not only by the SMTP listener, and the counter must actually advance.
func TestSendEnforcesRecipientAndDailyLimits(t *testing.T) {
	db := testMigratedDB(t)
	cfg := testConfig()
	cfg.Mail.RecipientsPerMessage = 1
	cfg.Mail.Submission.DailySendLimit = 2
	cfg.Mail.Submission.DailySendLimitOverridable = true
	blobs := testBlobs(t)
	srv, err := httpapi.New(httpapi.Options{DB: db, Config: cfg, Blobs: blobs, Captcha: testCaptcha(t)})
	if err != nil {
		t.Fatalf("building server: %v", err)
	}
	headers := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
		"to":        []map[string]any{{"address": "bob@example.com"}, {"address": "carol@example.com"}},
		"text_body": "hello",
	}, headers)
	if code != http.StatusBadRequest {
		t.Fatalf("send over recipient cap = %d %v, want 400", code, body)
	}

	sendOne := func() (int, map[string]any) {
		return do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
			"to": []map[string]any{{"address": "bob@example.com"}}, "text_body": "hello",
		}, headers)
	}
	if code, body := sendOne(); code != http.StatusAccepted {
		t.Fatalf("first send = %d %v, want 202", code, body)
	}
	if code, body := sendOne(); code != http.StatusAccepted {
		t.Fatalf("second send at the daily cap = %d %v, want 202", code, body)
	}
	if code, body := sendOne(); code != http.StatusForbidden {
		t.Fatalf("third send over daily cap = %d %v, want 403", code, body)
	}

	// A per-user override may lower the cap, but it can never raise somebody
	// above the configured ceiling: 99 clamps to 2, which alice is already at.
	exec(t, db, `UPDATE users SET daily_send_limit = 99 WHERE address = 'alice@example.com'`)
	if code, body := sendOne(); code != http.StatusForbidden {
		t.Fatalf("send with an override above the configured ceiling = %d %v, want 403", code, body)
	}
	exec(t, db, `UPDATE users SET daily_send_limit = 1 WHERE address = 'alice@example.com'`)
	if code, body := sendOne(); code != http.StatusForbidden {
		t.Fatalf("send under a lowered override = %d %v, want 403", code, body)
	}

	var outbox, counter int
	if err := db.Get(&outbox, `SELECT count(*) FROM outbox`); err != nil {
		t.Fatal(err)
	}
	if err := db.Get(&counter, `SELECT count FROM send_counters WHERE owner = 'alice@example.com'`); err != nil {
		t.Fatal(err)
	}
	if outbox != 2 || counter != 2 {
		t.Fatalf("outbox rows = %d and send counter = %d, want both 2", outbox, counter)
	}
}

// The message list is ordered by a column the client chooses. The order must
// reach the rows, an unknown column or direction must be refused rather than
// silently reordered, and the sort must survive being remembered per folder.
func TestListMessagesSortsByColumn(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	// Three Sent copies with subjects that disagree with the insertion order.
	for _, subject := range []string{"zebra", "Apple", "mango"} {
		code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
			"to":        []map[string]any{{"address": "bob@example.com"}},
			"subject":   subject,
			"text_body": "body of " + subject,
		}, headers)
		if code != http.StatusAccepted {
			t.Fatalf("sending %q = %d %v, want 202", subject, code, body)
		}
	}

	code, body := do(t, srv, http.MethodGet, "/api/v1/mail/folders", nil, headers)
	if code != http.StatusOK {
		t.Fatalf("listing folders = %d %v, want 200", code, body)
	}
	var sentID int64
	for _, f := range body["folders"].([]any) {
		fm := f.(map[string]any)
		if fm["name"] == "Sent" {
			sentID = int64(num(fm, "id"))
		}
	}
	if sentID == 0 {
		t.Fatal("no Sent folder")
	}

	code, body = do(t, srv, http.MethodGet,
		"/api/v1/mail/folders/"+itoa(sentID)+"/messages?sort=subject&dir=asc", nil, headers)
	if code != http.StatusOK {
		t.Fatalf("sorted list = %d %v, want 200", code, body)
	}
	var subjects []string
	for _, m := range body["messages"].([]any) {
		subjects = append(subjects, m.(map[string]any)["subject"].(string))
	}
	if fmt.Sprint(subjects) != fmt.Sprint([]string{"Apple", "mango", "zebra"}) {
		t.Errorf("subjects = %v, want them ordered Apple, mango, zebra", subjects)
	}

	code, body = do(t, srv, http.MethodGet,
		"/api/v1/mail/folders/"+itoa(sentID)+"/messages?sort=subject&dir=desc", nil, headers)
	if code != http.StatusOK {
		t.Fatalf("sorted list = %d %v, want 200", code, body)
	}
	subjects = nil
	for _, m := range body["messages"].([]any) {
		subjects = append(subjects, m.(map[string]any)["subject"].(string))
	}
	if fmt.Sprint(subjects) != fmt.Sprint([]string{"zebra", "mango", "Apple"}) {
		t.Errorf("subjects = %v, want them ordered zebra, mango, Apple", subjects)
	}

	if code, _ := do(t, srv, http.MethodGet,
		"/api/v1/mail/folders/"+itoa(sentID)+"/messages?sort=nonsense", nil, headers); code != http.StatusBadRequest {
		t.Errorf("unknown sort column = %d, want 400", code)
	}
	if code, _ := do(t, srv, http.MethodGet,
		"/api/v1/mail/folders/"+itoa(sentID)+"/messages?sort=subject&dir=sideways", nil, headers); code != http.StatusBadRequest {
		t.Errorf("unknown sort direction = %d, want 400", code)
	}
}

// The sort a folder was last viewed in belongs to the account, not the
// browser: it is written once and read back on the next open, and another
// account's view of the same folder is untouched.
func TestMailSortPreference(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")

	code, body := do(t, srv, http.MethodGet, "/api/v1/mail/folders", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("listing folders = %d %v, want 200", code, body)
	}
	var inboxID int64
	for _, f := range body["folders"].([]any) {
		fm := f.(map[string]any)
		if fm["name"] == "INBOX" {
			inboxID = int64(num(fm, "id"))
		}
	}
	if inboxID == 0 {
		t.Fatal("no INBOX")
	}
	path := "/api/v1/mail/folders/" + itoa(inboxID) + "/sort"

	// A folder never sorted answers with empty keys, not an error.
	code, body = do(t, srv, http.MethodGet, path, nil, alice)
	if code != http.StatusOK {
		t.Fatalf("reading the unset preference = %d %v, want 200", code, body)
	}
	if body["key"] != "" || body["dir"] != "" {
		t.Errorf("unset preference = %v, want empty keys", body)
	}

	code, body = do(t, srv, http.MethodPut, path, map[string]any{"key": "subject", "dir": "asc"}, alice)
	if code != http.StatusOK {
		t.Fatalf("saving the preference = %d %v, want 200", code, body)
	}
	code, body = do(t, srv, http.MethodGet, path, nil, alice)
	if code != http.StatusOK {
		t.Fatalf("reading the preference = %d %v, want 200", code, body)
	}
	if body["key"] != "subject" || body["dir"] != "asc" {
		t.Errorf("preference = %v, want subject/asc", body)
	}

	// Saving again replaces rather than duplicates.
	code, _ = do(t, srv, http.MethodPut, path, map[string]any{"key": "from", "dir": "desc"}, alice)
	if code != http.StatusOK {
		t.Fatalf("re-saving the preference = %d, want 200", code)
	}
	code, body = do(t, srv, http.MethodGet, path, nil, alice)
	if body["key"] != "from" || body["dir"] != "desc" {
		t.Errorf("preference = %v, want from/desc", body)
	}

	// Another account reading the same folder sees its own unset preference.
	code, body = do(t, srv, http.MethodGet, path, nil, bob)
	if code != http.StatusOK {
		t.Fatalf("bob reading the preference = %d %v, want 200", code, body)
	}
	if body["key"] != "" {
		t.Errorf("bob's preference = %v, want empty: the sort is alice's", body)
	}

	if code, _ := do(t, srv, http.MethodPut, path, map[string]any{"key": "size", "dir": "asc"}, alice); code != http.StatusBadRequest {
		t.Errorf("saving an unknown column = %d, want 400", code)
	}
	if code, _ := do(t, srv, http.MethodPut, path, map[string]any{"key": "date", "dir": "up"}, alice); code != http.StatusBadRequest {
		t.Errorf("saving an unknown direction = %d, want 400", code)
	}
}

// seedMessageWithRaw files one message whose body really is in the blob store,
// so a handler that serves the message's raw bytes has something to serve. The
// row's digest points at the bytes Put, which is what makes Raw succeed where
// the counting seedMessage — whose digest has no blob behind it — would fail.
func seedMessageWithRaw(t *testing.T, db *sqlx.DB, blobs *blobstore.Store, owner, folder string, uid int, subject string, raw []byte) int64 {
	t.Helper()
	var mailboxID int64
	if err := db.GetContext(context.Background(), &mailboxID,
		`SELECT id FROM mailboxes WHERE owner = $1 AND name = $2`, owner, folder); err != nil {
		t.Fatalf("reading the id of %s: %v", folder, err)
	}
	digest, _, err := blobs.Put(raw)
	if err != nil {
		t.Fatalf("storing the message body: %v", err)
	}
	var id int64
	err = db.QueryRowContext(context.Background(), `
		INSERT INTO messages (mailbox_id, uid, blob_sha256, size, internal_date,
		                      flags, subject, from_address, message_id, thread_key)
		VALUES ($1, $2, $3, $4, now(), '{}', $5, 'someone@example.com', $6, $6)
		RETURNING id`,
		mailboxID, uid, digest[:], len(raw), subject, fmt.Sprintf("raw-%d@example.com", uid)).Scan(&id)
	if err != nil {
		t.Fatalf("seeding a message into %s: %v", folder, err)
	}
	return id
}

// doRaw posts a JSON body and returns the response without decoding it, for
// endpoints that answer with bytes rather than JSON.
func doRaw(t *testing.T, srv *httpapi.Server, method, path string, body any, headers map[string]string) (int, http.Header, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encoding request body: %v", err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr.Code, rr.Header(), rr.Body.Bytes()
}

// The export endpoint hands the selected messages back as one zip of .eml
// files: each entry holds exactly the bytes a single raw export would serve,
// named after the message's subject, and repeated subjects stay distinguishable.
func TestExportMessagesZipsSelectedMessages(t *testing.T) {
	db := testMigratedDB(t)
	cfg := testConfig()
	blobs := testBlobs(t)
	srv, err := httpapi.New(httpapi.Options{DB: db, Config: cfg, Blobs: blobs, Captcha: testCaptcha(t)})
	if err != nil {
		t.Fatalf("building server: %v", err)
	}
	alice := mailUser(t, srv, db, "alice@example.com")

	rawA := []byte("From: a@example.com\r\nSubject: Hello\r\n\r\nfirst")
	rawB := []byte("From: b@example.com\r\nSubject: Hello\r\n\r\nsecond")
	rawC := []byte("From: c@example.com\r\nSubject: Bye\r\n\r\nthird")
	idA := seedMessageWithRaw(t, db, blobs, "alice@example.com", "INBOX", 1, "Hello", rawA)
	idB := seedMessageWithRaw(t, db, blobs, "alice@example.com", "INBOX", 2, "Hello", rawB)
	idC := seedMessageWithRaw(t, db, blobs, "alice@example.com", "INBOX", 3, "Bye", rawC)

	code, hdr, body := doRaw(t, srv, http.MethodPost, "/api/v1/mail/messages/export",
		map[string]any{"ids": []int64{idA, idB, idC}}, alice)
	if code != http.StatusOK {
		t.Fatalf("export = %d %s, want 200", code, body)
	}
	if got := hdr.Get("Content-Type"); got != "application/zip" {
		t.Errorf("content type = %q, want application/zip", got)
	}

	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("reading the export archive: %v", err)
	}
	if len(zr.File) != 3 {
		t.Fatalf("archive holds %d entries, want 3", len(zr.File))
	}
	byName := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("opening %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("reading %s: %v", f.Name, err)
		}
		byName[f.Name] = b
	}
	if !bytes.Equal(byName["Hello.eml"], rawA) {
		t.Errorf("Hello.eml = %q, want the first message's raw bytes", byName["Hello.eml"])
	}
	if !bytes.Equal(byName["Hello-2.eml"], rawB) {
		t.Errorf("the repeated subject got a distinct name holding the second message: %q", byName["Hello-2.eml"])
	}
	if !bytes.Equal(byName["Bye.eml"], rawC) {
		t.Errorf("Bye.eml = %q, want the third message's raw bytes", byName["Bye.eml"])
	}

	// An export of one message is the same archive with one entry, and an empty
	// selection or an over-long one is refused rather than streamed.
	code, _, body = doRaw(t, srv, http.MethodPost, "/api/v1/mail/messages/export",
		map[string]any{"ids": []int64{idC}}, alice)
	if code != http.StatusOK {
		t.Fatalf("single export = %d %s, want 200", code, body)
	}
	zr, err = zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("single export archive = %d entries (err %v), want 1", len(zr.File), err)
	}
	if code, hdr, _ := doRaw(t, srv, http.MethodPost, "/api/v1/mail/messages/export",
		map[string]any{"ids": []int64{}}, alice); code != http.StatusBadRequest {
		t.Errorf("empty export = %d, want 400 (content type %q)", code, hdr.Get("Content-Type"))
	}
	tooMany := make([]int64, 501)
	for i := range tooMany {
		tooMany[i] = idA
	}
	if code, _, _ := doRaw(t, srv, http.MethodPost, "/api/v1/mail/messages/export",
		map[string]any{"ids": tooMany}, alice); code != http.StatusBadRequest {
		t.Errorf("over-long export = %d, want 400", code)
	}
}
