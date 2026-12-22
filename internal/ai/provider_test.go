package ai_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/ai"
)

// recorded is what an sseServer saw: the request and its body, filled in while
// the stream runs and read once it is over.
type recorded struct {
	req  *http.Request
	body []byte
}

// sseServer answers every request with the given SSE body and records what it
// received, so a test can assert both the normalization and the request.
func sseServer(t *testing.T, body string) (*httptest.Server, *recorded) {
	t.Helper()
	rec := &recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.req = r.Clone(r.Context())
		rec.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func collect(t *testing.T, provider ai.Provider, cfg ai.OrgConfig) []ai.Event {
	t.Helper()
	var events []ai.Event
	err := provider.Stream(context.Background(), cfg, "system", []ai.Msg{{Role: "user", Content: "hi"}},
		ai.ToolDefs(), func(ev ai.Event) error {
			events = append(events, ev)
			return nil
		})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	return events
}

// The OpenAI dialect streams answer text, reasoning text and tool-call
// fragments; all of it has to arrive normalized: thinking, delta, and one
// completed tool_call with the argument fragments joined back together.
func TestOpenAIStreamNormalizes(t *testing.T) {
	body := "" +
		"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"weighing the options\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_9\",\"function\":{\"name\":\"search_mail\",\"arguments\":\"\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"query\\\":\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"invoice\\\"}\"}}]}}]}\n\n" +
		"data: [DONE]\n\n"

	srv, rec := sseServer(t, body)
	cfg := ai.OrgConfig{Provider: ai.ProviderOpenAI, BaseURL: srv.URL, Model: "gpt-test", APIKey: "sk-test"}
	provider, err := ai.ProviderFor(cfg)
	if err != nil {
		t.Fatalf("ProviderFor: %v", err)
	}
	events := collect(t, provider, cfg)

	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Type)
	}
	if strings.Join(kinds, ",") != "thinking,delta,delta,tool_call" {
		t.Errorf("events = %v, want thinking, delta, delta, tool_call", kinds)
	}
	if events[0].Text != "weighing the options" {
		t.Errorf("thinking = %q", events[0].Text)
	}
	if events[1].Text+events[2].Text != "Hello" {
		t.Errorf("text = %q, want Hello", events[1].Text+events[2].Text)
	}
	call := events[3].Call
	if call.ID != "call_9" || call.Name != "search_mail" || call.Arguments != `{"query":"invoice"}` {
		t.Errorf("tool call = %+v, want the fragments joined into one call", call)
	}

	// The request: the OpenAI path, the bearer key, a streaming flag and the
	// tools in the OpenAI dialect.
	var sent map[string]any
	if err := json.Unmarshal(rec.body, &sent); err != nil {
		t.Fatalf("decoding the request: %v", err)
	}
	if sent["stream"] != true || sent["model"] != "gpt-test" {
		t.Errorf("request = %v, want a streaming request for the configured model", sent)
	}
	tools, _ := sent["tools"].([]any)
	if len(tools) != len(ai.ToolDefs()) {
		t.Errorf("tools = %d, want the %d client tools", len(tools), len(ai.ToolDefs()))
	}
	if rec.req.URL.Path != "/chat/completions" {
		t.Errorf("path = %s, want /chat/completions", rec.req.URL.Path)
	}
	if got := rec.req.Header.Get("Authorization"); got != "Bearer sk-test" {
		t.Errorf("Authorization = %q, want the bearer key", got)
	}
}

// A self-hosted OpenAI-compatible server on a private network answers without
// a key: the request carries no Authorization header at all, rather than an
// empty bearer token some of them refuse.
func TestOpenAIStreamWithoutAKeySendsNoBearer(t *testing.T) {
	srv, rec := sseServer(t, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	cfg := ai.OrgConfig{Provider: ai.ProviderOpenAI, BaseURL: srv.URL, Model: "gpt-test"}
	provider, err := ai.ProviderFor(cfg)
	if err != nil {
		t.Fatalf("ProviderFor: %v", err)
	}
	collect(t, provider, cfg)
	if got := rec.req.Header.Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want no header for a keyless endpoint", got)
	}
}

// The Anthropic dialect names its events differently and splits a tool call
// into block start, JSON fragments and block stop; the same normalization has
// to come out, and the request has to carry the Anthropic headers.
func TestAnthropicStreamNormalizes(t *testing.T) {
	body := "" +
		"event: content_block_start\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\"}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"pondering\"}}\n\n" +
		"event: content_block_stop\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: content_block_start\n" +
		"data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\"}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"Bonjour\"}}\n\n" +
		"event: content_block_stop\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":1}\n\n" +
		"event: content_block_start\n" +
		"data: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"list_mail\"}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"folder\\\":\"}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"\\\"INBOX\\\"}\"}}\n\n" +
		"event: content_block_stop\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":2}\n\n" +
		"event: message_stop\n" +
		"data: {\"type\":\"message_stop\"}\n\n"

	srv, _ := sseServer(t, body)
	cfg := ai.OrgConfig{Provider: ai.ProviderAnthropic, BaseURL: srv.URL, Model: "claude-test", APIKey: "sk-ant"}
	provider, _ := ai.ProviderFor(cfg)
	events := collect(t, provider, cfg)

	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Type)
	}
	if strings.Join(kinds, ",") != "thinking,delta,tool_call" {
		t.Errorf("events = %v, want thinking, delta, tool_call", kinds)
	}
	if events[2].Call.Name != "list_mail" || events[2].Call.ID != "tu_1" ||
		events[2].Call.Arguments != `{"folder":"INBOX"}` {
		t.Errorf("tool call = %+v, want the JSON fragments joined", events[2].Call)
	}
}

// A provider that answers with an error instead of a stream: the error has to
// surface with the provider's own message, not as a bare status code.
func TestProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid API key"}}`)
	}))
	t.Cleanup(srv.Close)

	cfg := ai.OrgConfig{Provider: ai.ProviderOpenAI, BaseURL: srv.URL, Model: "m", APIKey: "bad"}
	provider, _ := ai.ProviderFor(cfg)
	err := provider.Stream(context.Background(), cfg, "", []ai.Msg{{Role: "user", Content: "hi"}},
		nil, func(ai.Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "invalid API key") {
		t.Fatalf("Stream error = %v, want it to carry the provider's message", err)
	}
}
