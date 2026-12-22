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

const oneUserMessage = `{"messages":[{"role":"user","content":"find the invoice"}]}`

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
	// ("hasKey") and never as a value.
	code, body = do(t, srv, http.MethodPut, path, map[string]any{
		"provider": "openai",
		"baseUrl":  "https://proxy.example.test/v1",
		"model":    "gpt-test",
		"apiKey":   "sk-secret-1",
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
	// the provider and the model, and no key.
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

	// A configuration without any key at all is refused.
	code, wg2 := do(t, srv, http.MethodPost, "/api/v1/admin/workgroups",
		map[string]any{"name": "Bare Org", "domain": "example.com"}, admin)
	if code != http.StatusCreated {
		t.Fatalf("creating the second organization = %d %v", code, wg2)
	}
	otherPath := fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", int64(num(wg2, "id")))
	if code, body := do(t, srv, http.MethodPut, otherPath, map[string]any{
		"provider": "openai", "model": "gpt-test",
	}, admin); code != http.StatusBadRequest {
		t.Errorf("writing without any key = %d %v, want 400", code, body)
	}

	// Deleting removes it, and deleting again is not an error.
	if code, _ := do(t, srv, http.MethodDelete, path, nil, admin); code != http.StatusNoContent {
		t.Errorf("deleting the configuration = %d, want 204", code)
	}
	if code, _ := do(t, srv, http.MethodDelete, path, nil, admin); code != http.StatusNoContent {
		t.Errorf("deleting again = %d, want 204", code)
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

	rr := postRaw(t, srv, "/api/v1/ai/chat", oneUserMessage, alice)
	if rr.Code != http.StatusConflict {
		t.Errorf("chat without a configuration = %d %s, want 409", rr.Code, rr.Body.String())
	}
	if code, _ := do(t, srv, http.MethodPost, "/api/v1/ai/chat",
		map[string]any{"messages": []any{}}, nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous chat = %d, want 401", code)
	}
	if code, _ := do(t, srv, http.MethodGet, "/api/v1/ai/status", nil, nil); code != http.StatusUnauthorized {
		t.Errorf("anonymous status = %d, want 401", code)
	}
}

// The whole path, against a fake provider: the configuration is resolved for
// the caller's organization, the model asks for a tool, the tool runs against
// the caller's own mailbox, the result is fed back, and the answer streams
// back as events — text, the tool call, its result, and the end.
func TestAIChatStreamsAndRunsTools(t *testing.T) {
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

	// The fake provider: the first turn asks for a search, the second — the one
	// that carries the tool result — answers.
	var (
		rounds   int
		authSeen string
		toolSeen bool
	)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rounds++
		authSeen = r.Header.Get("Authorization")
		if strings.Contains(string(body), `"role":"tool"`) {
			toolSeen = true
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
	}))
	t.Cleanup(provider.Close)

	configPath := fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", wgID)
	if code, _ := do(t, srv, http.MethodPut, configPath, map[string]any{
		"provider": "openai",
		"baseUrl":  provider.URL,
		"model":    "fake-model",
		"apiKey":   "sk-fake",
	}, admin); code != http.StatusOK {
		t.Fatalf("configuring the assistant = %d", code)
	}

	rr := postRaw(t, srv, "/api/v1/ai/chat", oneUserMessage, alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("chat = %d %s, want 200", rr.Code, rr.Body.String())
	}
	events := parseSSE(t, rr.Body.String())

	var kinds []string
	var toolResult string
	var answer strings.Builder
	for _, ev := range events {
		kinds = append(kinds, ev.Event)
		if ev.Event == "tool_result" {
			toolResult = ev.Data
		}
		if ev.Event == "delta" {
			answer.WriteString(strings.TrimPrefix(ev.Data, `{"text":"`))
		}
	}
	if strings.Join(kinds, ",") != "tool_call,tool_result,delta,done" {
		t.Errorf("events = %v, want tool_call, tool_result, delta, done", kinds)
	}
	if !strings.Contains(toolResult, "a subject") {
		t.Errorf("tool result = %s, want the seeded message in it", toolResult)
	}
	if !strings.Contains(answer.String(), "Found your mail.") {
		t.Errorf("answer = %q, want the provider's text", answer.String())
	}
	if rounds != 2 || !toolSeen {
		t.Errorf("provider rounds = %d (tool result seen: %v), want 2 with the result fed back", rounds, toolSeen)
	}
	if authSeen != "Bearer sk-fake" {
		t.Errorf("Authorization = %q, want the configured key", authSeen)
	}
}

// The context message is the mail the composer is tied to: it must arrive in
// the system prompt, and a context the caller cannot read is refused rather
// than silently dropped.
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
		t.Fatalf("creating the organization = %d %v", code, wg)
	}
	wgID := int64(num(wg, "id"))

	// The fake provider records the system prompt it was given.
	var systemSeen string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}))
	t.Cleanup(provider.Close)

	if code, _ := do(t, srv, http.MethodPut,
		fmt.Sprintf("/api/v1/admin/workgroups/%d/ai-config", wgID), map[string]any{
			"provider": "openai", "baseUrl": provider.URL, "model": "fake", "apiKey": "sk",
		}, admin); code != http.StatusOK {
		t.Fatalf("configuring = %d", code)
	}

	rr := postRaw(t, srv, "/api/v1/ai/chat",
		`{"messages":[{"role":"user","content":"summarize"}],"context_message_id":`+
			fmt.Sprint(msgID)+`}`, alice)
	if rr.Code != http.StatusOK {
		t.Fatalf("chat = %d %s, want 200", rr.Code, rr.Body.String())
	}
	// The tied message is in the system prompt: the model does not have to go
	// and fetch it.
	if !strings.Contains(systemSeen, "tied message") {
		t.Errorf("the system prompt does not carry the tied message: %q", systemSeen)
	}

	// A context message that belongs to somebody else is refused.
	rr = postRaw(t, srv, "/api/v1/ai/chat",
		`{"messages":[{"role":"user","content":"summarize"}],"context_message_id":999999}`, alice)
	if rr.Code != http.StatusNotFound {
		t.Errorf("unreadable context = %d, want 404", rr.Code)
	}
}
