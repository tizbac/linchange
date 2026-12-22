package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/linchange/linchange/internal/webmail"
)

// The tools are one JSON Schema document both provider dialects consume:
// OpenAI carries it under "parameters", Anthropic under "input_schema".
const toolsSchema = `[
  {
    "name": "search_mail",
    "description": "Search the user's mail for messages matching words in any header or body. Returns message ids, senders, subjects and dates; use read_mail to read one in full.",
    "input_schema": {
      "type": "object",
      "properties": {
        "query": {
          "type": "string",
          "description": "The words to search for, for example an invoice number or a person's name."
        },
        "folder": {
          "type": "string",
          "description": "Optional folder name to restrict the search to, for example INBOX. Omit to search every folder the user can read."
        },
        "limit": {
          "type": "integer",
          "description": "Optional maximum number of messages to return, between 1 and 50. Defaults to 20."
        }
      },
      "required": ["query"]
    }
  },
  {
    "name": "read_mail",
    "description": "Read one message in full: its headers and its text body. Use the id that search_mail or list_mail returned.",
    "input_schema": {
      "type": "object",
      "properties": {
        "id": {
          "type": "integer",
          "description": "The message id."
        }
      },
      "required": ["id"]
    }
  },
  {
    "name": "list_mail",
    "description": "List the most recent messages of one folder, newest first, with their ids. Use it to see what is in a folder before reading or searching it.",
    "input_schema": {
      "type": "object",
      "properties": {
        "folder": {
          "type": "string",
          "description": "The folder name, for example INBOX, Sent or Archive."
        },
        "limit": {
          "type": "integer",
          "description": "Optional maximum number of messages to return, between 1 and 50. Defaults to 20."
        }
      },
      "required": ["folder"]
    }
  }
]`

var (
	toolsOnce sync.Once
	toolsDef  []ToolDef
	toolsErr  error
)

// ToolDefs returns the tools the assistant may call, parsed once.
func ToolDefs() []ToolDef {
	toolsOnce.Do(func() {
		var raw []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"input_schema"`
		}
		if err := json.Unmarshal([]byte(toolsSchema), &raw); err != nil {
			toolsErr = fmt.Errorf("ai: the tool schema is broken: %w", err)
			return
		}
		toolsDef = make([]ToolDef, 0, len(raw))
		for _, t := range raw {
			toolsDef = append(toolsDef, ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
		}
	})
	return toolsDef
}

// MailTools runs the assistant's tools against one mailbox. Every call is
// scoped to the owner the request authenticated: the tools can only ever see
// the mail this account may read, and nothing else.
type MailTools struct {
	mail *webmail.Service
}

// NewMailTools builds the executor for a webmail service.
func NewMailTools(mail *webmail.Service) *MailTools { return &MailTools{mail: mail} }

// maxToolResult bounds what one tool answer may put into the model's context:
// a folder listing or a very long message must not crowd out the conversation.
const maxToolResult = 24000

// Execute runs one tool call and returns its result as the text the model
// reads. An error is a problem with the call, not with the answer: the agent
// loop hands it back to the model, which can retry or explain.
func (t *MailTools) Execute(ctx context.Context, owner string, call ToolCall) (string, error) {
	var args struct {
		Query  string `json:"query"`
		Folder string `json:"folder"`
		Limit  int    `json:"limit"`
		ID     int64  `json:"id"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	var (
		result string
		err    error
	)
	switch call.Name {
	case "search_mail":
		if strings.TrimSpace(args.Query) == "" {
			return "", fmt.Errorf("search_mail needs a query")
		}
		folderID, ferr := t.folderID(ctx, owner, args.Folder)
		if ferr != nil {
			return "", ferr
		}
		messages, serr := t.mail.Search(ctx, owner, args.Query, folderID, limit)
		if serr != nil {
			return "", serr
		}
		result = summarize(messages)
	case "read_mail":
		if args.ID <= 0 {
			return "", fmt.Errorf("read_mail needs an id")
		}
		detail, merr := t.mail.Message(ctx, owner, args.ID)
		if merr != nil {
			return "", merr
		}
		result = renderDetail(detail)
	case "list_mail":
		folderID, ferr := t.folderID(ctx, owner, args.Folder)
		if ferr != nil {
			return "", ferr
		}
		page, lerr := t.mail.Messages(ctx, owner, webmail.ListQuery{
			FolderID: folderID, Limit: limit,
		})
		if lerr != nil {
			return "", lerr
		}
		result = summarize(page.Messages)
	default:
		return "", fmt.Errorf("unknown tool %q", call.Name)
	}
	if err != nil {
		return "", err
	}
	if len(result) > maxToolResult {
		result = result[:maxToolResult] + "\n… (truncated)"
	}
	return result, nil
}

// folderID resolves a folder name to its id. An empty name means "every
// folder" for the search and is answered with zero, which the search reads as
// no restriction; the listing needs a real folder and says so.
func (t *MailTools) folderID(ctx context.Context, owner, name string) (int64, error) {
	if strings.TrimSpace(name) == "" {
		return 0, nil
	}
	folders, err := t.mail.Folders(ctx, owner)
	if err != nil {
		return 0, err
	}
	for _, f := range folders {
		if strings.EqualFold(f.Name, strings.TrimSpace(name)) {
			return f.ID, nil
		}
	}
	return 0, fmt.Errorf("no folder named %q", name)
}

// summarize renders a message listing as lines the model can read: the id it
// needs for read_mail, the date, the sender and the subject.
func summarize(messages []webmail.Message) string {
	if len(messages) == 0 {
		return "No messages matched."
	}
	var b strings.Builder
	for _, m := range messages {
		fmt.Fprintf(&b, "[%d] %s — %s", m.ID, m.Date.Format("2006-01-02"), senderLabel(m))
		if m.Subject != "" {
			fmt.Fprintf(&b, " — %q", m.Subject)
		}
		if m.Attachments {
			b.WriteString(" (has attachments)")
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func senderLabel(m webmail.Message) string {
	name := strings.TrimSpace(m.FromName)
	address := strings.TrimSpace(m.From)
	switch {
	case name != "" && address != "":
		return fmt.Sprintf("%s <%s>", name, address)
	case name != "":
		return name
	default:
		return address
	}
}

// renderDetail renders one message for read_mail: the headers the model needs
// and the plain-text body, bounded so a very long message cannot crowd out
// the conversation.
func renderDetail(d webmail.MessageDetail) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Message %d\n", d.ID)
	if d.Date.IsZero() {
		b.WriteString("Date: (unknown)\n")
	} else {
		fmt.Fprintf(&b, "Date: %s\n", d.Date.Format(time.RFC1123Z))
	}
	if len(d.From) > 0 {
		fmt.Fprintf(&b, "From: %s\n", addressList(d.From))
	}
	if len(d.To) > 0 {
		fmt.Fprintf(&b, "To: %s\n", addressList(d.To))
	}
	if len(d.Cc) > 0 {
		fmt.Fprintf(&b, "Cc: %s\n", addressList(d.Cc))
	}
	if d.Subject != "" {
		fmt.Fprintf(&b, "Subject: %s\n", d.Subject)
	}
	if len(d.Attachments) > 0 {
		names := make([]string, 0, len(d.Attachments))
		for _, a := range d.Attachments {
			names = append(names, a.Filename)
		}
		fmt.Fprintf(&b, "Attachments: %s\n", strings.Join(names, ", "))
	}
	body := strings.TrimSpace(d.TextBody)
	if body == "" {
		body = "(the message has no plain-text body)"
	}
	const bodyLimit = 12000
	if len(body) > bodyLimit {
		body = body[:bodyLimit] + "\n… (truncated)"
	}
	b.WriteString("\n")
	b.WriteString(body)
	return b.String()
}

func addressList(addrs []webmail.Address) string {
	parts := make([]string, 0, len(addrs))
	for _, a := range addrs {
		if strings.TrimSpace(a.Name) != "" {
			parts = append(parts, fmt.Sprintf("%s <%s>", a.Name, a.Address))
			continue
		}
		parts = append(parts, a.Address)
	}
	return strings.Join(parts, ", ")
}

// BuildSystemPrompt assembles the system prompt: the assistant's role, the
// mailbox its tools act on, and — when the assistant is tied to a message, as
// it is by default in the composer — that message's headers and text, so the
// model can answer about the mail the user is looking at without having to
// fetch it first.
func BuildSystemPrompt(owner string, now time.Time, context *webmail.MessageDetail) string {
	var b strings.Builder
	b.WriteString("You are the mail assistant inside linchange, a mail server. ")
	b.WriteString("You help the signed-in user with their mail: answering questions about it, ")
	b.WriteString("finding messages, and summarizing or drafting around them.\n\n")
	fmt.Fprintf(&b, "Today is %s. The mailbox you are helping is %s.\n", now.Format("2006-01-02"), owner)
	b.WriteString("Use the tools to search and read mail; never invent a message, an id or a ")
	b.WriteString("content you have not seen through a tool. Answer in the user's language. ")
	b.WriteString("Keep answers concise unless the user asks for detail.\n")
	if context != nil {
		b.WriteString("\nThe user is composing around this message, which is your default topic:\n\n")
		b.WriteString(renderDetail(*context))
	}
	return b.String()
}

// ToolExecutor runs one tool call for the agent loop. The mailbox executor
// implements it; a test can substitute one that never touches a database.
type ToolExecutor interface {
	Execute(ctx context.Context, owner string, call ToolCall) (string, error)
}

// MaxToolRounds bounds how many tool round-trips one answer may take. The
// bound is what keeps a confused model from looping forever on the user's
// bill and the server's uptime.
const MaxToolRounds = 8

// Run drives one answer: it streams the model's output, executes the tool
// calls the model asks for, feeds the results back, and streams again until
// the model answers without tools or the bound is reached. Everything the
// user sees — text, reasoning, tool calls, tool results — goes through emit
// as it happens.
func Run(ctx context.Context, provider Provider, cfg OrgConfig, owner, system string, history []Msg, prompt string, tools ToolExecutor, emit func(Event) error) error {
	defs := ToolDefs()
	if len(toolsDef) == 0 {
		return toolsErr
	}
	msgs := make([]Msg, 0, len(history)+1)
	msgs = append(msgs, history...)
	msgs = append(msgs, Msg{Role: "user", Content: prompt})

	for round := 0; ; round++ {
		if round >= MaxToolRounds {
			return fmt.Errorf("ai: the answer needed more than %d tool rounds", MaxToolRounds)
		}
		var calls []ToolCall
		err := provider.Stream(ctx, cfg, system, msgs, defs, func(ev Event) error {
			if ev.Type == "tool_call" {
				calls = append(calls, ev.Call)
			}
			return emit(ev)
		})
		if err != nil {
			return err
		}
		if len(calls) == 0 {
			return nil
		}
		msgs = append(msgs, Msg{Role: "assistant", ToolCalls: calls})
		for _, call := range calls {
			result, err := tools.Execute(ctx, owner, call)
			if err != nil {
				// A failed call is answered to the model as an error string:
				// it can retry with different arguments or tell the user what
				// went wrong, and one bad call must not end the answer.
				result = "error: " + err.Error()
			}
			if err := emit(Event{Type: "tool_result", Text: call.Name, Result: result}); err != nil {
				return err
			}
			msgs = append(msgs, Msg{
				Role:       "tool",
				ToolCallID: call.ID,
				ToolName:   call.Name,
				Content:    result,
			})
		}
	}
}
