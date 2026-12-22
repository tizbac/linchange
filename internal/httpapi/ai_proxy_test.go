package httpapi_test

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/httpapi"
)

// localProviderIP is a non-loopback address of the machine the tests run on:
// the guarded dial refuses loopback by design, so a forwarding test that
// actually completes needs an address of its own, and this one is bound only
// when the host has it.
const localProviderIP = "10.254.251.96"

// startProviderOnLocalIP binds a fake provider on a port of the machine's own
// non-loopback address. It skips when the address is not there (a laptop on a
// hotel network), because the alternative would be testing the guards with no
// forwarding at all.
func startProviderOnLocalIP(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	ln, err := net.Listen("tcp", localProviderIP+":0")
	if err != nil {
		t.Skipf("no non-loopback address to forward to: %v", err)
	}
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: handler}}
	srv.Start()
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("splitting the provider's address: %v", err)
	}
	return port
}

// allowProxyHost adds one entry to the deployment's allowlist through the
// admin API, so a forwarding test runs against what an administrator would
// have set up.
func allowProxyHost(t *testing.T, srv *httpapi.Server, admin map[string]string, entry string) {
	t.Helper()
	code, body := do(t, srv, http.MethodPost, "/api/v1/admin/ai/proxy-hosts",
		map[string]any{"entry": entry}, admin)
	if code != http.StatusCreated {
		t.Fatalf("allowing %q = %d %v, want 201", entry, code, body)
	}
}

// The forward is an authenticated endpoint: it carries a session's powers
// (the server's own network), so no one without a token may reach it.
func TestAIProxyRequiresAuth(t *testing.T) {
	srv := newServer(t, testMigratedDB(t))
	code, _ := do(t, srv, http.MethodPost, "/api/v1/ai/proxy", map[string]any{
		"provider": "openai", "baseUrl": "https://api.openai.com/v1",
		"request": map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
	}, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("proxy without a token = %d, want 401", code)
	}
}

// The door's refusals: an endpoint that is not on the deployment's list, and
// a request that is not a completion, are both said no to before anything is
// sent anywhere.
func TestAIProxyRefusesUnlistedAndMalformed(t *testing.T) {
	srv, db := newAdminServer(t)
	alice := mailUser(t, srv, db, "proxy-door@example.com")

	completion := map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
	cases := []struct {
		name string
		body map[string]any
	}{
		{"loopback literal", map[string]any{"provider": "openai", "baseUrl": "http://127.0.0.1:9000/v1", "request": completion}},
		{"metadata literal", map[string]any{"provider": "openai", "baseUrl": "http://169.254.169.254/v1", "request": completion}},
		{"unlisted literal", map[string]any{"provider": "openai", "baseUrl": "http://198.51.100.1/v1", "request": completion}},
		{"no model", map[string]any{"provider": "openai", "baseUrl": "http://10.0.0.1/v1", "request": map[string]any{"messages": completion["messages"]}}},
		{"bad provider", map[string]any{"provider": "gemini", "baseUrl": "https://api.openai.com/v1", "request": completion}},
	}
	for _, c := range cases {
		code, body := do(t, srv, http.MethodPost, "/api/v1/ai/proxy", c.body, alice)
		if code != http.StatusBadRequest {
			t.Errorf("%s = %d %v, want 400", c.name, code, body)
		}
	}

	// A hostname no entry carries passes the door — the address it resolves to
	// is judged at the dial — and fails there with the guards' refusal, not a
	// 400: nothing was refused by shape.
	code, body := do(t, srv, http.MethodPost, "/api/v1/ai/proxy", map[string]any{
		"provider": "openai", "baseUrl": "https://unlisted-provider.invalid/v1", "request": completion,
	}, alice)
	if code != http.StatusBadGateway {
		t.Errorf("unresolvable hostname = %d %v, want 502", code, body)
	}
}

// The loopback guard is unconditional: even an entry the administrator added
// cannot make the server dial its own machine. "localhost" is a hostname the
// entry validation allows, and it resolves to the loopback — where the dial
// refuses it.
func TestAIProxyNeverDialsLoopback(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "proxy-loop@example.com")

	allowProxyHost(t, srv, admin, "localhost")

	code, body := do(t, srv, http.MethodPost, "/api/v1/ai/proxy", map[string]any{
		"provider": "openai", "baseUrl": "http://localhost:9/v1",
		"request": map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
	}, alice)
	if code != http.StatusBadGateway {
		t.Fatalf("loopback forward = %d %v, want 502", code, body)
	}
	if !strings.Contains(fmt.Sprint(body), "not reachable") {
		t.Errorf("refusal does not say why: %v", body)
	}
}

// The whole path: a completion forwarded to a real provider on the machine's
// own non-loopback address, allowed by the deployment's list, streams back
// exactly as the provider sent it — with the key the caller brought, and
// nothing of the caller's session.
func TestAIProxyForwardsCompletion(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "proxy-forward@example.com")

	var gotAuth, gotPath, gotBody string
	port := startProviderOnLocalIP(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		gotBody = string(buf[:n])
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ciao\"}}]}\n\ndata: [DONE]\n\n")
	})
	allowProxyHost(t, srv, admin, localProviderIP)

	rr := postRaw(t, srv, "/api/v1/ai/proxy", `{
		"provider": "openai",
		"baseUrl": "`+fmt.Sprintf("http://%s:%s/v1", localProviderIP, port)+`",
		"apiKey": "sk-self-hosted",
		"request": {"model": "deepseek", "messages": [{"role": "user", "content": "ciao"}]}
	}`, alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("forward = %d %s, want 200", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "ciao") {
		t.Errorf("stream lost the answer: %q", rr.Body.String())
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("forwarded path = %q", gotPath)
	}
	if gotAuth != "Bearer sk-self-hosted" {
		t.Errorf("forwarded auth = %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"deepseek"`) || !strings.Contains(gotBody, "ciao") {
		t.Errorf("forwarded body lost the request: %q", gotBody)
	}
}

// A keyless endpoint sends no Authorization at all — the self-hosted server on
// a private network answers without one, and the proxy sends none.
func TestAIProxyForwardsKeyless(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "proxy-keyless@example.com")

	var hadAuth bool
	port := startProviderOnLocalIP(t, func(w http.ResponseWriter, r *http.Request) {
		hadAuth = r.Header.Get("Authorization") != ""
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	})
	allowProxyHost(t, srv, admin, localProviderIP)

	code, _ := do(t, srv, http.MethodPost, "/api/v1/ai/proxy", map[string]any{
		"provider": "openai",
		"baseUrl":  fmt.Sprintf("http://%s:%s/v1", localProviderIP, port),
		"request":  map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
	}, alice)
	if code != http.StatusOK {
		t.Fatalf("keyless forward = %d, want 200", code)
	}
	if hadAuth {
		t.Error("a keyless endpoint got an Authorization header")
	}
}

// The provider's own failure passes through as it came: a 401 from the endpoint
// is a 401 the user must see, not a generic 502 from the forward.
func TestAIProxyPassesProviderFailureThrough(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "proxy-401@example.com")

	port := startProviderOnLocalIP(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid api key"}}`)
	})
	allowProxyHost(t, srv, admin, localProviderIP)

	code, body := do(t, srv, http.MethodPost, "/api/v1/ai/proxy", map[string]any{
		"provider": "openai",
		"baseUrl":  fmt.Sprintf("http://%s:%s/v1", localProviderIP, port),
		"apiKey":   "sk-wrong",
		"request":  map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
	}, alice)
	if code != http.StatusUnauthorized {
		t.Fatalf("provider 401 = %d, want 401", code)
	}
	if !strings.Contains(fmt.Sprint(body), "invalid api key") {
		t.Errorf("provider's message lost: %v", body)
	}
}

// A redirect is not followed: an allowed address must not become a forbidden
// one through a 30x. The last response goes back as it is.
func TestAIProxyDoesNotFollowRedirects(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "proxy-redirect@example.com")

	var followed bool
	port := startProviderOnLocalIP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		followed = true
		w.WriteHeader(http.StatusOK)
	})
	allowProxyHost(t, srv, admin, localProviderIP)

	code, _ := do(t, srv, http.MethodPost, "/api/v1/ai/proxy", map[string]any{
		"provider": "openai",
		"baseUrl":  fmt.Sprintf("http://%s:%s/v1", localProviderIP, port),
		"request":  map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
	}, alice)
	if code != http.StatusFound {
		t.Fatalf("redirect = %d, want 302 passed through", code)
	}
	if followed {
		t.Error("the proxy followed the redirect")
	}
}

// The allowlist is the deployment's own configuration: an administrator reads,
// adds and removes it, and no one else may touch it.
func TestAIPProxyHostsAdministration(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "proxy-admin@example.com")

	// Without a token, and without the administering power, the list is closed.
	code, _ := do(t, srv, http.MethodGet, "/api/v1/admin/ai/proxy-hosts", nil, nil)
	if code != http.StatusUnauthorized {
		t.Errorf("list without a token = %d, want 401", code)
	}
	code, _ = do(t, srv, http.MethodGet, "/api/v1/admin/ai/proxy-hosts", nil, alice)
	if code != http.StatusForbidden {
		t.Errorf("list as a member = %d, want 403", code)
	}

	// The major providers are allowed out of the box.
	code, body := do(t, srv, http.MethodGet, "/api/v1/admin/ai/proxy-hosts", nil, admin)
	if code != http.StatusOK {
		t.Fatalf("list = %d, want 200", code)
	}
	entries, _ := body["hosts"].([]any)
	found := map[string]bool{}
	for _, e := range entries {
		m, _ := e.(map[string]any)
		found[str(m, "entry")] = true
	}
	for _, want := range []string{"api.openai.com", "api.anthropic.com"} {
		if !found[want] {
			t.Errorf("%s not seeded", want)
		}
	}

	// An administrator adds, and the entry comes back canonicalized.
	code, body = do(t, srv, http.MethodPost, "/api/v1/admin/ai/proxy-hosts",
		map[string]any{"entry": "  Gateway.Internal.Example  "}, admin)
	if code != http.StatusCreated || str(body, "entry") != "gateway.internal.example" {
		t.Fatalf("add = %d %v, want 201 canonicalized", code, body)
	}
	id := int64(num(body, "id"))

	// What is not an address, or names somewhere the proxy never goes, is
	// refused at the door.
	for _, bad := range []string{"http://10.0.0.1/v1", "10.0.0.1:443", "127.0.0.1", "169.254.0.0/16", "not an address"} {
		code, _ := do(t, srv, http.MethodPost, "/api/v1/admin/ai/proxy-hosts",
			map[string]any{"entry": bad}, admin)
		if code != http.StatusBadRequest {
			t.Errorf("add %q = %d, want 400", bad, code)
		}
	}

	// And removes it again.
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/admin/ai/proxy-hosts/%d", id), nil, admin)
	if code != http.StatusNoContent {
		t.Errorf("remove = %d, want 204", code)
	}
	code, _ = do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/admin/ai/proxy-hosts/%d", id), nil, admin)
	if code != http.StatusNotFound {
		t.Errorf("remove twice = %d, want 404", code)
	}
}
