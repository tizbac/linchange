package httpapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/httpapi"
)

// sseEvent is one server-sent event of the chat stream, as the test reads it.
type sseEvent struct {
	Event string
	Data  string
}

// parseSSE splits a recorded SSE body into its events.
func parseSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var out []sseEvent
	for _, block := range strings.Split(body, "\n\n") {
		var ev sseEvent
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.Event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.Data = strings.TrimPrefix(line, "data: ")
			}
		}
		if ev.Event != "" || ev.Data != "" {
			out = append(out, ev)
		}
	}
	return out
}

// postRaw issues a chat request with the given JSON payload and returns the
// recorded response, for the endpoint that streams rather than answers JSON.
func postRaw(t *testing.T, srv *httpapi.Server, path, payload string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

// createChat starts a conversation through the API and returns its id.
func createChat(t *testing.T, srv *httpapi.Server, headers map[string]string, payload map[string]any) int64 {
	t.Helper()
	code, body := do(t, srv, http.MethodPost, "/api/v1/ai/chats", payload, headers)
	if code != http.StatusCreated {
		t.Fatalf("creating the chat = %d %v, want 201", code, body)
	}
	return num(body, "id")
}

// startLocalAIProvider binds a fake provider on the machine's non-loopback
// address and adds that address to the deployment allowlist, returning the
// base URL an organization config can point at.
func startLocalAIProvider(t *testing.T, srv *httpapi.Server, admin map[string]string, handler http.HandlerFunc) string {
	t.Helper()
	port := startProviderOnLocalIP(t, handler)
	allowProxyHost(t, srv, admin, localProviderIP)
	return fmt.Sprintf("http://%s:%s", localProviderIP, port)
}

// The configuration is the organization's secret-adjacent setting: an
// administrator writes it, members may read that it exists, nobody — not even
// the administrator through the API — can read the key back.
func TestAIConfigAdministration(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "AI Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the organization = %d %v, want 201", code, wg)
	}
	wgID := int64(num(wg, "id"))

	// Alice belongs to the organization through her domain, the way the
	// directory resolves membership: no explicit row is needed.
	path := fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", wgID)

	// Before it is configured: an honest "nothing here", not an error.
	code, body := do(t, srv, http.MethodGet, path, nil, admin)
	if code != http.StatusOK {
		t.Fatalf("reading the unset configuration = %d %v, want 200", code, body)
	}
	if configured, _ := body["configured"].(bool); configured {
		t.Errorf("unset configuration = %v, want configured false", body)
	}

	// A member may not write it.
	code, _ = do(t, srv, http.MethodPut, path, map[string]any{
		"provider": "openai", "model": "gpt-test", "apiKey": "sk-member",
	}, alice)
	if code != http.StatusForbidden {
		t.Errorf("a member writing the configuration = %d, want 403", code)
	}

	// The administrator writes it — with a key, which comes back as a fact
	// ("hasKey") and never as a value. The embedding model rides along: the
	// organization may embed its members' mail with its own model.
	code, body = do(t, srv, http.MethodPut, path, map[string]any{
		"provider":       "openai",
		"baseUrl":        "https://proxy.example.test/v1",
		"model":          "gpt-test",
		"apiKey":         "sk-secret-1",
		"embeddingModel": "our-embedding-model",
	}, admin)
	if code != http.StatusOK {
		t.Fatalf("writing the configuration = %d %v, want 200", code, body)
	}
	if _, leaked := body["apiKey"]; leaked {
		t.Errorf("the write response carries apiKey: %v", body)
	}
	if hasKey, _ := body["hasKey"].(bool); !hasKey {
		t.Errorf("hasKey = %v, want true", body["hasKey"])
	}
	if body["embeddingModel"] != "our-embedding-model" {
		t.Errorf("embeddingModel = %v, want the one written", body["embeddingModel"])
	}

	code, body = do(t, srv, http.MethodGet, path, nil, admin)
	if code != http.StatusOK {
		t.Fatalf("reading the configuration = %d %v, want 200", code, body)
	}
	if _, leaked := body["apiKey"]; leaked {
		t.Errorf("the read response carries apiKey: %v", body)
	}
	if body["model"] != "gpt-test" || body["provider"] != "openai" {
		t.Errorf("configuration = %v, want what was written", body)
	}

	// A member reads that the organization has the assistant, without the key.
	code, body = do(t, srv, http.MethodGet, path, nil, alice)
	if code != http.StatusOK {
		t.Fatalf("a member reading the configuration = %d %v, want 200", code, body)
	}
	if _, leaked := body["apiKey"]; leaked {
		t.Errorf("the member's response carries apiKey: %v", body)
	}

	// The status the composer asks before the first message: configured, with
	// the provider and the model, the layer that answered, and the AI-search
	// state — and no key.
	code, body = do(t, srv, http.MethodGet, "/api/v1/ai/status", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("status = %d %v, want 200", code, body)
	}
	if configured, _ := body["configured"].(bool); !configured {
		t.Errorf("status = %v, want configured true", body)
	}
	if body["provider"] != "openai" || body["model"] != "gpt-test" {
		t.Errorf("status = %v, want the configured provider and model", body)
	}
	if body["source"] != "organization" {
		t.Errorf("status source = %v, want the organization layer", body["source"])
	}
	search, _ := body["search"].(map[string]any)
	if search == nil {
		t.Errorf("status = %v, want an AI-search section", body)
	} else if enabled, _ := search["enabled"].(bool); enabled {
		t.Errorf("search = %v, want disabled on a server without embeddings", search)
	}
	if _, leaked := body["apiKey"]; leaked {
		t.Errorf("the status carries apiKey: %v", body)
	}

	// Replacing the configuration without a key keeps the stored one.
	code, body = do(t, srv, http.MethodPut, path, map[string]any{
		"provider": "anthropic", "model": "claude-test",
	}, admin)
	if code != http.StatusOK {
		t.Fatalf("replacing without a key = %d %v, want 200", code, body)
	}
	if hasKey, _ := body["hasKey"].(bool); !hasKey {
		t.Errorf("hasKey after a keyless replace = %v, want the stored key kept", body["hasKey"])
	}

	// An OpenAI-compatible endpoint may need no key at all: a self-hosted
	// server on a private network is a configuration, stored keyless.
	code, wg2 := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Bare Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the second organization = %d %v", code, wg2)
	}
	otherPath := fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", int64(num(wg2, "id")))
	if code, body := do(t, srv, http.MethodPut, otherPath, map[string]any{
		"provider": "openai", "model": "gpt-test",
	}, admin); code != http.StatusOK {
		t.Errorf("writing keyless openai = %d %v, want 200", code, body)
	} else if hasKey, _ := body["hasKey"].(bool); hasKey {
		t.Errorf("hasKey on a keyless configuration = %v, want false", body)
	}

	// The Anthropic API always needs a key: a configuration with none is
	// refused.
	if code, body := do(t, srv, http.MethodPut, otherPath, map[string]any{
		"provider": "anthropic", "model": "claude-test",
	}, admin); code != http.StatusBadRequest {
		t.Errorf("writing anthropic without any key = %d %v, want 400", code, body)
	}

	// Deleting removes it, and deleting again is not an error.
	if code, _ := do(t, srv, http.MethodDelete, path, nil, admin); code != http.StatusNoContent {
		t.Errorf("deleting the configuration = %d, want 204", code)
	}
	if code, _ := do(t, srv, http.MethodDelete, path, nil, admin); code != http.StatusNoContent {
		t.Errorf("deleting again = %d, want 204", code)
	}
}

// An organization administrator may not configure a blocked endpoint, and a
// hostname that resolves to loopback is still refused at dial time even when
// the deployment allowlist names the host. This is the SSRF boundary for the
// server-side assistant.
func TestAIConfigRefusesBlockedEndpointsAndGuardsDial(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Guarded Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the organization = %d %v, want 201", code, wg)
	}
	configPath := fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", int64(num(wg, "id")))

	for _, blocked := range []string{
		"http://127.0.0.1:9000/v1",
		"http://169.254.169.254/latest",
		"http://[::1]:9000/v1",
		"ftp://api.openai.com/v1",
	} {
		code, body := do(t, srv, http.MethodPut, configPath, map[string]any{
			"provider": "openai", "baseUrl": blocked, "model": "fake",
		}, admin)
		if code != http.StatusBadRequest {
			t.Errorf("configuring blocked endpoint %q = %d %v, want 400", blocked, code, body)
		}
	}

	// localhost passes the shape check, and the administrator can even be
	// named in the deployment allowlist. The dial guard still refuses the
	// loopback address, and the local server never receives a request.
	var hit bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(provider.Close)
	allowProxyHost(t, srv, admin, "localhost")
	port := strings.TrimPrefix(provider.URL, "http://127.0.0.1:")
	code, body := do(t, srv, http.MethodPut, configPath, map[string]any{
		"provider": "openai",
		"baseUrl":  "http://localhost:" + port + "/v1",
		"model":    "fake",
	}, admin)
	if code != http.StatusOK {
		t.Fatalf("configuring localhost = %d %v, want 200 before the dial guard", code, body)
	}

	chatID := createChat(t, srv, alice, map[string]any{})
	rr := postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"prompt":"hello"}`, chatID), alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("chat = %d %s, want 200 SSE stream", rr.Code, rr.Body.String())
	}
	var refusal string
	for _, ev := range parseSSE(t, rr.Body.String()) {
		if ev.Event == "error" {
			var payload map[string]string
			_ = json.Unmarshal([]byte(ev.Data), &payload)
			refusal = payload["message"]
		}
	}
	if refusal == "" || !strings.Contains(refusal, "not reachable") {
		t.Errorf("chat error event = %q, want the dial guard's refusal; body=%s", refusal, rr.Body.String())
	}
	if hit {
		t.Error("the loopback provider received a request")
	}
}

// Without a configuration the chat endpoint says so with a 409, which is a
// state the UI can offer to fix, not a server error. The status endpoint
// answers the same question before the first message, without a secret.
func TestAIChatRequiresAConfiguration(t *testing.T) {
	srv, db := newAdminServer(t)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodGet, "/api/v1/ai/status", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("status = %d %v, want 200", code, body)
	}
	if configured, _ := body["configured"].(bool); configured {
		t.Errorf("status = %v, want configured false", body)
	}

	rr := postRaw(t, srv, "/api/v1/ai/chat", `{"chat_id":1,"prompt":"hi"}`, alice)
	if rr.Code != http.StatusConflict {
		t.Errorf("chat without a configuration = %d %s, want 409", rr.Code, rr.Body.String())
	}
	if code, _ := do(t, srv, http.MethodPost, "/api/v1/ai/chat",
		map[string]any{"chat_id": 1, "prompt": "hi"}, nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous chat = %d, want 401", code)
	}
	if code, _ := do(t, srv, http.MethodGet, "/api/v1/ai/status", nil, nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous status = %d, want 401", code)
	}
}

// The leg protocol, end to end, against a fake provider: the user's message is
// stored and streamed as a tool call the server never runs; the chat keeps the
// call; the browser's tool result comes back as the next leg, stored as a tool
// row and given to the provider; the answer streams and the leg ends with no
// calls left.
func TestAIChatLegFlowRunsToolsInBrowser(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	seedMessage(t, db, "alice@example.com", "INBOX", 1, nil)

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Chat Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the organization = %d %v, want 201", code, wg)
	}
	wgID := int64(num(wg, "id"))

	// The fake provider: the first leg asks for a search, the one that carries
	// the browser's tool result answers. It also records what it was given, so
	// the conversation the server fed it can be asserted.
	var (
		rounds     int
		authSeen   string
		toolSeen   bool
		sawHistory []string
	)
	providerURL := startLocalAIProvider(t, srv, admin, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rounds++
		authSeen = r.Header.Get("Authorization")
		var sent struct {
			Messages []struct {
				Role       string `json:"role"`
				ToolCallID string `json:"tool_call_id"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &sent); err == nil {
			for _, m := range sent.Messages {
				sawHistory = append(sawHistory, m.Role)
				if m.Role == "tool" && m.ToolCallID == "call_1" {
					toolSeen = true
				}
			}
		}
		if toolSeen {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w,
				"data: {\"choices\":[{\"delta\":{\"content\":\"Found your mail.\"}}]}\n\n"+
					"data: [DONE]\n\n")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w,
			"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"search_mail\",\"arguments\":\"{\\\"query\\\":\\\"subject\\\"}\"}}]}}]}\n\n"+
				"data: [DONE]\n\n")
	})

	configPath := fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", wgID)
	if code, _ := do(t, srv, http.MethodPut, configPath, map[string]any{
		"provider": "openai",
		"baseUrl":  providerURL,
		"model":    "fake-model",
		"apiKey":   "sk-fake",
	}, admin); code != http.StatusOK {
		t.Fatalf("configuring the assistant = %d", code)
	}

	// The conversation is stored before it is spoken: a chat, then its legs.
	chatID := createChat(t, srv, alice, map[string]any{})

	// Leg one: the prompt streams a tool call and ends saying so. No tool
	// runs on the server — there is no tool_result event, ever.
	rr := postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"prompt":"find the invoice"}`, chatID), alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("chat = %d %s, want 200", rr.Code, rr.Body.String())
	}
	events := parseSSE(t, rr.Body.String())
	var kinds []string
	var doneCalls float64 = -1
	for _, ev := range events {
		kinds = append(kinds, ev.Event)
		if ev.Event == "done" {
			var d struct {
				ToolCalls float64 `json:"tool_calls"`
			}
			json.Unmarshal([]byte(ev.Data), &d)
			doneCalls = d.ToolCalls
		}
	}
	if strings.Join(kinds, ",") != "tool_call,done" {
		t.Errorf("events = %v, want tool_call,done — the server runs no tools", kinds)
	}
	if doneCalls != 1 {
		t.Errorf("done says %v calls, want 1 for the browser", doneCalls)
	}

	// The chat holds the leg: the user's message, the assistant's call with no
	// result yet.
	code, body := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/ai/chats/%d", chatID), nil, alice)
	if code != http.StatusOK {
		t.Fatalf("reading the chat = %d %v, want 200", code, body)
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want the user's and the assistant's", len(msgs))
	}

	// Leg two: the browser ran search_mail against its own session and posts
	// the result. The provider is given the whole stored conversation — the
	// tool row and its call id included.
	rr = postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"tool_results":[{"call_id":"call_1","name":"search_mail","content":"[12] a subject"}]}`, chatID),
		alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("second leg = %d %s, want 200", rr.Code, rr.Body.String())
	}
	events = parseSSE(t, rr.Body.String())
	var answer strings.Builder
	kinds = nil
	for _, ev := range events {
		kinds = append(kinds, ev.Event)
		if ev.Event == "delta" {
			var d struct{ Text string }
			json.Unmarshal([]byte(ev.Data), &d)
			answer.WriteString(d.Text)
		}
	}
	if strings.Join(kinds, ",") != "delta,done" {
		t.Errorf("events = %v, want delta,done", kinds)
	}
	if answer.String() != "Found your mail." {
		t.Errorf("answer = %q, want the provider's text", answer.String())
	}
	if rounds != 2 || !toolSeen {
		t.Errorf("provider rounds = %d (tool result seen: %v), want 2 with the browser's result", rounds, toolSeen)
	}
	if authSeen != "Bearer sk-fake" {
		t.Errorf("Authorization = %q, want the configured key", authSeen)
	}
	wantHistory := "user,assistant,tool"
	if strings.Join(sawHistory[len(sawHistory)-3:], ",") != wantHistory {
		t.Errorf("history tail = %v, want %s", sawHistory, wantHistory)
	}

	// The chat holds the whole conversation now, and the view folds the tool's
	// answer into the call that asked for it.
	code, body = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/ai/chats/%d", chatID), nil, alice)
	if code != http.StatusOK {
		t.Fatalf("reading the chat = %d %v, want 200", code, body)
	}
	msgs, _ = body["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want the tool turn folded into the call", len(msgs))
	}

	// The stored rows are the conversation: the second leg's answer is written
	// into its own row, not only streamed.
	var answers []string
	rows, rerr := db.Queryx(`SELECT content FROM ai_chat_messages WHERE chat_id = $1 AND role = 'assistant' ORDER BY id`, chatID)
	if rerr != nil {
		t.Fatalf("reading the stored rows: %v", rerr)
	}
	for rows.Next() {
		var c string
		rows.Scan(&c)
		answers = append(answers, c)
	}
	rows.Close()
	if len(answers) != 2 {
		t.Fatalf("assistant rows = %d, want one per leg", len(answers))
	}
	if answers[1] != "Found your mail." {
		t.Errorf("second leg's row = %q, want the streamed answer stored in it", answers[1])
	}
}

// The round bound holds across the whole conversation, not one stream: a chat
// that already used its rounds refuses the next leg instead of asking the
// provider again.
func TestAIChatRoundBoundSpansLegs(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Bound Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the organization = %d %v, want 201", code, wg)
	}
	providerURL := startLocalAIProvider(t, srv, admin, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: [DONE]\n\n")
	})
	if code, _ := do(t, srv, http.MethodPut,
		fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", int64(num(wg, "id"))), map[string]any{
			"provider": "openai", "baseUrl": providerURL, "model": "fake", "apiKey": "sk",
		}, admin); code != http.StatusOK {
		t.Fatalf("configuring = %d", code)
	}

	chatID := createChat(t, srv, alice, map[string]any{})
	// Twelve past tool rounds, however they got there — the count is over the
	// stored rows, not over one stream.
	for i := 0; i < 12; i++ {
		db.MustExec(`INSERT INTO ai_chat_messages (chat_id, role, tool_calls) VALUES ($1, 'assistant', $2)`,
			chatID, `[{"id":"c","name":"list_mail","arguments":"{}"}]`)
		db.MustExec(`INSERT INTO ai_chat_messages (chat_id, role, content, tool_call_id, tool_name) VALUES ($1, 'tool', 'x', 'c', 'list_mail')`,
			chatID)
	}

	rr := postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"prompt":"one more"}`, chatID), alice)
	if rr.Code != http.StatusConflict {
		t.Errorf("over the bound = %d %s, want 409", rr.Code, rr.Body.String())
	}
}

// The chat endpoint stores no conversation it was not given one: chat_id is
// required, the chat must be the caller's, and the prompt must be there.
func TestAIChatValidatesItsInput(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Validate Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the organization = %d %v, want 201", code, wg)
	}
	providerURL := startLocalAIProvider(t, srv, admin, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: [DONE]\n\n")
	})
	if code, _ := do(t, srv, http.MethodPut,
		fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", int64(num(wg, "id"))), map[string]any{
			"provider": "openai", "baseUrl": providerURL, "model": "fake", "apiKey": "sk",
		}, admin); code != http.StatusOK {
		t.Fatalf("configuring = %d", code)
	}

	// No chat: the conversation is stored, so there is nothing to stream into.
	if rr := postRaw(t, srv, "/api/v1/ai/chat", `{"prompt":"hi"}`, alice); rr.Code != http.StatusBadRequest {
		t.Errorf("chat without an id = %d, want 400", rr.Code)
	}
	// Somebody else's chat: not found, not a leak.
	chatID := createChat(t, srv, alice, map[string]any{})
	if rr := postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"prompt":"hi"}`, chatID), bob); rr.Code != http.StatusNotFound {
		t.Errorf("someone else's chat = %d, want 404", rr.Code)
	}
	// An empty prompt is not a message.
	if rr := postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"prompt":"   "}`, chatID), alice); rr.Code != http.StatusBadRequest {
		t.Errorf("empty prompt = %d, want 400", rr.Code)
	}
}

// The context message is the mail the composer is tied to: it arrives in the
// system prompt, and a tie that cannot be read is refused rather than silently
// dropped.
func TestAIChatContextMessage(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	// A real message, through the send endpoint, so it carries a blob the
	// reader can parse: the assistant is tied to messages, not to rows.
	code, body := do(t, srv, http.MethodPost, "/api/v1/mail/compose/send", map[string]any{
		"to":        []map[string]any{{"address": "bob@example.com"}},
		"subject":   "tied message",
		"text_body": "the message being answered",
	}, alice)
	if code != http.StatusAccepted {
		t.Fatalf("sending = %d %v, want 202", code, body)
	}
	msgID := num(body, "sent_message_id")
	if msgID == 0 {
		t.Fatal("the send did not report the Sent copy's id")
	}

	code, wg := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Ctx Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the organization = %d %v, want 201", code, wg)
	}
	wgID := int64(num(wg, "id"))

	// The fake provider records the system prompt it was given.
	var systemSeen string
	providerURL := startLocalAIProvider(t, srv, admin, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var sent struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &sent); err == nil {
			for _, m := range sent.Messages {
				if m.Role == "system" {
					systemSeen = m.Content
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w,
			"data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	})

	if code, _ := do(t, srv, http.MethodPut,
		fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", wgID), map[string]any{
			"provider": "openai", "baseUrl": providerURL, "model": "fake", "apiKey": "sk",
		}, admin); code != http.StatusOK {
		t.Fatalf("configuring = %d", code)
	}

	// The chat is created tied to the message — the composer's tie — and its
	// leg carries the message in the system prompt.
	chatID := createChat(t, srv, alice, map[string]any{
		"context_message_id": msgID,
	})
	rr := postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"prompt":"summarize"}`, chatID), alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("chat = %d %s, want 200", rr.Code, rr.Body.String())
	}
	if !strings.Contains(systemSeen, "tied message") {
		t.Errorf("the system prompt does not carry the tied message: %q", systemSeen)
	}

	// A context message that cannot be read is refused, not dropped.
	otherChat := createChat(t, srv, alice, map[string]any{
		"context_message_id": 999999,
	})
	rr = postRaw(t, srv, "/api/v1/ai/chat",
		fmt.Sprintf(`{"chat_id":%d,"prompt":"summarize"}`, otherChat), alice)
	if rr.Code != http.StatusNotFound {
		t.Errorf("unreadable context = %d, want 404", rr.Code)
	}
}

// The chats are the user's: listed, tied-filtered, renamed and deleted through
// their own endpoints, and invisible to everybody else.
func TestAIChatOwnershipAndCRUD(t *testing.T) {
	srv, db := newAdminServer(t)
	alice := mailUser(t, srv, db, "alice@example.com")
	bob := mailUser(t, srv, db, "bob@example.com")

	chatID := createChat(t, srv, alice, map[string]any{"title": "the invoices"})

	// Bob's list is empty and his reads are not-found: the chat is the address
	// that started it, never the organization's.
	code, body := do(t, srv, http.MethodGet, "/api/v1/ai/chats", nil, bob)
	if code != http.StatusOK {
		t.Fatalf("bob's list = %d %v", code, body)
	}
	if chats, _ := body["chats"].([]any); len(chats) != 0 {
		t.Errorf("bob's list = %v, want empty", body["chats"])
	}
	if code, _ := do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/ai/chats/%d", chatID), nil, bob); code != http.StatusNotFound {
		t.Errorf("bob reading = %d, want 404", code)
	}

	// The tie filter finds the chat tied to a message: the composer reopens it
	// instead of starting a second one for the same mail.
	tied := createChat(t, srv, alice, map[string]any{"context_message_id": 42})
	code, body = do(t, srv, http.MethodGet, "/api/v1/ai/chats?context_message_id=42", nil, alice)
	if code != http.StatusOK {
		t.Fatalf("tied list = %d %v", code, body)
	}
	chats, _ := body["chats"].([]any)
	if len(chats) != 1 || num(chats[0].(map[string]any), "id") != tied {
		t.Errorf("tied list = %v, want only the tied chat", body["chats"])
	}

	// Renaming sticks.
	if code, _ := do(t, srv, http.MethodPatch, fmt.Sprintf("/api/v1/ai/chats/%d", chatID),
		map[string]any{"title": "March invoices"}, alice); code != http.StatusNoContent {
		t.Errorf("renaming = %d, want 204", code)
	}
	code, body = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/ai/chats/%d", chatID), nil, alice)
	if chat, _ := body["chat"].(map[string]any); chat["title"] != "March invoices" {
		t.Errorf("title after rename = %v", body["chat"])
	}

	// Deleting takes the chat and its messages.
	if code, _ := do(t, srv, http.MethodDelete, fmt.Sprintf("/api/v1/ai/chats/%d", chatID), nil, alice); code != http.StatusNoContent {
		t.Errorf("deleting = %d, want 204", code)
	}
	var left int
	db.Get(&left, `SELECT count(*) FROM ai_chat_messages WHERE chat_id = $1`, chatID)
	if left != 0 {
		t.Errorf("messages left after delete = %d", left)
	}
}

// The personal mode keeps its conversation on the server too: the browser runs
// its own loop against its own key and writes the turns — tool turns included
// — through these endpoints. They need no AI configuration, only the user.
func TestAIChatMessageEndpointsForPersonalMode(t *testing.T) {
	srv, db := newAdminServer(t)
	alice := mailUser(t, srv, db, "alice@example.com")

	chatID := createChat(t, srv, alice, map[string]any{})

	// The user's turn, then the assistant's streaming placeholder, filled in
	// place — the same incremental write the server's own answers use.
	code, body := do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/ai/chats/%d/messages", chatID),
		map[string]any{"role": "user", "content": "how much is due?"}, alice)
	if code != http.StatusCreated {
		t.Fatalf("appending = %d %v, want 201", code, body)
	}
	code, body = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/ai/chats/%d/messages", chatID),
		map[string]any{
			"role":       "assistant",
			"tool_calls": []map[string]any{{"id": "c1", "name": "search_mail", "arguments": `{"query":"due"}`}},
		}, alice)
	if code != http.StatusCreated {
		t.Fatalf("appending the call = %d %v, want 201", code, body)
	}
	msgID := num(body, "id")
	code, body = do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/ai/chats/%d/messages", chatID),
		map[string]any{"role": "tool", "content": "[3] the invoice", "tool_call_id": "c1", "tool_name": "search_mail"},
		alice)
	if code != http.StatusCreated {
		t.Fatalf("appending the tool answer = %d %v, want 201", code, body)
	}

	if code, _ := do(t, srv, http.MethodPatch,
		fmt.Sprintf("/api/v1/ai/chats/%d/messages/%d", chatID, msgID),
		map[string]any{"content": "The invoice is due Friday.", "thinking": "Checked."}, alice); code != http.StatusNoContent {
		t.Errorf("updating = %d, want 204", code)
	}

	code, body = do(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/ai/chats/%d", chatID), nil, alice)
	if code != http.StatusOK {
		t.Fatalf("reading = %d %v", code, body)
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want the tool turn folded away", len(msgs))
	}
	assistant := msgs[1].(map[string]any)
	if assistant["content"] != "The invoice is due Friday." || assistant["thinking"] != "Checked." {
		t.Errorf("assistant = %v, want the filled-in row", assistant)
	}
	calls, _ := assistant["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("calls = %v, want the one call", assistant["tool_calls"])
	}
	if result, _ := calls[0].(map[string]any)["result"].(string); result != "[3] the invoice" {
		t.Errorf("call = %v, want its result folded in", calls[0])
	}

	// A tool turn that does not name the call it answers is refused, and so is
	// a role the conversation cannot have.
	if code, _ := do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/ai/chats/%d/messages", chatID),
		map[string]any{"role": "tool", "content": "x"}, alice); code != http.StatusBadRequest {
		t.Errorf("nameless tool turn = %d, want 400", code)
	}
	if code, _ := do(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/ai/chats/%d/messages", chatID),
		map[string]any{"role": "system", "content": "x"}, alice); code != http.StatusBadRequest {
		t.Errorf("system turn = %d, want 400", code)
	}
}

// The admin sees the index's state — and only its state: whether AI search is
// on and can run, what it runs with, and the queue's standing. No key, no mail.
func TestAdminEmbeddingsStatus(t *testing.T) {
	srv, db := newAdminServer(t)
	_, admin := seedAdmin(t, srv, db)
	alice := mailUser(t, srv, db, "alice@example.com")

	code, body := do(t, srv, http.MethodGet, "/api/v1/admin/ai/embeddings", nil, admin)
	if code != http.StatusOK {
		t.Fatalf("embeddings status = %d %v, want 200", code, body)
	}
	// Without an embeddings service the status is an honest off.
	if enabled, _ := body["enabled"].(bool); enabled {
		t.Errorf("enabled = %v, want false without a configured endpoint", body)
	}

	if code, _ := do(t, srv, http.MethodGet, "/api/v1/admin/ai/embeddings", nil, alice); code != http.StatusForbidden {
		t.Errorf("a member reading the admin status = %d, want 403", code)
	}
}
