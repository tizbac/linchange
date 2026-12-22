package embeddings_test

import (
	"context"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/linchange/linchange/internal/embeddings"
)

// The live-endpoint tests run against a real embeddings server — the
// linchange-ai service, a remote llama.cpp, or a gateway — when the deployment
// supplies one:
//
//	LINCHANGE_EMBED_TEST_URL=http://127.0.0.1:8191/v1 \
//	LINCHANGE_EMBED_TEST_MODEL=embeddinggemma-2 go test ./internal/embeddings/
//
// Without the variable they skip: the suite runs anywhere, and the endpoint it
// validates is the one the deployment actually configured.
func liveProvider(t *testing.T) *embeddings.HTTPProvider {
	t.Helper()
	url := os.Getenv("LINCHANGE_EMBED_TEST_URL")
	if url == "" {
		t.Skip("set LINCHANGE_EMBED_TEST_URL to run the live endpoint tests")
	}
	model := os.Getenv("LINCHANGE_EMBED_TEST_MODEL")
	if model == "" {
		model = "embeddinggemma-2"
	}
	return embeddings.NewHTTPProvider(url, os.Getenv("LINCHANGE_EMBED_TEST_KEY"), model, 3*time.Minute)
}

// tinyPNG is an 8×8 red picture: enough for the endpoint to see an image,
// small enough to keep the test fast.
const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAgAAAAICAYAAADED76LAAAAF0lEQVR42mP8z8BQz0AEYBxVSF+FAP5FDvcfRYWgAAAAAElFTkSuQmCC"

func TestLiveTextEmbedding(t *testing.T) {
	p := liveProvider(t)
	ctx := context.Background()

	vecs, err := p.Embed(ctx, []string{"the quarterly invoice for March"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) == 0 {
		t.Fatalf("vectors = %d of %d, want one real vector", len(vecs), len(vecs[0]))
	}
	// The vector is stable: the same text embeds to the same numbers, or the
	// index would drift against itself.
	again, err := p.Embed(ctx, []string{"the quarterly invoice for March"})
	if err != nil {
		t.Fatalf("Embed again: %v", err)
	}
	if !sameVector(vecs[0], again[0]) {
		t.Error("the same text embedded to different vectors")
	}
	t.Logf("dimension: %d", len(vecs[0]))
}

func TestLiveSemanticOrder(t *testing.T) {
	p := liveProvider(t)
	vecs, err := p.Embed(context.Background(), []string{
		"the quarterly invoice for March",
		"a photo of a cat sleeping on a mat",
		"the bill for the quarter",
	})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vecs) != 3 {
		t.Fatalf("vectors = %d, want 3", len(vecs))
	}
	near, far := cosine(vecs[0], vecs[2]), cosine(vecs[0], vecs[1])
	if near <= far {
		t.Errorf("invoice~bill (%.4f) should be closer than invoice~cat (%.4f) — "+
			"the endpoint is not embedding by meaning", near, far)
	}
	t.Logf("invoice~bill %.4f, invoice~cat %.4f", near, far)
}

func TestLiveImageEmbedding(t *testing.T) {
	p := liveProvider(t)
	dataURL := "data:image/png;base64," + tinyPNG

	imgVec, err := p.EmbedImage(context.Background(), dataURL)
	if err != nil {
		t.Fatalf("EmbedImage: %v", err)
	}
	textVecs, err := p.Embed(context.Background(), []string{"a red square"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(imgVec) != len(textVecs[0]) {
		t.Errorf("image vector has %d dimensions, text has %d — they must share the space",
			len(imgVec), len(textVecs[0]))
	}
	// The picture and its description land closer than an unrelated picture
	// and an unrelated description: the shared space is real.
	otherVecs, err := p.Embed(context.Background(), []string{"a photograph of a mountain landscape"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	same, other := cosine(imgVec, textVecs[0]), cosine(imgVec, otherVecs[0])
	if same <= other {
		t.Errorf("red square ~ 'a red square' (%.4f) should beat red square ~ 'a mountain' (%.4f)",
			same, other)
	}
}

func TestLiveLongText(t *testing.T) {
	// The endpoint's context is a limit the queue respects by chunking; this
	// checks the endpoint itself accepts the chunk-sized texts the chunker
	// produces — a full window's worth, in the batch shape the queue sends.
	// embeddinggemma-2 reads bidirectionally, so the server must have been
	// sized for it (-c, -b and -ub together); a smaller sizing refuses long
	// input, which is the failure this test would surface.
	p := liveProvider(t)
	chunk := strings.Repeat("the quarterly invoice for the march period. ", 420) // ~18k chars
	vecs, err := p.Embed(context.Background(), []string{chunk, chunk[:6000]})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vecs) != 2 || len(vecs[0]) == 0 || len(vecs[1]) == 0 {
		t.Fatalf("vectors = %d, want 2 real ones", len(vecs))
	}
}

func sameVector(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(float64(a[i]-b[i])) > 1e-4 {
			return false
		}
	}
	return true
}

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na) / math.Sqrt(nb)
}
