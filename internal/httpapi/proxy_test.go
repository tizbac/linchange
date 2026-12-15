package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/httpapi"
)

// A direct client cannot spoof its address or scheme, while a configured
// reverse proxy's X-Forwarded-For/Proto headers are honoured.
func TestTrustedProxyHeadersAreScopedToConfiguredProxies(t *testing.T) {
	db := testMigratedDB(t)
	seedUser(t, db, "alice@example.com", "local", true, true)
	setPassword(t, db, "alice@example.com", "correct horse battery staple")
	cfg := testConfig()
	cfg.Server.TrustedProxies = []string{"10.0.0.0/8"}
	cfg.Server.HTTPBehindTLSProxy = true
	srv, err := httpapi.New(httpapi.Options{
		DB: db, Config: cfg, Blobs: testBlobs(t), Captcha: testCaptcha(t),
	})
	if err != nil {
		t.Fatalf("building server: %v", err)
	}

	send := func(remoteAddr, xff string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"login":"alice@example.com","password":"wrong password"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", xff)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.RemoteAddr = remoteAddr
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		return rr
	}

	trusted := send("10.1.2.3:4444", "198.51.100.42")
	if trusted.Header().Get("Strict-Transport-Security") == "" {
		t.Error("a TLS-terminating trusted proxy did not produce HSTS")
	}
	var trustedIP string
	if err := db.Get(&trustedIP,
		`SELECT host(ip) FROM auth_ip_attempts WHERE host(ip) = '198.51.100.42'`); err != nil {
		t.Fatalf("trusted proxy X-Forwarded-For was not recorded: %v", err)
	}

	untrusted := send("203.0.113.7:4444", "198.51.100.99")
	if untrusted.Header().Get("Strict-Transport-Security") != "" {
		t.Error("an untrusted peer's X-Forwarded-Proto produced HSTS")
	}
	var untrustedCount, spoofedCount int
	if err := db.Get(&untrustedCount,
		`SELECT count(*) FROM auth_ip_attempts WHERE host(ip) = '203.0.113.7'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Get(&spoofedCount,
		`SELECT count(*) FROM auth_ip_attempts WHERE host(ip) = '198.51.100.99'`); err != nil {
		t.Fatal(err)
	}
	if untrustedCount != 1 || spoofedCount != 0 {
		t.Fatalf("untrusted peer recorded as %d/%d, want its real address only", untrustedCount, spoofedCount)
	}
}
