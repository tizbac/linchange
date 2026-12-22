package embeddings

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Provider turns text — or one image — into vectors. The same endpoint
// answers both: the OpenAI-compatible /embeddings shape carries a list of
// strings for text, and a list of image content parts for images, which is
// what the multimodal embedding models (embeddinggemma-2 and friends) speak.
type Provider interface {
	// Name identifies the endpoint for the administration page.
	Name() string
	// Embed returns one vector per text, in order.
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	// EmbedImage returns the vector of one image, given as a data: URL.
	EmbedImage(ctx context.Context, dataURL string) ([]float32, error)
}

// ProviderError separates the failures the queue must treat differently: a
// transient one (the endpoint is down, busy or timed out) keeps its item
// pending for a timed retry, a permanent one (the request itself was wrong)
// fails the item and says why.
type ProviderError struct {
	Transient  bool
	StatusCode int
	Msg        string
}

func (e *ProviderError) Error() string { return e.Msg }

// HTTPProvider speaks the OpenAI-compatible embeddings API: the built-in
// linchange-ai service (a llama.cpp server) and remote endpoints alike.
type HTTPProvider struct {
	endpoint string
	model    string
	apiKey   string
	client   *http.Client
}

// NewHTTPProvider builds the client for one endpoint. The model name is sent
// with every request: an endpoint may serve several models, and the index
// stores the name beside every vector so a model change can be told apart
// from the vectors it replaces.
func NewHTTPProvider(baseURL, apiKey, model string, timeout time.Duration) *HTTPProvider {
	return &HTTPProvider{
		endpoint: embeddingsEndpoint(baseURL),
		model:    model,
		apiKey:   apiKey,
		client:   &http.Client{Timeout: timeout},
	}
}

// embeddingsEndpoint normalises the configured address into the embeddings
// route: an address that already names the route is kept, one that ends at
// the API version gains /embeddings, and a bare host gains /v1/embeddings —
// the shape every OpenAI-compatible server, llama.cpp included, answers on.
func embeddingsEndpoint(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return base
	}
	lower := strings.ToLower(base)
	switch {
	case strings.HasSuffix(lower, "/embeddings"):
		return base
	case strings.HasSuffix(lower, "/v1"):
		return base + "/embeddings"
	default:
		return base + "/v1/embeddings"
	}
}

func (p *HTTPProvider) Name() string { return p.endpoint }

func (p *HTTPProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	body := map[string]any{"model": p.model, "encoding_format": "float", "input": texts}
	data, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	if len(data) != len(texts) {
		return nil, &ProviderError{Msg: fmt.Sprintf(
			"the embeddings endpoint answered %d vectors for %d inputs", len(data), len(texts))}
	}
	for _, item := range data {
		if len(item.Embedding) == 0 {
			return nil, &ProviderError{Msg: "the embeddings endpoint returned an empty vector"}
		}
	}
	out := make([][]float32, len(texts))
	// Servers either number their answers or answer in order; both are read
	// correctly, and neither is guessed at: an out-of-range index or a skipped
	// input is an error, because placing the wrong vector beside the wrong
	// text would quietly poison the index.
	inOrder := true
	for i, item := range data {
		if item.Index != i {
			inOrder = false
			break
		}
	}
	if inOrder {
		for i := range data {
			out[i] = data[i].Embedding
		}
		return out, nil
	}
	for _, item := range data {
		if item.Index < 0 || item.Index >= len(texts) {
			return nil, &ProviderError{Msg: "the embeddings endpoint returned an out-of-range index"}
		}
		out[item.Index] = item.Embedding
	}
	for i := range out {
		if out[i] == nil {
			return nil, &ProviderError{Msg: "the embeddings endpoint skipped an input"}
		}
	}
	return out, nil
}

func (p *HTTPProvider) EmbedImage(ctx context.Context, dataURL string) ([]float32, error) {
	// The multimodal shape the embeddings endpoint answers on: each input is
	// one content array, and a content array is one embedding. The bare part
	// list is refused by servers that follow the wrapped form.
	body := map[string]any{
		"model":           p.model,
		"encoding_format": "float",
		"input": []any{map[string]any{
			"content": []any{map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": dataURL},
			}},
		}},
	}
	data, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data[0].Embedding) == 0 {
		return nil, &ProviderError{Msg: "the embeddings endpoint returned an empty vector for the image"}
	}
	return data[0].Embedding, nil
}

type embeddingItem struct {
	Index     int       `json:"index"`
	Embedding []float32 `json:"embedding"`
}

type embeddingsResponse struct {
	Data []embeddingItem `json:"data"`
}

func (p *HTTPProvider) post(ctx context.Context, body any) ([]embeddingItem, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("embeddings: encoding the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("embeddings: building the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	res, err := p.client.Do(req)
	if err != nil {
		// A network failure, a refused connection, a timeout: the endpoint is
		// not answering, which is the queue's signal to back off and retry.
		return nil, &ProviderError{Transient: true, Msg: fmt.Sprintf("embeddings: the endpoint did not answer: %v", err)}
	}
	defer res.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, &ProviderError{Transient: true, Msg: fmt.Sprintf("embeddings: reading the answer failed: %v", err)}
	}
	if res.StatusCode == 429 || res.StatusCode >= 500 {
		return nil, &ProviderError{
			Transient:  true,
			StatusCode: res.StatusCode,
			Msg:        fmt.Sprintf("embeddings: the endpoint answered %d: %s", res.StatusCode, snippet(payload)),
		}
	}
	if res.StatusCode >= 400 {
		return nil, &ProviderError{
			StatusCode: res.StatusCode,
			Msg:        fmt.Sprintf("embeddings: the endpoint refused the request (%d): %s", res.StatusCode, snippet(payload)),
		}
	}
	var parsed embeddingsResponse
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return nil, &ProviderError{Msg: fmt.Sprintf("embeddings: the answer is not valid JSON: %v", err)}
	}
	return parsed.Data, nil
}

// snippet keeps a fraction of an error body out of the log and the queue's
// error column: enough to diagnose, not enough to carry a whole response.
func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}
