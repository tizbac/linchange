package ai_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/linchange/linchange/internal/ai"
)

// scriptedProvider plays one canned round per call and records the conversation
// each round was given, so a test can assert what the leg was fed.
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

func textEvent(text string) ai.Event { return ai.Event{Type: "delta", Text: text} }

func toolEvent(id, name, args string) ai.Event {
	return ai.Event{Type: "tool_call", Call: ai.ToolCall{ID: id, Name: name, Arguments: args}}
}

// A leg streams the model's output and hands back the tool calls it asked for:
// the server runs no tools — the calls go to the browser, which answers them
// against the user's own session and sends the results back as the next leg.
func TestRunLegStreamsAndCollectsCalls(t *testing.T) {
	provider := &scriptedProvider{
		rounds: []func(func(ai.Event) error) error{
			func(emit func(ai.Event) error) error {
				if err := emit(textEvent("Let me look")); err != nil {
					return err
				}
				return emit(toolEvent("call_1", "search_mail", `{"query":"invoice"}`))
			},
		},
	}

	var events []ai.Event
	msgs := []ai.Msg{
		{Role: "user", Content: "find the invoices"},
		{Role: "assistant", Content: "earlier answer", ToolCalls: []ai.ToolCall{
			{ID: "call_0", Name: "read_mail", Arguments: `{"id":9}`},
		}},
		{Role: "tool", Content: "the message", ToolCallID: "call_0", ToolName: "read_mail"},
	}
	calls, err := ai.RunLeg(context.Background(), provider, ai.OrgConfig{}, "system", msgs,
		func(ev ai.Event) error {
			events = append(events, ev)
			return nil
		})
	if err != nil {
		t.Fatalf("RunLeg: %v", err)
	}

	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Type)
	}
	if strings.Join(kinds, ",") != "delta,tool_call" {
		t.Errorf("events = %v, want delta, tool_call", kinds)
	}
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Name != "search_mail" {
		t.Errorf("calls = %+v, want the search_mail invocation with its id", calls)
	}

	// The leg was given the whole stored conversation — tool turns included —
	// and the tool schema, so the browser knows what it may call.
	if len(provider.given) != 1 || len(provider.given[0]) != 3 {
		t.Fatalf("given = %+v, want the three stored messages", provider.given)
	}
	if provider.given[0][2].Role != "tool" || provider.given[0][2].ToolCallID != "call_0" {
		t.Errorf("tool turn = %+v, want it carried through", provider.given[0][2])
	}
	if len(provider.given[0][1].ToolCalls) != 1 {
		t.Errorf("assistant turn = %+v, want its calls carried through", provider.given[0][1])
	}
}

// The answer without tools is just the stream: no calls come back, and the leg
// ends when the model does.
func TestRunLegPlainAnswer(t *testing.T) {
	provider := &scriptedProvider{
		rounds: []func(func(ai.Event) error) error{
			func(emit func(ai.Event) error) error {
				return emit(textEvent("Found three invoices."))
			},
		},
	}
	var answer strings.Builder
	calls, err := ai.RunLeg(context.Background(), provider, ai.OrgConfig{}, "system",
		[]ai.Msg{{Role: "user", Content: "how many?"}},
		func(ev ai.Event) error {
			if ev.Type == "delta" {
				answer.WriteString(ev.Text)
			}
			return nil
		})
	if err != nil {
		t.Fatalf("RunLeg: %v", err)
	}
	if answer.String() != "Found three invoices." {
		t.Errorf("answer = %q", answer.String())
	}
	if len(calls) != 0 {
		t.Errorf("calls = %+v, want none", calls)
	}
}

// The provider's failure ends the leg: the handler stores what was reached and
// reports the error, rather than the loop retrying on the server.
func TestRunLegCarriesTheFailure(t *testing.T) {
	provider := &scriptedProvider{
		rounds: []func(func(ai.Event) error) error{
			func(emit func(ai.Event) error) error {
				return errors.New("the provider is down")
			},
		},
	}
	_, err := ai.RunLeg(context.Background(), provider, ai.OrgConfig{}, "system", nil,
		func(ai.Event) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "down") {
		t.Fatalf("RunLeg = %v, want the provider's failure", err)
	}
}

// The tools the model is offered are the ones the browser runs: mail, calendar
// and address book, and nothing the server executes on its own.
func TestToolDefsAreTheClientTools(t *testing.T) {
	defs := ai.ToolDefs()
	if len(defs) != 12 {
		t.Fatalf("tools = %d, want 12", len(defs))
	}
	want := map[string]bool{
		"search_mail": true, "read_mail": true, "list_mail": true,
		"list_events": true, "read_event": true, "create_event": true, "update_event": true,
		"list_contacts": true, "search_contacts": true, "read_contact": true,
		"create_contact": true, "update_contact": true,
	}
	for _, def := range defs {
		if !want[def.Name] {
			t.Errorf("unexpected tool %q", def.Name)
		}
		if len(def.Parameters) == 0 {
			t.Errorf("tool %q carries no schema", def.Name)
		}
	}
	for name := range want {
		if !hasTool(defs, name) {
			t.Errorf("tool %q is missing", name)
		}
	}
}

func hasTool(defs []ai.ToolDef, name string) bool {
	for _, def := range defs {
		if def.Name == name {
			return true
		}
	}
	return false
}
