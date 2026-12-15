package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/linchange/linchange/internal/mail"
)

// The From header must name the account, not only its address. A recipient
// seeing `alice@example.com` with no name is what made webmail mail look
// different from mail sent by every other client.
func TestSentMessageUsesTheSendersDisplayName(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")
	exec(t, db, `UPDATE users SET display_name = 'Alice Example' WHERE address = 'alice@example.com'`)

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
		"to":        []map[string]any{{"address": "bob@example.com"}},
		"subject":   "with a name",
		"text_body": "hello",
	}, headers)
	if code != http.StatusAccepted {
		t.Fatalf("send = %d %v, want 202", code, body)
	}

	raw := sentRaw(t, srv, db, headers, "alice@example.com")
	meta, err := mail.Describe([]byte(raw))
	if err != nil {
		t.Fatalf("the sent message does not parse: %v\n%s", err, raw)
	}
	if meta.FromAddress != "alice@example.com" || meta.FromName != "Alice Example" {
		t.Errorf("From = %q <%q>, want Alice Example <alice@example.com>", meta.FromName, meta.FromAddress)
	}
}

// Sending as a shared mailbox must use the team name, not the name of the
// person who happened to press Send. Only an owner may send as the mailbox:
// the From header is the identity a third party sees.
func TestSentMessageUsesTheSharedMailboxName(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")
	exec(t, db, `UPDATE users SET display_name = 'Alice Example' WHERE address = 'alice@example.com'`)

	seedUser(t, db, "support@example.com", "shared", true, true)
	exec(t, db, `UPDATE users SET display_name = 'Support Team' WHERE address = 'support@example.com'`)
	exec(t, db, `INSERT INTO shared_mailboxes (address, display_name) VALUES ('support@example.com', 'Support Team')`)
	exec(t, db, `INSERT INTO shared_mailbox_grants (shared_address, member_address, level)
		VALUES ('support@example.com', 'alice@example.com', 'owner')`)

	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
		"from":      "support@example.com",
		"to":        []map[string]any{{"address": "bob@example.com"}},
		"subject":   "from the team",
		"text_body": "hello",
	}, headers)
	if code != http.StatusAccepted {
		t.Fatalf("send as shared = %d %v, want 202", code, body)
	}

	raw := sentRaw(t, srv, db, headers, "alice@example.com")
	meta, err := mail.Describe([]byte(raw))
	if err != nil {
		t.Fatalf("the sent message does not parse: %v\n%s", err, raw)
	}
	if meta.FromAddress != "support@example.com" || meta.FromName != "Support Team" {
		t.Errorf("From = %q <%q>, want Support Team <support@example.com>", meta.FromName, meta.FromAddress)
	}
}

// Editor rights alone do not authorize a shared sender. The composer may let an
// editor file messages into the team mailbox, but the From header is the
// identity recipients see, so a lower grant is refused both when the sender is
// named in the body and when the request is routed through the mailbox.
func TestSentAsSharedMailboxNeedsTheOwnerGrant(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	seedUser(t, db, "support@example.com", "shared", true, true)
	exec(t, db, `INSERT INTO shared_mailboxes (address, display_name) VALUES ('support@example.com', 'Support Team')`)
	exec(t, db, `INSERT INTO shared_mailbox_grants (shared_address, member_address, level)
		VALUES ('support@example.com', 'alice@example.com', 'editor')`)

	body := map[string]any{
		"from":      "support@example.com",
		"to":        []map[string]any{{"address": "bob@example.com"}},
		"subject":   "not from the team",
		"text_body": "hello",
	}
	code, resp := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", body, headers)
	if code != http.StatusForbidden {
		t.Fatalf("send as shared with an editor grant = %d %v, want 403", code, resp)
	}
	code, resp = do(t, srv, http.MethodPost,
		"/api/v1/mail/compose/send?owner=support@example.com", body, headers)
	if code != http.StatusForbidden {
		t.Fatalf("send routed through the mailbox with an editor grant = %d %v, want 403", code, resp)
	}

	// The refusal left nothing behind: no queued message.
	var queued int
	if err := db.GetContext(context.Background(), &queued,
		`SELECT count(*) FROM outbox WHERE submitted_by = 'alice@example.com'`); err != nil {
		t.Fatalf("counting the outbox: %v", err)
	}
	if queued != 0 {
		t.Errorf("the refused send queued %d message(s)", queued)
	}
}

// The shared listing reports the policy's own decisions, so the folder picker
// and the sender list render the controls the server would accept — and an open
// mailbox is listed for the mailbox's own domain only.
func TestAccessibleSharedReportsPolicyCapabilities(t *testing.T) {
	db := testMigratedDB(t)
	srv := newServer(t, db)
	headers := mailUser(t, srv, db, "alice@example.com")

	// A team mailbox alice can edit but not send as.
	seedUser(t, db, "team@example.com", "shared", true, true)
	exec(t, db, `INSERT INTO shared_mailboxes (address, display_name) VALUES ('team@example.com', 'Team')`)
	exec(t, db, `INSERT INTO shared_mailbox_grants (shared_address, member_address, level)
		VALUES ('team@example.com', 'alice@example.com', 'editor')`)

	// An open mailbox in alice's domain, and one opened to another domain.
	seedUser(t, db, "open@example.com", "shared", true, true)
	exec(t, db, `INSERT INTO shared_mailboxes (address, display_name, open_access)
		VALUES ('open@example.com', 'Open', true)`)
	seedUser(t, db, "open@elsewhere.test", "shared", true, true)
	exec(t, db, `INSERT INTO shared_mailboxes (address, display_name, open_access)
		VALUES ('open@elsewhere.test', 'Open elsewhere', true)`)

	listShared := func() map[string]map[string]any {
		t.Helper()
		code, body := do(t, srv, http.MethodGet, "/api/v1/mail/shared", nil, headers)
		if code != http.StatusOK {
			t.Fatalf("listing shared = %d %v, want 200", code, body)
		}
		items, _ := body["shared"].([]any)
		out := map[string]map[string]any{}
		for _, item := range items {
			row, _ := item.(map[string]any)
			out[str(row, "address")] = row
		}
		return out
	}

	shared := listShared()
	if len(shared) != 2 {
		t.Fatalf("shared = %v, want the granted mailbox and the same-domain open one only", shared)
	}

	team := shared["team@example.com"]
	if team == nil {
		t.Fatalf("team@example.com missing from %v", shared)
	}
	if team["level"] != "editor" {
		t.Errorf("team level = %v, want editor", team["level"])
	}
	if team["can_read"] != true || team["can_manage_folders"] != true {
		t.Errorf("team capabilities = %v/%v, want read and manage", team["can_read"], team["can_manage_folders"])
	}
	if team["can_send_as"] != false {
		t.Errorf("an editor was offered as a shared sender: %v", team)
	}
	if team["writable"] != true {
		t.Errorf("team writable = %v, want true for existing clients", team["writable"])
	}

	openBox := shared["open@example.com"]
	if openBox == nil {
		t.Fatalf("open@example.com missing from %v", shared)
	}
	if openBox["level"] != "read" {
		t.Errorf("open level = %v, want the read role", openBox["level"])
	}
	if openBox["can_read"] != true || openBox["can_manage_folders"] != false || openBox["can_send_as"] != false {
		t.Errorf("open capabilities = %v", openBox)
	}
	if openBox["writable"] != false {
		t.Errorf("an open mailbox was listed writable: %v", openBox)
	}

	// An owner grant adds the send-as action and nothing else changes.
	exec(t, db, `UPDATE shared_mailbox_grants SET level = 'owner'
		WHERE shared_address = 'team@example.com' AND member_address = 'alice@example.com'`)
	shared = listShared()
	team = shared["team@example.com"]
	if team["level"] != "owner" || team["can_send_as"] != true {
		t.Errorf("after the owner grant: %v", team)
	}
	if team["can_read"] != true || team["can_manage_folders"] != true {
		t.Errorf("an owner lost an action: %v", team)
	}
}
