package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/ai"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/webmail"
)

// mountAI routes the assistant: the status the composer asks before the first
// message, and the chat endpoint that streams the organization's configured
// provider's answer back to the browser.
func (s *Server) mountAI(r chi.Router) {
	r.Route("/ai", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Get("/status", s.handleAIStatus)
		r.Post("/chat", s.handleAIChat)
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
	Enabled    bool   `json:"enabled"`
	HasKey     bool   `json:"hasKey"`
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
		Configured: true,
		Provider:   cfg.Provider,
		BaseURL:    cfg.BaseURL,
		Model:      cfg.Model,
		Enabled:    cfg.Enabled,
		HasKey:     cfg.APIKey != "",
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
		Provider string `json:"provider"`
		BaseURL  string `json:"baseUrl"`
		Model    string `json:"model"`
		APIKey   string `json:"apiKey"`
		Enabled  *bool  `json:"enabled"`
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
		WorkgroupID: id,
		Provider:    in.Provider,
		BaseURL:     strings.TrimSpace(in.BaseURL),
		Model:       strings.TrimSpace(in.Model),
		APIKey:      strings.TrimSpace(in.APIKey),
		Enabled:     enabled,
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
		Configured: true,
		Provider:   cfg.Provider,
		BaseURL:    cfg.BaseURL,
		Model:      cfg.Model,
		Enabled:    cfg.Enabled,
		HasKey:     cfg.APIKey != "",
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

// maxAIChatBody bounds one chat request: a conversation plus the message being
// answered. The bound is generous — a long thread is legitimate — but finite.
const maxAIChatBody = 1 << 20

// maxAIMessageChars bounds one message in the conversation, so a pasted
// novel cannot eat the model's context window in one turn.
const maxAIMessageChars = 32768

// handleAIStatus answers "is there an assistant for me to talk to": whether
// the caller's organization configured one, and which provider and model it
// chose. It carries no secret and no mail — the composer asks before the
// first message so the UI can offer the personal endpoint or the waiting
// room, rather than discovering the absence mid-conversation.
func (s *Server) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	cfg, err := s.ai.ResolveForAddress(r.Context(), who.Address)
	if errors.Is(err, store.ErrNotFound) {
		s.writeJSON(w, http.StatusOK, map[string]any{"configured": false})
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the AI configuration")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"configured": true,
		"provider":   cfg.Provider,
		"model":      cfg.Model,
		"baseUrl":    cfg.BaseURL,
	})
}

// handleAIChat answers one assistant turn over the organization's configured
// provider and streams the answer back as server-sent events: delta (answer
// text), thinking (reasoning text), tool_call and tool_result (the mailbox
// tools the model used) and done or error at the end.
//
// The tools run here, server-side, scoped to the authenticated principal (or
// to a shared mailbox they were granted read access to): the model never sees
// mail the user could not see, and the provider never sees the mailbox
// beyond what a tool result puts into the conversation.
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

	var in struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		ContextMessageID int64  `json:"context_message_id"`
		Mailbox          string `json:"mailbox"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAIChatBody)
	// strictJSON rather than decodeJSON: the decode helper wraps the body in
	// the authentication limit, which is sized for credentials, not for a
	// conversation — this handler already bounded the body above.
	if err := strictJSON(r).Decode(&in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	// The mailbox the tools act on: the user's own by default, or a shared
	// mailbox they hold read access to — the same rule the mail endpoints
	// apply to their owner parameter.
	owner := who.Address
	if mb := strings.ToLower(strings.TrimSpace(in.Mailbox)); mb != "" && mb != owner {
		access, aerr := s.grants.Access(r.Context(), s.db, mb, owner)
		if aerr != nil || !access.AtLeast(policy.GrantRead) {
			s.writeError(w, http.StatusForbidden, "you may not read that mailbox")
			return
		}
		owner = mb
	}

	// The message the assistant is tied to. A context that cannot be read is
	// refused rather than silently dropped: answering "about this email"
	// without the email would be worse than saying so.
	var contextMsg *webmail.MessageDetail
	if in.ContextMessageID > 0 {
		detail, derr := s.mail.Message(r.Context(), owner, in.ContextMessageID)
		if derr != nil {
			s.writeError(w, http.StatusNotFound, "the message you are tied to cannot be read")
			return
		}
		contextMsg = &detail
	}

	// The conversation: earlier turns as history, the last user message as the
	// prompt. Only user and assistant roles arrive — the tool turns belong to
	// the server's own loop, never to the client's.
	history := make([]ai.Msg, 0, len(in.Messages))
	prompt := ""
	for i, m := range in.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			s.writeError(w, http.StatusBadRequest, "only user and assistant messages may be sent")
			return
		}
		if len(m.Content) > maxAIMessageChars {
			s.writeError(w, http.StatusBadRequest, "a message is too long")
			return
		}
		if i == len(in.Messages)-1 && m.Role == "user" {
			prompt = m.Content
			continue
		}
		history = append(history, ai.Msg{Role: m.Role, Content: m.Content})
	}
	if strings.TrimSpace(prompt) == "" {
		s.writeError(w, http.StatusBadRequest, "an empty message")
		return
	}

	system := ai.BuildSystemPrompt(owner, time.Now(), contextMsg)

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

	err = ai.Run(r.Context(), provider, cfg, owner, system, history, prompt,
		ai.NewMailTools(s.mail), func(ev ai.Event) error {
			payload := map[string]any{}
			switch ev.Type {
			case "delta", "thinking":
				payload["text"] = ev.Text
			case "tool_call":
				payload["name"] = ev.Call.Name
				payload["arguments"] = ev.Call.Arguments
			case "tool_result":
				payload["name"] = ev.Text
				payload["result"] = ev.Result
			}
			if !send(ev.Type, payload) {
				// The connection is gone; stop the run rather than keep
				// burning tokens for nobody.
				return context.DeadlineExceeded
			}
			return nil
		})
	if err != nil {
		// A client that hung up is not an error worth reporting; anything
		// else is, and the stream is already open, so it goes out as an event.
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			send("error", map[string]string{"message": err.Error()})
		}
		return
	}
	send("done", map[string]any{})
}
