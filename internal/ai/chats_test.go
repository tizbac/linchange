package ai_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/ai"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
)

func chatRepo(t *testing.T) (*ai.Chats, *sqlx.DB) {
	t.Helper()
	db := testdb.Migrated(t)
	return ai.NewChats(db), db
}

func newChat(t *testing.T, chats *ai.Chats, owner string) int64 {
	t.Helper()
	chat, err := chats.Create(context.Background(), owner, ai.NewChatRequest{})
	if err != nil {
		t.Fatalf("creating the chat: %v", err)
	}
	return chat.ID
}

// The conversation is stored whole: the user's message, the assistant's answer,
// and the tool turns between them — the browser's answers to the calls the
// model asked for. The rows are the conversation, in order.
func TestChatStoresToolTurns(t *testing.T) {
	chats, _ := chatRepo(t)
	ctx := context.Background()
	id := newChat(t, chats, "alice@example.com")

	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{
		Role: "user", Content: "find the invoices",
	}); err != nil {
		t.Fatal(err)
	}
	assistant, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{
		Role:      "assistant",
		ToolCalls: []ai.StoredToolCall{{ID: "call_1", Name: "search_mail", Arguments: `{"query":"invoice"}`}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{
		Role: "tool", Content: "[12] the invoice", ToolCallID: "call_1", ToolName: "search_mail",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{
		Role: "assistant", Content: "Found two invoices.", Thinking: "I searched.",
	}); err != nil {
		t.Fatal(err)
	}

	// The provider's history is the stored conversation, in order, with the
	// assistant's calls and the tool's answer in the shapes the provider reads.
	history, err := chats.ProviderHistory(ctx, "alice@example.com", id)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 4 {
		t.Fatalf("history = %d messages, want 4", len(history))
	}
	if history[0].Role != "user" || history[0].Content != "find the invoices" {
		t.Errorf("first = %+v", history[0])
	}
	if len(history[1].ToolCalls) != 1 || history[1].ToolCalls[0].ID != "call_1" {
		t.Errorf("assistant turn = %+v, want its call", history[1])
	}
	if history[2].Role != "tool" || history[2].ToolCallID != "call_1" || history[2].Content != "[12] the invoice" {
		t.Errorf("tool turn = %+v", history[2])
	}
	if history[3].Role != "assistant" || history[3].Content != "Found two invoices." {
		t.Errorf("last = %+v", history[3])
	}

	// The rendered view folds the tool's answer into the call that asked for
	// it: the panel shows one card per call, with its result.
	_, views, err := chats.View(ctx, "alice@example.com", id)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 3 {
		t.Fatalf("views = %d, want the tool turn folded away", len(views))
	}
	if len(views[1].ToolCalls) != 1 || views[1].ToolCalls[0].Result != "[12] the invoice" {
		t.Errorf("view = %+v, want the result folded into the call", views[1])
	}
	if views[2].Thinking != "I searched." {
		t.Errorf("view = %+v, want the reasoning", views[2])
	}
	_ = assistant
}

// A streaming answer is written into the one row it belongs to: the placeholder
// exists from the first token and is filled in place, never by rewriting the
// chat.
func TestChatIncrementalUpdate(t *testing.T) {
	chats, _ := chatRepo(t)
	ctx := context.Background()
	id := newChat(t, chats, "alice@example.com")

	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "user", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	placeholder, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "assistant"})
	if err != nil {
		t.Fatal(err)
	}

	text := "Hello"
	if err := chats.UpdateMessage(ctx, "alice@example.com", id, placeholder.ID, &text, nil, nil); err != nil {
		t.Fatal(err)
	}
	text = "Hello there"
	thinking := "Being polite."
	calls := []ai.StoredToolCall{{ID: "c1", Name: "list_mail", Arguments: "{}"}}
	if err := chats.UpdateMessage(ctx, "alice@example.com", id, placeholder.ID, &text, &thinking, calls); err != nil {
		t.Fatal(err)
	}

	msgs, err := chats.Messages(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want the two turns", len(msgs))
	}
	last := msgs[1]
	if last.Content != "Hello there" || last.Thinking != "Being polite." {
		t.Errorf("message = %+v", last)
	}
	if len(last.ToolCalls) != 1 || last.ToolCalls[0].ID != "c1" {
		t.Errorf("tool calls = %+v", last.ToolCalls)
	}
}

// The round bound is counted across the whole conversation: the assistant turns
// that asked for tools, however many legs it took to get them.
func TestChatRoundCount(t *testing.T) {
	chats, _ := chatRepo(t)
	ctx := context.Background()
	id := newChat(t, chats, "alice@example.com")

	for i := 0; i < 3; i++ {
		if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "user", Content: "again"}); err != nil {
			t.Fatal(err)
		}
		if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{
			Role:      "assistant",
			ToolCalls: []ai.StoredToolCall{{ID: "c", Name: "list_mail", Arguments: "{}"}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{
			Role: "tool", Content: "x", ToolCallID: "c", ToolName: "list_mail",
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A plain answer does not count as a round.
	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "assistant", Content: "done"}); err != nil {
		t.Fatal(err)
	}

	rounds, err := chats.RoundCount(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if rounds != 3 {
		t.Errorf("rounds = %d, want 3", rounds)
	}
}

// One user's chats are invisible to another's: a write into another's chat is
// a not-found, and so is a read.
func TestChatIsScopedToItsOwner(t *testing.T) {
	chats, _ := chatRepo(t)
	ctx := context.Background()
	id := newChat(t, chats, "alice@example.com")

	if _, err := chats.Append(ctx, "bob@example.com", id, ai.AppendInput{Role: "user", Content: "hi"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob appending = %v, want not-found", err)
	}
	if _, _, err := chats.Chat(ctx, "bob@example.com", id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob reading = %v, want not-found", err)
	}
	if err := chats.Rename(ctx, "bob@example.com", id, "stolen"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob renaming = %v, want not-found", err)
	}
	if err := chats.Delete(ctx, "bob@example.com", id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob deleting = %v, want not-found", err)
	}
	// The owner still has it.
	chat, _, err := chats.Chat(ctx, "alice@example.com", id)
	if err != nil || chat.ID != id {
		t.Fatalf("alice's chat = %v %v", chat, err)
	}
}

// The list is the owner's, most recent first, and the tie filter finds the chat
// the composer is about.
func TestChatListAndTieFilter(t *testing.T) {
	chats, _ := chatRepo(t)
	ctx := context.Background()

	generic, err := chats.Create(ctx, "alice@example.com", ai.NewChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	tied, err := chats.Create(ctx, "alice@example.com", ai.NewChatRequest{ContextMessageID: 42})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{generic.ID, tied.ID} {
		if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "user", Content: "hello there"}); err != nil {
			t.Fatal(err)
		}
	}

	all, err := chats.List(ctx, "alice@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("list = %d, want 2", len(all))
	}
	// The title is seeded from the first message: the list shows what each
	// chat is about without the user naming it.
	for _, chat := range all {
		if chat.Title != "hello there" {
			t.Errorf("chat %d title = %q", chat.ID, chat.Title)
		}
	}

	tiedOnly, err := chats.List(ctx, "alice@example.com", 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(tiedOnly) != 1 || tiedOnly[0].ID != tied.ID {
		t.Errorf("tied list = %+v, want only the tied chat", tiedOnly)
	}
}

// The messages the API refuses: a turn that is not a turn, and a tool answer
// that does not name the call it answers.
func TestChatAppendValidation(t *testing.T) {
	chats, _ := chatRepo(t)
	ctx := context.Background()
	id := newChat(t, chats, "alice@example.com")

	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "system", Content: "x"}); !errors.Is(err, ai.ErrInvalid) {
		t.Errorf("system turn = %v, want invalid", err)
	}
	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "tool", Content: "x"}); !errors.Is(err, ai.ErrInvalid) {
		t.Errorf("nameless tool turn = %v, want invalid", err)
	}
}

// Renaming and deleting behave: the title sticks, and the chat and its messages
// go together.
func TestChatRenameAndDelete(t *testing.T) {
	chats, db := chatRepo(t)
	ctx := context.Background()
	id := newChat(t, chats, "alice@example.com")
	if _, err := chats.Append(ctx, "alice@example.com", id, ai.AppendInput{Role: "user", Content: "x"}); err != nil {
		t.Fatal(err)
	}

	if err := chats.Rename(ctx, "alice@example.com", id, "The invoices"); err != nil {
		t.Fatal(err)
	}
	chat, _, err := chats.Chat(ctx, "alice@example.com", id)
	if err != nil || chat.Title != "The invoices" {
		t.Fatalf("after rename = %+v %v", chat, err)
	}

	if err := chats.Delete(ctx, "alice@example.com", id); err != nil {
		t.Fatal(err)
	}
	var messages int
	db.Get(&messages, `SELECT count(*) FROM ai_chat_messages WHERE chat_id = $1`, id)
	if messages != 0 {
		t.Errorf("messages left after delete = %d", messages)
	}
}
