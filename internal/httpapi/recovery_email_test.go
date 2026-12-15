package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/httpapi"
)

// Changing the recovery address needs the current password and is not trusted
// for reset/invitation delivery until the new address verifies.
func TestRecoveryEmailRequiresPasswordAndVerification(t *testing.T) {
	db := testMigratedDB(t)
	blobs := testBlobs(t)
	srv, err := httpapi.New(httpapi.Options{
		DB: db, Config: testConfig(), Blobs: blobs, Captcha: testCaptcha(t),
	})
	if err != nil {
		t.Fatalf("building server: %v", err)
	}
	_, admin := seedAdmin(t, srv, db)
	seedUser(t, db, "bob@example.com", "local", true, true)
	setPassword(t, db, "bob@example.com", "correct horse battery staple")
	bob := adminToken(t, srv, "bob@example.com")

	// Missing or wrong password does not queue anything.
	if code, body := do(t, srv, http.MethodPut, "/api/v1/profile/recovery-email",
		map[string]string{"email": "bob@personal.example"}, bob); code != http.StatusBadRequest {
		t.Fatalf("recovery email without password = %d %v, want 400", code, body)
	}
	if code, body := do(t, srv, http.MethodPut, "/api/v1/profile/recovery-email",
		map[string]string{"email": "bob@personal.example", "current_password": "wrong"}, bob); code != http.StatusBadRequest {
		t.Fatalf("recovery email with wrong password = %d %v, want 400", code, body)
	}

	code, body := do(t, srv, http.MethodPut, "/api/v1/profile/recovery-email",
		map[string]string{"email": "bob@personal.example", "current_password": "correct horse battery staple"}, bob)
	if code != http.StatusAccepted {
		t.Fatalf("saving a new recovery email = %d %v, want 202", code, body)
	}
	var verified bool
	if err := db.Get(&verified, `
		SELECT verified_at IS NOT NULL FROM user_secondary_emails
		WHERE address = 'bob@example.com' AND email = 'bob@personal.example'`); err != nil {
		t.Fatalf("reading secondary email: %v", err)
	}
	if verified {
		t.Fatal("an address was marked verified before its token was redeemed")
	}

	// An admin invitation may only use a verified address.
	if code, body := do(t, srv, http.MethodPost,
		"/api/v1/admin/users/bob@example.com/invite", map[string]any{}, admin); code != http.StatusBadRequest {
		t.Fatalf("invite before verification = %d %v, want 400", code, body)
	}

	messages := queuedMessages(t, db, blobs)
	if len(messages) != 1 {
		t.Fatalf("queued verification messages = %d, want 1", len(messages))
	}
	match := regexp.MustCompile(`verify-email\?token=([A-Za-z0-9_-]+)`).FindStringSubmatch(decodeQP(messages[0].raw))
	if match == nil {
		t.Fatalf("verification email has no link:\n%s", messages[0].raw)
	}
	token := match[1]

	req := httptest.NewRequest(http.MethodGet, "/verify-email?token="+token, nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("verification landing page = %d %s, want 200", rr.Code, rr.Body.String())
	}
	if err := db.Get(&verified, `
		SELECT verified_at IS NOT NULL FROM user_secondary_emails
		WHERE address = 'bob@example.com' AND email = 'bob@personal.example'`); err != nil {
		t.Fatal(err)
	}
	if !verified {
		t.Fatal("redeeming the verification token did not verify the address")
	}

	// The same token cannot be replayed.
	req = httptest.NewRequest(http.MethodGet, "/verify-email?token="+token, nil)
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("replayed verification link = %d, want 400", rr.Code)
	}

	// Now the invitation can go to the verified address.
	code, body = do(t, srv, http.MethodPost,
		"/api/v1/admin/users/bob@example.com/invite", map[string]any{}, admin)
	if code != http.StatusAccepted {
		t.Fatalf("invite after verification = %d %v, want 202", code, body)
	}
	if got, _ := body["sent_to"].(string); got != "bob@personal.example" {
		t.Errorf("sent_to = %q, want bob@personal.example", got)
	}
	if !strings.Contains(decodeQP(messages[0].raw), "verify-email?token=") {
		t.Error("verification message did not carry the verification link")
	}
}
