package ai

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/store"
)

// A chat is one conversation between a user and the assistant. It belongs to
// the address that started it — the organization never owns it — and is either
// tied to a message (the mail a composer was opened from) or generic.
//
// The rows are the conversation in full, tool turns included: the tools run in
// the browser, and their results come back as rows of role 'tool', so the
// provider's history on any continuation is exactly what the table holds.
type Chat struct {
	ID               int64     `db:"id" json:"id"`
	Owner            string    `db:"owner" json:"-"`
	Title            string    `db:"title" json:"title"`
	ContextMessageID int64     `db:"context_message_id" json:"context_message_id,omitempty"`
	ContextMailbox   string    `db:"context_mailbox" json:"context_mailbox,omitempty"`
	CreatedAt        time.Time `db:"created_at" json:"created_at"`
	UpdatedAt        time.Time `db:"updated_at" json:"updated_at"`
	// LastMessage is the newest message's content, a preview for the chat
	// list. It is not part of the table; the list query fills it in.
	LastMessage string `db:"last_message" json:"last_message,omitempty"`
}

// StoredToolCall is one tool call as the chat stores and re-renders it: the
// id the provider's next leg matches results by, what the model asked for,
// and — in the view the browser renders — what the user's session answered.
type StoredToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Result    string `json:"result,omitempty"`
}

// ChatMessage is one stored turn of a chat, as the table holds it.
type ChatMessage struct {
	ID         int64            `db:"id" json:"id"`
	ChatID     int64            `db:"chat_id" json:"chat_id"`
	Role       string           `db:"role" json:"role"`
	Content    string           `db:"content" json:"content"`
	Thinking   string           `db:"thinking" json:"thinking"`
	ToolCalls  []StoredToolCall `db:"-" json:"tool_calls,omitempty"`
	ToolCallID string           `db:"tool_call_id" json:"tool_call_id,omitempty"`
	ToolName   string           `db:"tool_name" json:"tool_name,omitempty"`
	CreatedAt  time.Time        `db:"created_at" json:"created_at"`
}

// MessageView is one turn as the browser renders it: the assistant's tool
// calls carry their results, folded in from the tool rows that answered them.
type MessageView struct {
	ID        int64            `json:"id"`
	Role      string           `json:"role"`
	Content   string           `json:"content"`
	Thinking  string           `json:"thinking"`
	ToolCalls []StoredToolCall `json:"tool_calls,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
}

// NewChatRequest is a chat the caller wants to start.
type NewChatRequest struct {
	Title            string
	ContextMessageID int64
	ContextMailbox   string
}

// Chats reads and writes the ai_chats and ai_chat_messages tables. Every
// operation is scoped to the owner address: one user's chats are invisible to
// another's, and an id that is not the caller's is a not-found, not a leak.
type Chats struct {
	db *sqlx.DB
}

// NewChats builds the chat repository.
func NewChats(db *sqlx.DB) *Chats { return &Chats{db: db} }

const chatColumns = `id, owner, title, context_message_id, context_mailbox, created_at, updated_at`

const messageColumns = `id, chat_id, role, content, thinking, tool_calls, tool_call_id, tool_name, created_at`

// Create starts a chat for the owner.
func (c *Chats) Create(ctx context.Context, owner string, req NewChatRequest) (Chat, error) {
	var out Chat
	err := c.db.GetContext(ctx, &out, `
		INSERT INTO ai_chats (owner, title, context_message_id, context_mailbox)
		VALUES ($1, $2, $3, $4)
		RETURNING `+chatColumns,
		owner, req.Title, req.ContextMessageID, req.ContextMailbox)
	if err != nil {
		return Chat{}, fmt.Errorf("ai: could not start the chat: %w", err)
	}
	return out, nil
}

// List returns the owner's chats, most recently touched first. When
// contextMessageID is positive the list is restricted to the chats tied to
// that message — how the composer finds the chat it is about. The newest
// assistant message's content rides along as a preview.
func (c *Chats) List(ctx context.Context, owner string, contextMessageID int64) ([]Chat, error) {
	q := `
		SELECT ` + chatColumns + `,
		       COALESCE((SELECT m.content FROM ai_chat_messages m
		         WHERE m.chat_id = ai_chats.id AND m.role = 'assistant'
		         ORDER BY m.id DESC LIMIT 1), '') AS last_message
		FROM ai_chats WHERE owner = $1`
	args := []any{owner}
	if contextMessageID > 0 {
		q += ` AND context_message_id = $2`
		args = append(args, contextMessageID)
	}
	q += ` ORDER BY updated_at DESC, id DESC`
	rows, err := c.db.QueryxContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("ai: could not list the chats: %w", err)
	}
	defer rows.Close()
	var out []Chat
	for rows.Next() {
		var ch Chat
		if err := rows.StructScan(&ch); err != nil {
			return nil, fmt.Errorf("ai: could not read a chat: %w", err)
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// Chat returns one chat and its messages, oldest first.
func (c *Chats) Chat(ctx context.Context, owner string, id int64) (Chat, []ChatMessage, error) {
	var ch Chat
	err := c.db.GetContext(ctx, &ch, `SELECT `+chatColumns+` FROM ai_chats WHERE id = $1 AND owner = $2`,
		id, owner)
	if errors.Is(err, sql.ErrNoRows) {
		return Chat{}, nil, store.ErrNotFound
	}
	if err != nil {
		return Chat{}, nil, fmt.Errorf("ai: could not read the chat: %w", err)
	}
	msgs, err := c.Messages(ctx, id)
	if err != nil {
		return Chat{}, nil, err
	}
	return ch, msgs, nil
}

// View returns one chat with its messages folded for rendering: the tool rows
// answered into the tool calls of the assistant turn that asked them.
func (c *Chats) View(ctx context.Context, owner string, id int64) (Chat, []MessageView, error) {
	ch, msgs, err := c.Chat(ctx, owner, id)
	if err != nil {
		return Chat{}, nil, err
	}
	return ch, mergeViews(msgs), nil
}

// mergeViews folds the stored rows into the turns the browser renders: a tool
// row fills the result of the call it answers, and the tool rows themselves do
// not appear as turns of their own.
func mergeViews(msgs []ChatMessage) []MessageView {
	var out []MessageView
	for _, m := range msgs {
		switch m.Role {
		case "tool":
			// Fold the result into the last assistant turn's matching call.
			for i := len(out) - 1; i >= 0; i-- {
				if out[i].Role != "assistant" {
					continue
				}
				for j := range out[i].ToolCalls {
					if out[i].ToolCalls[j].ID == m.ToolCallID {
						calls := append([]StoredToolCall(nil), out[i].ToolCalls...)
						calls[j].Result = m.Content
						out[i].ToolCalls = calls
						break
					}
				}
				break
			}
		case "assistant":
			out = append(out, MessageView{
				ID:        m.ID,
				Role:      m.Role,
				Content:   m.Content,
				Thinking:  m.Thinking,
				ToolCalls: append([]StoredToolCall(nil), m.ToolCalls...),
				CreatedAt: m.CreatedAt,
			})
		default:
			out = append(out, MessageView{
				ID:        m.ID,
				Role:      m.Role,
				Content:   m.Content,
				CreatedAt: m.CreatedAt,
			})
		}
	}
	return out
}

// Messages returns one chat's messages, oldest first, as stored.
func (c *Chats) Messages(ctx context.Context, chatID int64) ([]ChatMessage, error) {
	rows, err := c.db.QueryxContext(ctx, `
		SELECT `+messageColumns+` FROM ai_chat_messages WHERE chat_id = $1 ORDER BY id`, chatID)
	if err != nil {
		return nil, fmt.Errorf("ai: could not read the messages: %w", err)
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		var raw messageRow
		if err := rows.StructScan(&raw); err != nil {
			return nil, fmt.Errorf("ai: could not read a message: %w", err)
		}
		m, err := raw.message()
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// messageRow is the table shape of a message, with the tool calls still raw
// JSON: jsonb scans into []byte, and only then becomes the typed slice.
type messageRow struct {
	ID         int64     `db:"id"`
	ChatID     int64     `db:"chat_id"`
	Role       string    `db:"role"`
	Content    string    `db:"content"`
	Thinking   string    `db:"thinking"`
	ToolCalls  []byte    `db:"tool_calls"`
	ToolCallID string    `db:"tool_call_id"`
	ToolName   string    `db:"tool_name"`
	CreatedAt  time.Time `db:"created_at"`
}

func (row messageRow) message() (ChatMessage, error) {
	m := ChatMessage{
		ID:         row.ID,
		ChatID:     row.ChatID,
		Role:       row.Role,
		Content:    row.Content,
		Thinking:   row.Thinking,
		ToolCallID: row.ToolCallID,
		ToolName:   row.ToolName,
		CreatedAt:  row.CreatedAt,
	}
	if len(row.ToolCalls) > 0 {
		if err := json.Unmarshal(row.ToolCalls, &m.ToolCalls); err != nil {
			return ChatMessage{}, fmt.Errorf("ai: a stored tool call is broken: %w", err)
		}
	}
	return m, nil
}

// ProviderHistory rebuilds the conversation in the provider's canonical form:
// every stored turn, tool turns included, in the order they happened. This is
// what a continuation gives the model — the chat rows are the conversation.
func (c *Chats) ProviderHistory(ctx context.Context, owner string, chatID int64) ([]Msg, error) {
	if _, err := c.ownedChat(ctx, owner, chatID); err != nil {
		return nil, err
	}
	msgs, err := c.Messages(ctx, chatID)
	if err != nil {
		return nil, err
	}
	out := make([]Msg, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case "user", "assistant":
			msg := Msg{Role: m.Role, Content: m.Content}
			if len(m.ToolCalls) > 0 {
				msg.ToolCalls = make([]ToolCall, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					msg.ToolCalls = append(msg.ToolCalls, ToolCall{
						ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments,
					})
				}
			}
			out = append(out, msg)
		case "tool":
			out = append(out, Msg{
				Role:       "tool",
				Content:    m.Content,
				ToolCallID: m.ToolCallID,
				ToolName:   m.ToolName,
			})
		}
	}
	return out, nil
}

// RoundCount is how many tool legs the chat has taken: the assistant turns
// that asked for tools. The HTTP layer bounds the conversation with it, so a
// confused model cannot run up the bill across continuations either.
func (c *Chats) RoundCount(ctx context.Context, chatID int64) (int, error) {
	var n int
	err := c.db.GetContext(ctx, &n, `
		SELECT count(*) FROM ai_chat_messages
		WHERE chat_id = $1 AND role = 'assistant' AND tool_calls <> '[]'::jsonb`, chatID)
	if err != nil {
		return 0, fmt.Errorf("ai: counting the rounds failed: %w", err)
	}
	return n, nil
}

// Rename sets the chat's title.
func (c *Chats) Rename(ctx context.Context, owner string, id int64, title string) error {
	res, err := c.db.ExecContext(ctx,
		`UPDATE ai_chats SET title = $1, updated_at = now() WHERE id = $2 AND owner = $3`,
		title, id, owner)
	if err != nil {
		return fmt.Errorf("ai: could not rename the chat: %w", err)
	}
	return notFoundIfEmpty(res)
}

// Delete removes the chat and its messages.
func (c *Chats) Delete(ctx context.Context, owner string, id int64) error {
	res, err := c.db.ExecContext(ctx, `DELETE FROM ai_chats WHERE id = $1 AND owner = $2`, id, owner)
	if err != nil {
		return fmt.Errorf("ai: could not delete the chat: %w", err)
	}
	return notFoundIfEmpty(res)
}

// notFoundIfEmpty turns "no such chat for this owner" into the same
// not-found the reads answer with, so a write into another's chat is
// indistinguishable from a write into a chat that never existed.
func notFoundIfEmpty(res sql.Result) error {
	aff, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("ai: could not change the chat: %w", err)
	}
	if aff == 0 {
		return store.ErrNotFound
	}
	return nil
}

// ownedChat loads a chat and checks it is the owner's. Every write goes
// through it, so no caller can append into — or update — another's chat.
func (c *Chats) ownedChat(ctx context.Context, owner string, chatID int64) (Chat, error) {
	var ch Chat
	err := c.db.GetContext(ctx, &ch, `SELECT `+chatColumns+` FROM ai_chats WHERE id = $1 AND owner = $2`,
		chatID, owner)
	if errors.Is(err, sql.ErrNoRows) {
		return Chat{}, store.ErrNotFound
	}
	if err != nil {
		return Chat{}, fmt.Errorf("ai: could not read the chat: %w", err)
	}
	return ch, nil
}

// AppendInput is one message the caller stores: a user turn, an assistant
// turn — empty at first, filled in place as an answer streams — or a tool
// turn, the browser's answer to one tool call.
type AppendInput struct {
	Role       string
	Content    string
	Thinking   string
	ToolCalls  []StoredToolCall
	ToolCallID string
	ToolName   string
}

// Append stores one message and returns it. An empty title is filled from the
// first user message, so a chat the user never named still shows what it is
// about in the list.
func (c *Chats) Append(ctx context.Context, owner string, chatID int64, in AppendInput) (ChatMessage, error) {
	switch in.Role {
	case "user", "assistant", "tool":
	default:
		return ChatMessage{}, fmt.Errorf("%w: a chat message is a user, an assistant or a tool turn", ErrInvalid)
	}
	if in.Role == "tool" && strings.TrimSpace(in.ToolCallID) == "" {
		return ChatMessage{}, fmt.Errorf("%w: a tool answer names the call it answers", ErrInvalid)
	}
	if _, err := c.ownedChat(ctx, owner, chatID); err != nil {
		return ChatMessage{}, err
	}
	if in.Role == "user" {
		if err := c.autoTitle(ctx, chatID, in.Content); err != nil {
			return ChatMessage{}, err
		}
	}
	callsJSON, err := json.Marshal(in.ToolCalls)
	if err != nil {
		return ChatMessage{}, fmt.Errorf("ai: could not encode the tool calls: %w", err)
	}
	if len(in.ToolCalls) == 0 {
		callsJSON = []byte(`[]`)
	}
	var raw messageRow
	err = c.db.GetContext(ctx, &raw, `
		INSERT INTO ai_chat_messages (chat_id, role, content, thinking, tool_calls, tool_call_id, tool_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING `+messageColumns,
		chatID, in.Role, in.Content, in.Thinking, callsJSON, in.ToolCallID, in.ToolName)
	if err != nil {
		return ChatMessage{}, fmt.Errorf("ai: could not append the message: %w", err)
	}
	m, err := raw.message()
	if err != nil {
		return ChatMessage{}, err
	}
	if err := c.touch(ctx, chatID); err != nil {
		return ChatMessage{}, err
	}
	return m, nil
}

// UpdateMessage fills in one message's streaming state: the answer text, the
// reasoning, the tool calls, each only when given. It updates the one row
// being written — never the chat's other rows — which is what keeps an
// incremental save cheap.
func (c *Chats) UpdateMessage(ctx context.Context, owner string, chatID, messageID int64, content, thinking *string, calls []StoredToolCall) error {
	if _, err := c.ownedChat(ctx, owner, chatID); err != nil {
		return err
	}
	sets := make([]string, 0, 3)
	args := make([]any, 0, 5)
	n := 0
	if content != nil {
		n++
		sets = append(sets, fmt.Sprintf(`content = $%d`, n))
		args = append(args, *content)
	}
	if thinking != nil {
		n++
		sets = append(sets, fmt.Sprintf(`thinking = $%d`, n))
		args = append(args, *thinking)
	}
	if calls != nil {
		callsJSON, err := json.Marshal(calls)
		if err != nil {
			return fmt.Errorf("ai: could not encode the tool calls: %w", err)
		}
		n++
		sets = append(sets, fmt.Sprintf(`tool_calls = $%d`, n))
		args = append(args, callsJSON)
	}
	if len(sets) == 0 {
		return nil
	}
	n++ // the message id
	n++ // the chat id
	n++ // the owner
	args = append(args, messageID, chatID, owner)
	q := fmt.Sprintf(`
		UPDATE ai_chat_messages SET %s
		WHERE id = $%d AND chat_id = $%d
		  AND EXISTS (SELECT 1 FROM ai_chats WHERE id = $%d AND owner = $%d)`,
		strings.Join(sets, ", "), n-2, n-1, n-1, n)
	res, err := c.db.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("ai: could not update the message: %w", err)
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("ai: could not update the message: %w", err)
	}
	if aff == 0 {
		return store.ErrNotFound
	}
	return c.touch(ctx, chatID)
}

// autoTitle seeds the chat's title from its first user message.
func (c *Chats) autoTitle(ctx context.Context, chatID int64, content string) error {
	var title string
	err := c.db.GetContext(ctx, &title, `SELECT title FROM ai_chats WHERE id = $1`, chatID)
	if err != nil {
		return fmt.Errorf("ai: could not read the chat: %w", err)
	}
	if title != "" {
		return nil
	}
	seed := firstLine(content)
	if runes := []rune(seed); len(runes) > 60 {
		seed = string(runes[:60])
	}
	if _, err := c.db.ExecContext(ctx, `UPDATE ai_chats SET title = $1 WHERE id = $2`, seed, chatID); err != nil {
		return fmt.Errorf("ai: could not title the chat: %w", err)
	}
	return nil
}

func (c *Chats) touch(ctx context.Context, chatID int64) error {
	if _, err := c.db.ExecContext(ctx, `UPDATE ai_chats SET updated_at = now() WHERE id = $1`, chatID); err != nil {
		return fmt.Errorf("ai: could not touch the chat: %w", err)
	}
	return nil
}

// firstLine is the seed of a chat title: the first line of the first message,
// trimmed. A title is a hint, not a record — the conversation is the record.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
