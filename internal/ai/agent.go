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
  },
  {
    "name": "list_events",
    "description": "List calendar events in a time window, with their ids. Search the calendar by words in the summary or location with the query field, or leave it out to see everything in the window.",
    "input_schema": {
      "type": "object",
      "properties": {
        "calendar": {
          "type": "string",
          "description": "Optional calendar name to restrict the listing to. Omit to look at every calendar the user can read."
        },
        "from": {
          "type": "string",
          "description": "Optional window start, RFC3339 or YYYY-MM-DD. Defaults to now."
        },
        "to": {
          "type": "string",
          "description": "Optional window end, RFC3339 or YYYY-MM-DD. Defaults to one week from now."
        },
        "query": {
          "type": "string",
          "description": "Optional words the summary or location must contain."
        },
        "limit": {
          "type": "integer",
          "description": "Optional maximum number of events to return, between 1 and 50. Defaults to 20."
        }
      }
    }
  },
  {
    "name": "read_event",
    "description": "Read one calendar event in full: summary, time, location, description and attendees. Use the event id that list_events returned.",
    "input_schema": {
      "type": "object",
      "properties": {
        "id": {
          "type": "integer",
          "description": "The event id."
        }
      },
      "required": ["id"]
    }
  },
  {
    "name": "create_event",
    "description": "Create a calendar event. It is saved, not invited: nobody is notified unless the user asks for an invitation separately.",
    "input_schema": {
      "type": "object",
      "properties": {
        "calendar": {
          "type": "string",
          "description": "Optional calendar name. Defaults to the user's default calendar."
        },
        "summary": {
          "type": "string",
          "description": "What the event is, for example the meeting title."
        },
        "start": {
          "type": "string",
          "description": "When it starts, RFC3339 (2026-01-02T15:00:00Z) or a date for an all-day event."
        },
        "end": {
          "type": "string",
          "description": "When it ends, same shape as start. For an all-day event the end date is exclusive."
        },
        "all_day": {
          "type": "boolean",
          "description": "True for an event without an hour, like a holiday. Defaults to false."
        },
        "location": {
          "type": "string",
          "description": "Optional place, for example a room or an address."
        },
        "description": {
          "type": "string",
          "description": "Optional longer text about the event."
        }
      },
      "required": ["summary", "start", "end"]
    }
  },
  {
    "name": "update_event",
    "description": "Change an existing event: move it, rename it, give it a location or a description, or cancel it. Only the fields given are changed.",
    "input_schema": {
      "type": "object",
      "properties": {
        "id": {
          "type": "integer",
          "description": "The event id, as list_events or read_event returned it."
        },
        "summary": {"type": "string", "description": "Optional new title."},
        "start": {"type": "string", "description": "Optional new start, RFC3339 or YYYY-MM-DD."},
        "end": {"type": "string", "description": "Optional new end, RFC3339 or YYYY-MM-DD."},
        "location": {"type": "string", "description": "Optional new location."},
        "description": {"type": "string", "description": "Optional new description."},
        "cancelled": {
          "type": "boolean",
          "description": "True to cancel the event, keeping the row so attendees see it was called off."
        }
      },
      "required": ["id"]
    }
  },
  {
    "name": "list_contacts",
    "description": "List the people in an address book, with their card ids. The user's personal book is the default.",
    "input_schema": {
      "type": "object",
      "properties": {
        "book": {
          "type": "string",
          "description": "Optional address book name. Omit for the personal book."
        },
        "limit": {
          "type": "integer",
          "description": "Optional maximum number of contacts to return, between 1 and 50. Defaults to 20."
        }
      }
    }
  },
  {
    "name": "search_contacts",
    "description": "Find people in the address books by name, email, organization or notes. Returns the card ids that read_contact and update_contact need.",
    "input_schema": {
      "type": "object",
      "properties": {
        "query": {
          "type": "string",
          "description": "The words to look for, for example a name or a company."
        },
        "book": {
          "type": "string",
          "description": "Optional address book name to restrict the search to. Omit to search the personal book."
        },
        "limit": {
          "type": "integer",
          "description": "Optional maximum number of contacts to return, between 1 and 50. Defaults to 20."
        }
      },
      "required": ["query"]
    }
  },
  {
    "name": "read_contact",
    "description": "Read one contact card in full: name, addresses, phones, organization and notes.",
    "input_schema": {
      "type": "object",
      "properties": {
        "id": {
          "type": "integer",
          "description": "The card id, as list_contacts or search_contacts returned it."
        },
        "book": {
          "type": "integer",
          "description": "Optional id of the book the card lives in, when it is not the personal one."
        }
      },
      "required": ["id"]
    }
  },
  {
    "name": "create_contact",
    "description": "Add a person to an address book. The personal book is the default.",
    "input_schema": {
      "type": "object",
      "properties": {
        "display_name": {
          "type": "string",
          "description": "The person's name, for example as it should appear in the book."
        },
        "email": {
          "type": "string",
          "description": "Optional email address."
        },
        "phone": {
          "type": "string",
          "description": "Optional phone number."
        },
        "organization": {
          "type": "string",
          "description": "Optional company or organization."
        },
        "book": {
          "type": "string",
          "description": "Optional address book name. Defaults to the personal book."
        }
      },
      "required": ["display_name"]
    }
  },
  {
    "name": "update_contact",
    "description": "Change fields of an existing contact card. Only the fields given are changed; everything else on the card is kept.",
    "input_schema": {
      "type": "object",
      "properties": {
        "id": {
          "type": "integer",
          "description": "The card id, as search_contacts returned it."
        },
        "book": {
          "type": "integer",
          "description": "Optional id of the book the card lives in, when it is not the personal one."
        },
        "display_name": {"type": "string", "description": "Optional new name."},
        "email": {"type": "string", "description": "Optional new email address, replacing the current ones."},
        "phone": {"type": "string", "description": "Optional new phone number, replacing the current ones."},
        "organization": {"type": "string", "description": "Optional new organization."},
        "title": {"type": "string", "description": "Optional new job title."},
        "notes": {"type": "string", "description": "Optional new notes."}
      },
      "required": ["id"]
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

// renderDetail renders one message for the system prompt: the headers the
// model needs and the plain-text body, bounded so a very long message cannot
// crowd out the conversation.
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
	b.WriteString("finding messages, and summarizing or drafting around them. You can also ")
	b.WriteString("look at, search and change their calendar events and address books.\n\n")
	fmt.Fprintf(&b, "Today is %s. The mailbox you are helping is %s.\n", now.Format("2006-01-02"), owner)
	b.WriteString("Use the tools to search and read mail, and to list, read, create or update ")
	b.WriteString("calendar events and contacts; never invent a message, an event, a contact, ")
	b.WriteString("an id or a content you have not seen through a tool. Answer in the user's ")
	b.WriteString("language. Keep answers concise unless the user asks for detail.\n")
	if context != nil {
		b.WriteString("\nThe user is composing around this message, which is your default topic:\n\n")
		b.WriteString(renderDetail(*context))
	}
	return b.String()
}

// MaxToolRounds bounds how many tool round-trips one answer may take, counted
// across the whole conversation: the bound is what keeps a confused model from
// looping forever on the user's bill and the server's uptime. It is generous
// because the tools reach the calendar and the address books too, and a task
// like "find Mara's card and put lunch on her calendar" is legitimately
// several rounds.
const MaxToolRounds = 12

// RunLeg streams one leg of the conversation: the history goes to the provider,
// and everything the model produces — text, reasoning, tool calls — goes out
// through emit as it happens. When the model asked for tools, their calls come
// back; the loop that runs them is the browser's, which answers them against
// the user's own session and sends the results back as the next leg's input.
//
// The server never executes a tool: it carries one leg of the conversation and
// nothing else. That is the point — the tools are the same API calls the user's
// own interface makes, with the user's own rights, and a compromised or merely
// confused model gains nothing the signed-in user could not do themselves.
func RunLeg(ctx context.Context, provider Provider, cfg OrgConfig, system string, msgs []Msg, emit func(Event) error) ([]ToolCall, error) {
	defs := ToolDefs()
	if len(toolsDef) == 0 {
		return nil, toolsErr
	}
	var calls []ToolCall
	err := provider.Stream(ctx, cfg, system, msgs, defs, func(ev Event) error {
		if ev.Type == "tool_call" {
			calls = append(calls, ev.Call)
		}
		return emit(ev)
	})
	if err != nil {
		return nil, err
	}
	return calls, nil
}
