package ai_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/ai"
)

// scriptedProvider plays one canned round per call and records the conversation
// each round was given, so a test can assert what the loop fed back.
type scriptedProvider struct {
	rounds []func(emit func(ai.Event) error) error
	given  [][]ai.Msg
	tools  [][]ai.ToolDef
}

func (p *scriptedProvider) Stream(ctx context.Context, cfg ai.OrgConfig, system string, msgs []ai.Msg, tools []ai.ToolDef, emit func(ai.Event) error) error {
	p.given = append(p.given, msgs)
	p.tools = append(p.tools, tools)
	if len(p.rounds) == 0 {
		return errors.New("scriptedProvider: no round left")
	}
	round := p.rounds[0]
	p.rounds = p.rounds[1:]
	return round(emit)
}

// recordingExecutor answers every call with a canned result and records what
// it was asked.
type recordingExecutor struct {
	calls []ai.ToolCall
	err   error
}

func (e *recordingExecutor) Execute(ctx context.Context, owner string, call ai.ToolCall) (string, error) {
	e.calls = append(e.calls, call)
	if e.err != nil {
		return "", e.err
	}
	return "result for " + call.Name, nil
}

func textEvent(text string) ai.Event { return ai.Event{Type: "delta", Text: text} }

func toolEvent(id, name, args string) ai.Event {
	return ai.Event{Type: "tool_call", Call: ai.ToolCall{ID: id, Name: name, Arguments: args}}
}

// The loop streams the model's answer, executes the tool calls it asks for,
// feeds the results back and streams again: the user sees the tool call and
// its result as events, and the second round is given the whole exchange.
func TestAgentRunsToolRounds(t *testing.T) {
	provider := &scriptedProvider{
		rounds: []func(func(ai.Event) error) error{
			func(emit func(ai.Event) error) error {
				if err := emit(textEvent("Let me look")); err != nil {
					return err
				}
				return emit(toolEvent("call_1", "search_mail", `{"query":"invoice"}`))
			},
			func(emit func(ai.Event) error) error {
				return emit(textEvent("Found three invoices."))
			},
		},
	}
	executor := &recordingExecutor{}

	var events []ai.Event
	err := ai.Run(context.Background(), provider, ai.OrgConfig{}, "alice@example.com",
		"system", []ai.Msg{{Role: "user", Content: "earlier question"}, {Role: "assistant", Content: "earlier answer"}},
		"find the invoices", executor, func(ev ai.Event) error {
			events = append(events, ev)
			return nil
		})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The event stream: text, the tool call, its result, the final text.
	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Type)
	}
	if strings.Join(kinds, ",") != "delta,tool_call,tool_result,delta" {
		t.Errorf("events = %v, want delta, tool_call, tool_result, delta", kinds)
	}
	if events[2].Text != "search_mail" || events[2].Result != "result for search_mail" {
		t.Errorf("tool_result = %+v, want the executor's result", events[2])
	}
	if len(executor.calls) != 1 || executor.calls[0].Name != "search_mail" {
		t.Errorf("executor calls = %+v, want one search_mail", executor.calls)
	}

	// The second round saw the history, the prompt, the assistant's tool call
	// and the tool result — the whole exchange, in order.
	if len(provider.given) != 2 {
		t.Fatalf("rounds = %d, want 2", len(provider.given))
	}
	second := provider.given[1]
	if len(second) != 5 {
		t.Fatalf("second round messages = %d, want 5", len(second))
	}
	if second[0].Content != "earlier question" || second[1].Content != "earlier answer" {
		t.Errorf("history misplaced: %+v", second[:2])
	}
	if second[2].Content != "find the invoices" {
		t.Errorf("prompt misplaced: %+v", second[2])
	}
	if len(second[3].ToolCalls) != 1 || second[3].ToolCalls[0].ID != "call_1" {
		t.Errorf("assistant turn = %+v, want the tool call echoed back", second[3])
	}
	toolMsg := second[4]
	if toolMsg.Role != "tool" || toolMsg.ToolCallID != "call_1" || toolMsg.Content != "result for search_mail" {
		t.Errorf("tool message = %+v, want the result fed back under the call's id", toolMsg)
	}

	// Both rounds were offered the mailbox tools.
	for i, tools := range provider.tools {
		if len(tools) != 3 {
			t.Errorf("round %d offered %d tools, want 3", i, len(tools))
		}
	}
}

// A tool that fails is answered to the model as an error string: the answer
// continues, and the model can retry or explain, rather than the whole run
// dying on one bad call.
func TestAgentAnswersAFailedTool(t *testing.T) {
	provider := &scriptedProvider{
		rounds: []func(func(ai.Event) error) error{
			func(emit func(ai.Event) error) error {
				return emit(toolEvent("call_1", "read_mail", `{"id":99}`))
			},
			func(emit func(ai.Event) error) error {
				return emit(textEvent("That message is gone."))
			},
		},
	}
	executor := &recordingExecutor{err: errors.New("no such thing")}

	var results []string
	err := ai.Run(context.Background(), provider, ai.OrgConfig{}, "alice@example.com", "system",
		nil, "read message 99", executor, func(ev ai.Event) error {
			if ev.Type == "tool_result" {
				results = append(results, ev.Result)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(results) != 1 || !strings.Contains(results[0], "no such thing") {
		t.Errorf("tool results = %v, want the failure reported to the model", results)
	}
	if len(provider.given) != 2 || provider.given[1][2].Role != "tool" ||
		!strings.Contains(provider.given[1][2].Content, "error:") {
		t.Errorf("second round = %+v, want the error fed back", provider.given)
	}
}

// The bound on tool rounds is what keeps a confused model from looping on the
// user's bill: after it, the run ends with an error rather than a round nine.
func TestAgentStopsAtTheRoundBound(t *testing.T) {
	provider := &scriptedProvider{}
	for i := 0; i < ai.MaxToolRounds+2; i++ {
		provider.rounds = append(provider.rounds, func(emit func(ai.Event) error) error {
			return emit(toolEvent("call", "list_mail", `{"folder":"INBOX"}`))
		})
	}
	executor := &recordingExecutor{}
	err := ai.Run(context.Background(), provider, ai.OrgConfig{}, "alice@example.com", "system",
		nil, "loop forever", executor, func(ai.Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "tool rounds") {
		t.Fatalf("Run = %v, want the round-bound error", err)
	}
	if len(provider.given) != ai.MaxToolRounds {
		t.Errorf("rounds streamed = %d, want the bound %d", len(provider.given), ai.MaxToolRounds)
	}
}
