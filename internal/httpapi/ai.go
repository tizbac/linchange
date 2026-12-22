package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/ai"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/webmail"
)

// mountAI routes the assistant: the status the composer asks before the first
// message, the chat endpoint that streams the organization's configured
// provider's answer back to the browser, and the stored conversations — the
// chats and their messages, which belong to the signed-in address.
func (s *Server) mountAI(r chi.Router) {
	r.Route("/ai", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Get("/status", s.handleAIStatus)
		r.Post("/chat", s.handleAIChat)
		// The forward to a provider the user configured in the browser: the
		// personal mode's endpoint, which the browser cannot reach itself.
		// Authentication rides with it, and so does the deployment's allowlist.
		r.Post("/proxy", s.handleAIProxy)
		r.Get("/chats", s.handleListAIChats)
		r.Post("/chats", s.handleCreateAIChat)
		r.Route("/chats/{id}", func(r chi.Router) {
			r.Get("/", s.handleGetAIChat)
			r.Patch("/", s.handleRenameAIChat)
			r.Delete("/", s.handleDeleteAIChat)
			r.Post("/messages", s.handleAppendAIChatMessage)
			r.Patch("/messages/{messageId}", s.handleUpdateAIChatMessage)
		})
	})
}

// --- organization configuration (admin) --------------------------------------

// aiConfigView is what the administration UI may see: everything about the
// configuration except the key. The key is write-only by design — an admin can
// set it and replace it, and the server can use it, but no API ever returns
// it, so a compromised or snooping admin session cannot read it back out.
type aiConfigView struct {
	Configured bool   `json:"configured"`
	Provider   string `json:"provider,omitempty"`
	BaseURL    string `json:"baseUrl,omitempty"`
	Model      string `json:"model,omitempty"`
	// EmbeddingModel is the organization's override for the model its members'
	// mail and files are embedded with. Empty means the deployment's default.
	EmbeddingModel string `json:"embeddingModel,omitempty"`
	Enabled        bool   `json:"enabled"`
	HasKey         bool   `json:"hasKey"`
}

func (s *Server) handleGetWorkgroupAIConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid workgroup id")
		return
	}
	cfg, err := s.ai.Get(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeJSON(w, http.StatusOK, aiConfigView{})
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the AI configuration")
		return
	}
	s.writeJSON(w, http.StatusOK, aiConfigView{
		Configured:     true,
		Provider:       cfg.Provider,
		BaseURL:        cfg.BaseURL,
		Model:          cfg.Model,
		EmbeddingModel: cfg.EmbeddingModel,
		Enabled:        cfg.Enabled,
		HasKey:         cfg.APIKey != "",
	})
}

func (s *Server) handlePutWorkgroupAIConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid workgroup id")
		return
	}
	if err := s.requireWorkgroupAdmin(r, id); err != nil {
		s.writeError(w, http.StatusForbidden, "only an administrator of that organization may change its AI assistant settings")
		return
	}
	var in struct {
		Provider       string `json:"provider"`
		BaseURL        string `json:"baseUrl"`
		Model          string `json:"model"`
		APIKey         string `json:"apiKey"`
		EmbeddingModel string `json:"embeddingModel"`
		Enabled        *bool  `json:"enabled"`
	}
	if err := decodeAdmin(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if in.Provider != ai.ProviderOpenAI && in.Provider != ai.ProviderAnthropic {
		s.writeError(w, http.StatusBadRequest, "the provider must be openai or anthropic")
		return
	}
	if strings.TrimSpace(in.Model) == "" {
		s.writeError(w, http.StatusBadRequest, "a model is required")
		return
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	err := s.ai.Put(r.Context(), ai.OrgConfig{
		WorkgroupID:    id,
		Provider:       in.Provider,
		BaseURL:        strings.TrimSpace(in.BaseURL),
		Model:          strings.TrimSpace(in.Model),
		APIKey:         strings.TrimSpace(in.APIKey),
		EmbeddingModel: strings.TrimSpace(in.EmbeddingModel),
		Enabled:        enabled,
	})
	if errors.Is(err, ai.ErrInvalid) {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not save the AI configuration")
		return
	}
	cfg, err := s.ai.Get(r.Context(), id)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read back the AI configuration")
		return
	}
	s.writeJSON(w, http.StatusOK, aiConfigView{
		Configured:     true,
		Provider:       cfg.Provider,
		BaseURL:        cfg.BaseURL,
		Model:          cfg.Model,
		EmbeddingModel: cfg.EmbeddingModel,
		Enabled:        cfg.Enabled,
		HasKey:         cfg.APIKey != "",
	})
}

func (s *Server) handleDeleteWorkgroupAIConfig(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid workgroup id")
		return
	}
	if err := s.requireWorkgroupAdmin(r, id); err != nil {
		s.writeError(w, http.StatusForbidden, "only an administrator of that organization may change its AI assistant settings")
		return
	}
	if err := s.ai.Delete(r.Context(), id); err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not remove the AI configuration")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- the chat endpoint ---------------------------------------------------------

// maxAIChatBody bounds one chat request: a leg's input plus what the browser
// sends back. The bound is generous — tool results are bounded per message —
// but finite.
const maxAIChatBody = 1 << 20

// maxAIMessageChars bounds one message of the conversation, so a pasted novel
// cannot eat the model's context window in one turn.
const maxAIMessageChars = 32768

// maxAIToolResultChars bounds one tool result the browser sends back: the
// browser's tools answer with listings and message bodies, and a tool that
// answered with everything must not flood the next leg.
const maxAIToolResultChars = 32768

// handleAIStatus answers "is there an assistant for me to talk to": whether
// the caller's organization — or the deployment, when the organization
// configured nothing — set one up, and which provider and model it chose. It
// also answers the same question for AI search, so the composer and the mail
// list can offer both toggles from one call. It carries no secret and no mail.
func (s *Server) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	resp := map[string]any{"configured": false}
	cfg, err := s.ai.ResolveForAddress(r.Context(), who.Address)
	switch {
	case err == nil:
		resp["configured"] = true
		resp["provider"] = cfg.Provider
		resp["model"] = cfg.Model
		resp["baseUrl"] = cfg.BaseURL
		resp["source"] = cfg.Source
	case !errors.Is(err, store.ErrNotFound):
		s.writeError(w, http.StatusInternalServerError, "could not read the AI configuration")
		return
	}
	search := map[string]any{"enabled": false, "available": false}
	if s.embeddings != nil {
		search["enabled"] = s.embeddings.Enabled()
		search["available"] = s.embeddings.Available()
	}
	resp["search"] = search
	s.writeJSON(w, http.StatusOK, resp)
}

// handleAIChat carries one leg of the conversation and streams the model's
// output back as server-sent events: delta (answer text), thinking (reasoning
// text) and tool_call (an invocation the model asked for), with done or error
// at the end.
//
// The server runs no tools. When the model asks for one, the leg ends with the
// call in the stream, the browser runs it against the user's own session — the
// same API calls the user's interface makes, with the user's own rights — and
// posts the results back as the next leg's input. The conversation, tool turns
// included, lives in the user's stored chat: the history a leg is given is
// exactly what the chat rows hold.
func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())

	cfg, err := s.ai.ResolveForAddress(r.Context(), who.Address)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusConflict, "your organization has not set up the AI assistant")
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the AI configuration")
		return
	}
	provider, err := ai.ProviderFor(cfg)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "the AI configuration is not usable")
		return
	}

	// An organization-configured endpoint is tenant-supplied: it gets the same
	// guarded client and deployment allowlist as the personal proxy, so an
	// organization administrator cannot point the server at loopback,
	// link-local or other internal addresses. The deployment-wide endpoint
	// from the configuration file is operator-controlled and stays trusted.
	providerCtx := r.Context()
	if cfg.WorkgroupID != 0 || cfg.Source == ai.SourceOrganization {
		allow, aerr := s.aiProxyHosts.Allowlist(r.Context())
		if aerr != nil {
			s.writeError(w, http.StatusInternalServerError, "could not read the allowed provider hosts")
			return
		}
		providerCtx = ai.WithHTTPClient(ai.WithProxyAllowlist(providerCtx, allow), s.aiProxyClient)
	}

	var in struct {
		ChatID      int64  `json:"chat_id"`
		Prompt      string `json:"prompt"`
		ToolResults []struct {
			CallID  string `json:"call_id"`
			Name    string `json:"name"`
			Content string `json:"content"`
		} `json:"tool_results"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAIChatBody)
	// strictJSON rather than decodeJSON: the decode helper wraps the body in
	// the authentication limit, which is sized for credentials, not for a
	// conversation — this handler already bounded the body above.
	if err := strictJSON(r).Decode(&in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	// The conversation is stored: a leg belongs to a chat, and the chat is the
	// history. An ephemeral conversation is the one thing the assistant no
	// longer has — closing the panel keeps the chat, and so does a restart.
	if in.ChatID <= 0 {
		s.writeError(w, http.StatusBadRequest, "the conversation is stored: start it with POST /ai/chats")
		return
	}
	chat, _, cerr := s.aiChats.Chat(r.Context(), who.Address, in.ChatID)
	if errors.Is(cerr, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no such chat")
		return
	}
	if cerr != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the chat")
		return
	}

	// The round bound, counted across the whole conversation: the bound is what
	// keeps a confused model from looping forever on the user's bill, and it
	// holds across continuations, not just within one stream.
	rounds, rerr := s.aiChats.RoundCount(r.Context(), in.ChatID)
	if rerr != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the chat")
		return
	}
	if rounds >= ai.MaxToolRounds {
		s.writeError(w, http.StatusConflict,
			fmt.Sprintf("the answer needed more than %d tool rounds", ai.MaxToolRounds))
		return
	}

	// This leg's input is stored before the model is asked: the user's message,
	// or the tool results the browser's session produced.
	if len(in.ToolResults) == 0 {
		prompt := strings.TrimSpace(in.Prompt)
		if prompt == "" {
			s.writeError(w, http.StatusBadRequest, "an empty message")
			return
		}
		if len(prompt) > maxAIMessageChars {
			s.writeError(w, http.StatusBadRequest, "a message is too long")
			return
		}
		if _, aerr := s.aiChats.Append(r.Context(), who.Address, in.ChatID,
			ai.AppendInput{Role: "user", Content: prompt}); aerr != nil {
			s.writeError(w, http.StatusInternalServerError, "could not store the message")
			return
		}
	} else {
		for _, res := range in.ToolResults {
			if strings.TrimSpace(res.CallID) == "" {
				s.writeError(w, http.StatusBadRequest, "a tool result names the call it answers")
				return
			}
			if len(res.Content) > maxAIToolResultChars {
				s.writeError(w, http.StatusBadRequest, "a tool result is too long")
				return
			}
			if _, aerr := s.aiChats.Append(r.Context(), who.Address, in.ChatID,
				ai.AppendInput{Role: "tool", Content: res.Content, ToolCallID: res.CallID, ToolName: res.Name}); aerr != nil {
				s.writeError(w, http.StatusInternalServerError, "could not store the message")
				return
			}
		}
	}

	// The system prompt: the chat's tie, read the way the composer's tie is —
	// the caller's mailbox, or a shared one they hold read access to. A tie
	// that cannot be read is refused rather than silently dropped: answering
	// "about this email" without the email would be worse than saying so.
	var contextMsg *webmail.MessageDetail
	if chat.ContextMessageID > 0 {
		owner := who.Address
		if mb := strings.ToLower(strings.TrimSpace(chat.ContextMailbox)); mb != "" && mb != who.Address {
			access, aerr := s.grants.Access(r.Context(), s.db, mb, who.Address)
			if aerr != nil || !access.AtLeast(policy.GrantRead) {
				s.writeError(w, http.StatusForbidden, "you may not read that mailbox")
				return
			}
			owner = mb
		}
		detail, derr := s.mail.Message(r.Context(), owner, chat.ContextMessageID)
		if derr != nil {
			s.writeError(w, http.StatusNotFound, "the message the chat is tied to cannot be read")
			return
		}
		contextMsg = &detail
	}
	system := ai.BuildSystemPrompt(who.Address, time.Now(), contextMsg)

	// The conversation the model is given: every stored turn, tool turns
	// included, in the order they happened.
	msgs, herr := s.aiChats.ProviderHistory(r.Context(), who.Address, in.ChatID)
	if herr != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the chat")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	send := func(eventType string, payload any) bool {
		data, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, data); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	// The assistant's row for this leg exists from the first token: empty, and
	// filled in place as the answer streams — one row, updated at most about
	// once a second, never a rewrite of the chat.
	placeholder, aerr := s.aiChats.Append(r.Context(), who.Address, in.ChatID, ai.AppendInput{Role: "assistant"})
	if aerr != nil {
		send("error", map[string]string{"message": "could not store the answer"})
		return
	}
	persist := newChatPersistence(s.aiChats, who.Address, in.ChatID, placeholder.ID)

	calls, err := ai.RunLeg(providerCtx, provider, cfg, system, msgs, func(ev ai.Event) error {
		payload := map[string]any{}
		switch ev.Type {
		case "delta", "thinking":
			payload["text"] = ev.Text
			if ev.Type == "delta" {
				persist.addDelta(ev.Text)
			} else {
				persist.addThinking(ev.Text)
			}
		case "tool_call":
			payload["id"] = ev.Call.ID
			payload["name"] = ev.Call.Name
			payload["arguments"] = ev.Call.Arguments
			persist.toolCall(ev.Call)
		}
		if !send(ev.Type, payload) {
			// The connection is gone; stop the run rather than keep burning
			// tokens for nobody.
			return context.DeadlineExceeded
		}
		return nil
	})
	// The answer — or what was reached of it — is stored whatever the outcome:
	// a half-written row the user can see is better than a turn that evaporates.
	// The flush outlives the request context on purpose: a client that hung up
	// must not lose the partial answer.
	persist.finish(context.WithoutCancel(r.Context()))

	if err != nil {
		// A client that hung up is not an error worth reporting; anything else
		// is, and the stream is already open, so it goes out as an event.
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			send("error", map[string]string{"message": err.Error()})
		}
		return
	}
	// done says whether the leg ended with tool calls for the browser to run:
	// the browser executes them and posts the results as the next leg.
	send("done", map[string]any{"tool_calls": len(calls)})
}

// chatPersistence accumulates one streaming answer and writes it back to its
// stored row as it grows. The write is debounced: at most about once a second,
// and the write touches the one row being streamed — the chat's other rows are
// never rewritten — so a long answer costs a handful of small updates rather
// than one big one at the end, and a crash mid-answer leaves what was reached.
type chatPersistence struct {
	chats     *ai.Chats
	owner     string
	chatID    int64
	messageID int64

	text     string
	thinking string
	calls    []ai.StoredToolCall

	lastFlush time.Time
	broken    bool
}

func newChatPersistence(chats *ai.Chats, owner string, chatID, messageID int64) *chatPersistence {
	return &chatPersistence{
		chats:     chats,
		owner:     owner,
		chatID:    chatID,
		messageID: messageID,
		lastFlush: time.Now(),
	}
}

// flushDebounced writes at most about once a second: the bound is the debounce
// the user asked for, not a batch — every flush carries the whole answer so
// far, but only into the one row it belongs to.
func (p *chatPersistence) flushDebounced() {
	if p.broken || time.Since(p.lastFlush) < time.Second {
		return
	}
	p.flush()
}

func (p *chatPersistence) flush() {
	if p.broken {
		return
	}
	p.lastFlush = time.Now()
	text, thinking := p.text, p.thinking
	calls := p.calls
	if err := p.chats.UpdateMessage(context.Background(), p.owner, p.chatID, p.messageID,
		&text, &thinking, calls); err != nil {
		// The row is gone or the chat was deleted mid-answer: stop trying
		// rather than fail every remaining token.
		p.broken = true
	}
}

func (p *chatPersistence) addDelta(t string)    { p.text += t; p.flushDebounced() }
func (p *chatPersistence) addThinking(t string) { p.thinking += t; p.flushDebounced() }

func (p *chatPersistence) toolCall(call ai.ToolCall) {
	p.calls = append(p.calls, ai.StoredToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments})
	p.flushDebounced()
}

// finish writes the final state of the answer. It is called once, when the run
// ends whatever its outcome, and it ignores the debounce: the last write is
// the one that matters.
func (p *chatPersistence) finish(ctx context.Context) {
	if p.broken {
		return
	}
	text, thinking := p.text, p.thinking
	calls := p.calls
	if err := p.chats.UpdateMessage(ctx, p.owner, p.chatID, p.messageID,
		&text, &thinking, calls); err != nil {
		p.broken = true
	}
}

// --- the stored conversations ---------------------------------------------------

// handleListAIChats answers with the caller's chats, most recently touched
// first. The context_message_id filter returns the chats tied to one message —
// how the composer finds the conversation it is about.
func (s *Server) handleListAIChats(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	var contextMessageID int64
	if v := r.URL.Query().Get("context_message_id"); v != "" {
		contextMessageID, _ = strconv.ParseInt(v, 10, 64)
	}
	chats, err := s.aiChats.List(r.Context(), who.Address, contextMessageID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the chats")
		return
	}
	if chats == nil {
		chats = []ai.Chat{}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"chats": chats})
}

// handleCreateAIChat starts a conversation for the caller: tied to a message
// when the composer was opened from one, generic otherwise. The tie's mailbox
// is checked for read access, the way the chat endpoint checks it.
func (s *Server) handleCreateAIChat(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	var in struct {
		Title            string `json:"title"`
		ContextMessageID int64  `json:"context_message_id"`
		ContextMailbox   string `json:"context_mailbox"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	mailbox := strings.ToLower(strings.TrimSpace(in.ContextMailbox))
	if mailbox != "" && mailbox != who.Address {
		access, aerr := s.grants.Access(r.Context(), s.db, mailbox, who.Address)
		if aerr != nil || !access.AtLeast(policy.GrantRead) {
			s.writeError(w, http.StatusForbidden, "you may not read that mailbox")
			return
		}
	}
	chat, err := s.aiChats.Create(r.Context(), who.Address, ai.NewChatRequest{
		Title:            strings.TrimSpace(in.Title),
		ContextMessageID: in.ContextMessageID,
		ContextMailbox:   mailbox,
	})
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not start the chat")
		return
	}
	s.writeJSON(w, http.StatusCreated, chat)
}

// handleGetAIChat answers with one chat and its messages folded for rendering:
// the tool calls carry the results the browser's session produced.
func (s *Server) handleGetAIChat(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chat id")
		return
	}
	who := Principal(r.Context())
	chat, msgs, err := s.aiChats.View(r.Context(), who.Address, id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no such chat")
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the chat")
		return
	}
	if msgs == nil {
		msgs = []ai.MessageView{}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"chat": chat, "messages": msgs})
}

func (s *Server) handleRenameAIChat(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chat id")
		return
	}
	var in struct {
		Title string `json:"title"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	who := Principal(r.Context())
	if err := s.aiChats.Rename(r.Context(), who.Address, id, strings.TrimSpace(in.Title)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "no such chat")
			return
		}
		s.writeError(w, http.StatusInternalServerError, "could not rename the chat")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteAIChat(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chat id")
		return
	}
	who := Principal(r.Context())
	if err := s.aiChats.Delete(r.Context(), who.Address, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "no such chat")
			return
		}
		s.writeError(w, http.StatusInternalServerError, "could not delete the chat")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAppendAIChatMessage stores one message the browser wrote. It is the
// personal endpoint's way of keeping the conversation on the server: the
// browser runs its own loop against its own key, and the turns — including
// the tool turns its own session produced — still live in the user's chats
// here.
func (s *Server) handleAppendAIChatMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chat id")
		return
	}
	var in struct {
		Role       string              `json:"role"`
		Content    string              `json:"content"`
		Thinking   string              `json:"thinking"`
		ToolCalls  []ai.StoredToolCall `json:"tool_calls"`
		ToolCallID string              `json:"tool_call_id"`
		ToolName   string              `json:"tool_name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if len(in.Content) > maxAIMessageChars {
		s.writeError(w, http.StatusBadRequest, "a message is too long")
		return
	}
	who := Principal(r.Context())
	msg, err := s.aiChats.Append(r.Context(), who.Address, id, ai.AppendInput{
		Role:       in.Role,
		Content:    in.Content,
		Thinking:   in.Thinking,
		ToolCalls:  in.ToolCalls,
		ToolCallID: in.ToolCallID,
		ToolName:   in.ToolName,
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "no such chat")
	case errors.Is(err, ai.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		s.writeError(w, http.StatusInternalServerError, "could not store the message")
	default:
		s.writeJSON(w, http.StatusCreated, msg)
	}
}

// handleUpdateAIChatMessage fills in one message's streaming state — the same
// incremental write the server's own answer uses, for the browser's. Only the
// fields present in the body are touched.
func (s *Server) handleUpdateAIChatMessage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chat id")
		return
	}
	messageID, ok := pathID(r, "messageId")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid message id")
		return
	}
	var in struct {
		Content   *string             `json:"content"`
		Thinking  *string             `json:"thinking"`
		ToolCalls []ai.StoredToolCall `json:"tool_calls"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	who := Principal(r.Context())
	if err := s.aiChats.UpdateMessage(r.Context(), who.Address, id, messageID,
		in.Content, in.Thinking, in.ToolCalls); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeError(w, http.StatusNotFound, "no such message")
			return
		}
		s.writeError(w, http.StatusInternalServerError, "could not update the message")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- the embeddings index (admin) ----------------------------------------------

// handleAdminEmbeddingsStatus answers with the state of the AI search index:
// whether it is on and can run, what it runs with, where the queue stands, and
// the last error the background work hit. It carries no key and no mail — the
// endpoint address is the deployment's own, and the counts are the queue's.
func (s *Server) handleAdminEmbeddingsStatus(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	if err := who.Can(policy.ActionAdminister); err != nil {
		s.writeError(w, http.StatusForbidden, "only an administrator may read the index's state")
		return
	}
	if s.embeddings == nil {
		s.writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false, "available": false, "mode": "off",
		})
		return
	}
	s.writeJSON(w, http.StatusOK, s.embeddings.Status(r.Context()))
}
