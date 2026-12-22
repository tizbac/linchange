package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ToolCall is one tool invocation the model asked for. Arguments is the raw
// JSON object the model produced; the executor parses it.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Msg is one conversation message in the agent's canonical form. An assistant
// message carries ToolCalls when the model asked for tools; a tool message
// carries the result of one, named by ToolCallID.
type Msg struct {
	Role       string // "user", "assistant" or "tool"
	Content    string
	ToolCalls  []ToolCall
	ToolCallID string
	ToolName   string
}

// ToolDef is a tool the model may call. Parameters is a JSON Schema object —
// the same document both provider dialects expect, OpenAI under "parameters"
// and Anthropic under "input_schema".
type ToolDef struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// Event is one normalized piece of the assistant's output, whatever the
// provider spelled it in.
type Event struct {
	// Type is "delta" (answer text), "thinking" (reasoning text),
	// "tool_call" (a completed invocation) or "tool_result" (what the mailbox
	// answered for one).
	Type string
	Text string
	Call ToolCall
	// Result is the mailbox's answer for a tool_result event; Text carries the
	// tool's name beside it.
	Result string
}

// Provider streams one completion of the agent's conversation. emit is called
// for every piece of output as it arrives; an error it returns aborts the
// stream, which is how the caller cancels a closed connection.
type Provider interface {
	Stream(ctx context.Context, cfg OrgConfig, system string, msgs []Msg, tools []ToolDef, emit func(Event) error) error
}

// ProviderFor returns the client for a configuration's provider.
func ProviderFor(cfg OrgConfig) (Provider, error) {
	switch cfg.Provider {
	case ProviderOpenAI:
		return openAIClient{}, nil
	case ProviderAnthropic:
		return anthropicClient{}, nil
	}
	return nil, fmt.Errorf("ai: unknown provider %q", cfg.Provider)
}

// defaultMaxTokens bounds one completion. Anthropic requires the field; the
// OpenAI dialect is left to the provider's own default, because some models
// refuse max_tokens in favour of max_completion_tokens and a wrong guess here
// would break exactly the newer models.
const defaultMaxTokens = 4096

const (
	defaultOpenAIBase    = "https://api.openai.com/v1"
	defaultAnthropicBase = "https://api.anthropic.com"
	anthropicVersion     = "2023-06-01"
)

// scanSSE reads a server-sent event stream and hands every "data:" payload to
// onEvent, stopping at "[DONE]". The buffer is generous: a tool-argument
// fragment or a long reasoning delta can make one event large, and the scanner
// must not fail on it.
func scanSSE(ctx context.Context, body io.Reader, onEvent func(data []byte) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			if data == "[DONE]" {
				return nil
			}
			continue
		}
		if err := onEvent([]byte(data)); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("ai: reading the provider stream: %w", err)
	}
	return nil
}

// postStream sends one JSON request and streams the answer, mapping a non-200
// answer onto an error that carries the provider's own message.
func postStream(ctx context.Context, client *http.Client, url string, header map[string]string, body any, onEvent func([]byte) error) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("ai: encoding the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("ai: building the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("ai: contacting the provider: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return providerError(resp)
	}
	return scanSSE(ctx, resp.Body, onEvent)
}

// providerError turns a failed answer into an error a human can act on: the
// provider's status and, when it sent JSON, its message.
func providerError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	detail := strings.TrimSpace(string(raw))
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) == nil && parsed.Error.Message != "" {
		detail = parsed.Error.Message
	}
	if len(detail) > 500 {
		detail = detail[:500] + "…"
	}
	return fmt.Errorf("ai: the provider answered %s: %s", resp.Status, detail)
}

// joinURL appends path to base unless base already ends with it.
func joinURL(base, path string) string {
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, path) {
		return base
	}
	return base + path
}

// --- OpenAI-compatible -------------------------------------------------------

type openAIClient struct{}

func openAIEndpoint(base string) string {
	if strings.TrimSpace(base) == "" {
		base = defaultOpenAIBase
	}
	return joinURL(base, "/chat/completions")
}

// openAIMessages converts the canonical conversation into the OpenAI dialect:
// one object per message, tool calls on the assistant message and results on
// their own "tool" role.
func openAIMessages(system string, msgs []Msg) []map[string]any {
	out := make([]map[string]any, 0, len(msgs)+1)
	if strings.TrimSpace(system) != "" {
		out = append(out, map[string]any{"role": "system", "content": system})
	}
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			msg := map[string]any{"role": "assistant", "content": m.Content}
			if len(m.ToolCalls) > 0 {
				calls := make([]map[string]any, 0, len(m.ToolCalls))
				for _, c := range m.ToolCalls {
					calls = append(calls, map[string]any{
						"id":       c.ID,
						"type":     "function",
						"function": map[string]any{"name": c.Name, "arguments": c.Arguments},
					})
				}
				msg["tool_calls"] = calls
			}
			out = append(out, msg)
		case "tool":
			out = append(out, map[string]any{
				"role":         "tool",
				"tool_call_id": m.ToolCallID,
				"content":      m.Content,
			})
		default:
			out = append(out, map[string]any{"role": "user", "content": m.Content})
		}
	}
	return out
}

func openAITools(tools []ToolDef) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Parameters,
			},
		})
	}
	return out
}

// toolAccumulator collects one streamed tool call: the OpenAI dialect sends
// the id and the name once and the arguments in fragments, indexed so that
// parallel calls stay apart.
type toolAccumulator struct {
	id   string
	name string
	args strings.Builder
}

func (c openAIClient) Stream(ctx context.Context, cfg OrgConfig, system string, msgs []Msg, tools []ToolDef, emit func(Event) error) error {
	body := map[string]any{
		"model":    cfg.Model,
		"stream":   true,
		"messages": openAIMessages(system, msgs),
	}
	if len(tools) > 0 {
		body["tools"] = openAITools(tools)
	}
	// The key rides only when there is one: a self-hosted OpenAI-compatible
	// server on a private network answers without one, and an empty bearer
	// token is a credential some of them refuse.
	header := map[string]string{}
	if cfg.APIKey != "" {
		header["Authorization"] = "Bearer " + cfg.APIKey
	}

	accs := make(map[int]*toolAccumulator)
	order := make([]int, 0, 4)

	err := postStream(ctx, httpClientFor(ctx), openAIEndpoint(cfg.BaseURL), header, body, func(data []byte) error {
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content         string `json:"content"`
					Reasoning       string `json:"reasoning"`
					ReasoningConten string `json:"reasoning_content"`
					ToolCalls       []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(data, &chunk); err != nil {
			// A fragment this server spelled differently is skipped rather
			// than fatal: one odd chunk must not kill a running answer.
			return nil
		}
		for _, choice := range chunk.Choices {
			// Reasoning arrives as "reasoning" or "reasoning_content"
			// depending on the compatible server; both are shown as thinking.
			if t := choice.Delta.Reasoning; t != "" {
				if err := emit(Event{Type: "thinking", Text: t}); err != nil {
					return err
				}
			}
			if t := choice.Delta.ReasoningConten; t != "" {
				if err := emit(Event{Type: "thinking", Text: t}); err != nil {
					return err
				}
			}
			if choice.Delta.Content != "" {
				if err := emit(Event{Type: "delta", Text: choice.Delta.Content}); err != nil {
					return err
				}
			}
			for _, tc := range choice.Delta.ToolCalls {
				acc := accs[tc.Index]
				if acc == nil {
					acc = &toolAccumulator{}
					accs[tc.Index] = acc
					order = append(order, tc.Index)
				}
				if tc.ID != "" {
					acc.id = tc.ID
				}
				if tc.Function.Name != "" {
					acc.name = tc.Function.Name
				}
				acc.args.WriteString(tc.Function.Arguments)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The calls are complete once the stream is: emit them together so the
	// agent loop sees the whole set before executing any of them.
	for _, idx := range order {
		acc := accs[idx]
		if acc.name == "" {
			continue
		}
		if err := emit(Event{Type: "tool_call", Call: ToolCall{
			ID: acc.id, Name: acc.name, Arguments: acc.args.String(),
		}}); err != nil {
			return err
		}
	}
	return nil
}

// --- Anthropic ----------------------------------------------------------------

type anthropicClient struct{}

func anthropicEndpoint(base string) string {
	if strings.TrimSpace(base) == "" {
		base = defaultAnthropicBase
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/messages") {
		return base
	}
	// A base that already names the version gets the path appended to it;
	// one that does not gets the full /v1/messages, so a gateway behind
	// https://host/v1 is not sent to /v1/v1/messages.
	if strings.HasSuffix(base, "/v1") {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

// anthropicMessages converts the canonical conversation into the Anthropic
// dialect: tool results are user messages carrying tool_result blocks, and
// consecutive results are merged into one message, because the API insists on
// strictly alternating roles.
func anthropicMessages(msgs []Msg) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	lastUser := func() (map[string]any, bool) {
		if n := len(out); n > 0 {
			if m, ok := out[n-1]["content"].([]map[string]any); ok && len(m) > 0 && m[0]["type"] == "tool_result" {
				return out[n-1], true
			}
		}
		return nil, false
	}
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			blocks := make([]map[string]any, 0, len(m.ToolCalls)+1)
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, c := range m.ToolCalls {
				var input any
				if json.Unmarshal([]byte(c.Arguments), &input) != nil || input == nil {
					input = map[string]any{}
				}
				blocks = append(blocks, map[string]any{
					"type": "tool_use", "id": c.ID, "name": c.Name, "input": input,
				})
			}
			if len(blocks) == 1 && blocks[0]["type"] == "text" {
				out = append(out, map[string]any{"role": "assistant", "content": m.Content})
				continue
			}
			out = append(out, map[string]any{"role": "assistant", "content": blocks})
		case "tool":
			block := map[string]any{
				"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Content,
			}
			if prev, ok := lastUser(); ok {
				blocks := prev["content"].([]map[string]any)
				out[len(out)-1]["content"] = append(blocks, block)
				continue
			}
			out = append(out, map[string]any{
				"role": "user", "content": []map[string]any{block},
			})
		default:
			out = append(out, map[string]any{"role": "user", "content": m.Content})
		}
	}
	return out
}

func anthropicTools(tools []ToolDef) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]any{
			"name": t.Name, "description": t.Description, "input_schema": t.Parameters,
		})
	}
	return out
}

func (c anthropicClient) Stream(ctx context.Context, cfg OrgConfig, system string, msgs []Msg, tools []ToolDef, emit func(Event) error) error {
	body := map[string]any{
		"model":      cfg.Model,
		"stream":     true,
		"max_tokens": defaultMaxTokens,
		"messages":   anthropicMessages(msgs),
	}
	if strings.TrimSpace(system) != "" {
		body["system"] = system
	}
	if len(tools) > 0 {
		body["tools"] = anthropicTools(tools)
	}
	header := map[string]string{
		"x-api-key":         cfg.APIKey,
		"anthropic-version": anthropicVersion,
	}

	// Blocks are indexed as the stream opens them: a thinking block, a text
	// block and a tool_use block each have their own accumulation state.
	type blockState struct {
		kind string
		acc  toolAccumulator
	}
	blocks := make(map[int]*blockState)

	err := postStream(ctx, httpClientFor(ctx), anthropicEndpoint(cfg.BaseURL), header, body, func(data []byte) error {
		var ev struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Block struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return nil
		}
		switch ev.Type {
		case "content_block_start":
			st := &blockState{kind: ev.Block.Type}
			if ev.Block.Type == "tool_use" {
				st.acc.id = ev.Block.ID
				st.acc.name = ev.Block.Name
			}
			blocks[ev.Index] = st
			return nil
		case "content_block_delta":
			st := blocks[ev.Index]
			if st == nil {
				return nil
			}
			switch ev.Delta.Type {
			case "text_delta":
				if ev.Delta.Text != "" {
					return emit(Event{Type: "delta", Text: ev.Delta.Text})
				}
			case "thinking_delta":
				if ev.Delta.Thinking != "" {
					return emit(Event{Type: "thinking", Text: ev.Delta.Thinking})
				}
			case "input_json_delta":
				st.acc.args.WriteString(ev.Delta.PartialJSON)
			}
			return nil
		case "content_block_stop":
			st := blocks[ev.Index]
			if st == nil || st.kind != "tool_use" || st.acc.name == "" {
				return nil
			}
			return emit(Event{Type: "tool_call", Call: ToolCall{
				ID: st.acc.id, Name: st.acc.name, Arguments: st.acc.args.String(),
			}})
		case "error":
			return fmt.Errorf("ai: the provider reported an error: %s", ev.Error.Message)
		}
		return nil
	})
	return err
}
