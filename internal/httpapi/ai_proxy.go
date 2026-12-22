package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/linchange/linchange/internal/ai"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/store"
)

// maxAIProxyResponse bounds one forwarded answer. A completion is text and
// tool arguments; sixteen megabytes of them is a model that has lost the plot,
// and the stream is cut there rather than fed to whoever asked.
const maxAIProxyResponse = 16 << 20

// handleAIProxy forwards one chat completion to the endpoint the caller
// configured in the browser — the personal mode's provider, which the browser
// cannot reach directly: a self-hosted endpoint on a private network does not
// answer a browser's cross-origin request, and the mode is built on the ones
// that do not.
//
// The settings travel with the request and are used for it alone: the server
// stores none of them, logs none of them, and sends the key nowhere but to the
// endpoint it belongs to. What leaves the server is one completion request —
// the OpenAI or the Anthropic shape, to the completion path of the address,
// with the deployment's allowlist and the address guards judging it — and what
// comes back streams through in the dialect the browser's loop already reads.
func (s *Server) handleAIProxy(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAIChatBody)
	var in struct {
		Provider string          `json:"provider"`
		BaseURL  string          `json:"baseUrl"`
		APIKey   string          `json:"apiKey"`
		Request  json.RawMessage `json:"request"`
	}
	if err := strictJSON(r).Decode(&in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}

	// The deployment's allowed destinations, read for this request: an
	// administrator's change takes effect with the next forward.
	allow, err := s.aiProxyHosts.Allowlist(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the allowed provider hosts")
		return
	}
	target, err := ai.ProxyTarget(ai.ProxySettings{
		Provider: in.Provider,
		BaseURL:  in.BaseURL,
		APIKey:   in.APIKey,
		Body:     in.Request,
	}, allow)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// The bound a slow endpoint gets: the request's context carries it to the
	// forward and the stream alike, and a browser that hung up cancels both.
	ctx, cancel := context.WithTimeout(
		ai.WithProxyAllowlist(r.Context(), allow), ai.ProxyTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(in.Request))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range ai.ProxyHeaders(in.Provider, in.APIKey) {
		req.Header.Set(k, v)
	}

	resp, err := s.aiProxyClient.Do(req)
	if err != nil {
		// The guards' refusals and the transport's failures land here. The
		// message says which address was refused and why; nothing of the
		// request — least of all the key — is in it.
		s.writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// The provider's own failure, passed through as it came: the browser's
		// key-rejection flow reads the status and the message the provider
		// wrote, and a 401 from the endpoint is a 401 the user must see.
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
		return
	}

	// The answer streams through as the provider sent it.
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/event-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	limited := io.LimitReader(resp.Body, maxAIProxyResponse)
	buf := make([]byte, 32*1024)
	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				// The browser hung up: the forward ends with it.
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// --- the allowed destinations (admin) ----------------------------------------------

// handleListAIPProxyHosts answers with the deployment's allowed provider
// destinations. It carries no key and no mail — the addresses are the
// deployment's own configuration.
func (s *Server) handleListAIPProxyHosts(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	if err := who.Can(policy.ActionAdminister); err != nil {
		s.writeError(w, http.StatusForbidden, "only an administrator may read the allowed provider hosts")
		return
	}
	entries, err := s.aiProxyHosts.List(r.Context())
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not read the allowed provider hosts")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"hosts": entries})
}

// handleAddAIPProxyHost allows one destination server-wide: a hostname, an
// address, or a network. The validation refuses anything that is not an
// address and anything the proxy could never reach.
func (s *Server) handleAddAIPProxyHost(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	if err := who.Can(policy.ActionAdminister); err != nil {
		s.writeError(w, http.StatusForbidden, "only an administrator may change the allowed provider hosts")
		return
	}
	var in struct {
		Entry string `json:"entry"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	entry, err := s.aiProxyHosts.Add(r.Context(), in.Entry)
	switch {
	case errors.Is(err, ai.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		s.writeError(w, http.StatusInternalServerError, "could not allow that provider host")
	default:
		s.writeJSON(w, http.StatusCreated, entry)
	}
}

// handleRemoveAIPProxyHost withdraws one allowed destination. The providers
// that came with the deployment can be removed like any other: an
// administrator who removes one has said so deliberately.
func (s *Server) handleRemoveAIPProxyHost(w http.ResponseWriter, r *http.Request) {
	who := Principal(r.Context())
	if err := who.Can(policy.ActionAdminister); err != nil {
		s.writeError(w, http.StatusForbidden, "only an administrator may change the allowed provider hosts")
		return
	}
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid host id")
		return
	}
	err := s.aiProxyHosts.Remove(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "no such provider host")
	case err != nil:
		s.writeError(w, http.StatusInternalServerError, "could not remove that provider host")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}