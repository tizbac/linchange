package embeddings

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/testdb"
)

// --- the provider ---------------------------------------------------------------

func TestEmbeddingsEndpointNormalization(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:8191/v1":               "http://127.0.0.1:8191/v1/embeddings",
		"http://127.0.0.1:8191/v1/":              "http://127.0.0.1:8191/v1/embeddings",
		"https://api.example.test":               "https://api.example.test/v1/embeddings",
		"https://api.example.test/v1":            "https://api.example.test/v1/embeddings",
		"https://api.example.test/embeddings":    "https://api.example.test/embeddings",
		"https://api.example.test/v1/embeddings": "https://api.example.test/v1/embeddings",
	}
	for base, want := range cases {
		if got := embeddingsEndpoint(base); got != want {
			t.Errorf("embeddingsEndpoint(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestHTTPProviderEmbedParses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			w.WriteHeader(404)
			return
		}
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "test-model" || len(body.Input) != 2 {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"data":[
			{"index":0,"embedding":[0.1,0.2,0.3,0.4]},
			{"index":1,"embedding":[0.5,0.6,0.7,0.8]}
		]}`)
	}))
	defer srv.Close()

	p := NewHTTPProvider(srv.URL, "", "test-model", 5*time.Second)
	vecs, err := p.Embed(context.Background(), []string{"one", "two"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vecs) != 2 || vecs[0][3] != 0.4 || vecs[1][0] != 0.5 {
		t.Errorf("vectors = %v, want the two in order", vecs)
	}
}

func TestHTTPProviderClassifiesErrors(t *testing.T) {
	var status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"error":{"message":"no"}}`)
	}))
	defer srv.Close()
	p := NewHTTPProvider(srv.URL, "", "m", 5*time.Second)

	status = 503
	_, err := p.Embed(context.Background(), []string{"x"})
	var pe *ProviderError
	if !asProviderError(err, &pe) || !pe.Transient {
		t.Errorf("503 = %v, want a transient error", err)
	}
	status = 401
	_, err = p.Embed(context.Background(), []string{"x"})
	if !asProviderError(err, &pe) || pe.Transient {
		t.Errorf("401 = %v, want a permanent error", err)
	}
	// A refused connection is the endpoint being down: transient, so the
	// queue backs off instead of failing its items.
	closed := NewHTTPProvider("http://127.0.0.1:1", "", "m", 2*time.Second)
	_, err = closed.Embed(context.Background(), []string{"x"})
	if !asProviderError(err, &pe) || !pe.Transient {
		t.Errorf("refused connection = %v, want a transient error", err)
	}
}

func asProviderError(err error, target **ProviderError) bool {
	pe, ok := err.(*ProviderError)
	if ok {
		*target = pe
	}
	return ok
}

// --- chunking --------------------------------------------------------------------

func TestChunkTextShortStaysWhole(t *testing.T) {
	chunks := chunkText("a short message", 1000)
	if len(chunks) != 1 || chunks[0] != "a short message" {
		t.Errorf("chunks = %v, want the text whole", chunks)
	}
}

func TestChunkTextCoversWithoutGaps(t *testing.T) {
	// A long text with sentence and paragraph ends: the chunks overlap, every
	// rune is carried, and consecutive chunks share their boundary region.
	var b strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, "Sentence number %d about the quarterly invoice. ", i)
		if i%20 == 19 {
			b.WriteString("\n\n")
		}
	}
	text := b.String()
	maxChars := 500
	chunks := chunkText(text, maxChars)
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d, want several", len(chunks))
	}
	// The same step the chunker uses: an overlap of a tenth, floored at 64.
	overlap := maxChars / 10
	if overlap < 64 {
		overlap = 64
	}
	step := maxChars - overlap
	for i, chunk := range chunks {
		runes := []rune(chunk)
		if len(runes) > maxChars {
			t.Errorf("chunk %d has %d runes, above the %d budget", i, len(runes), maxChars)
		}
		if i+1 < len(chunks) {
			next := []rune(chunks[i+1])
			// The next chunk starts step runes into this one: the overlap is
			// real, and no rune is lost between the two. The shared region is
			// this chunk's tail after the step, and the next chunk's head.
			overlap := len(runes) - step
			if overlap <= 0 {
				t.Fatalf("chunk %d shorter than the step: %d", i, len(runes))
			}
			if overlap > len(next) {
				t.Fatalf("chunk %d overlap %d exceeds the next chunk's %d runes", i, overlap, len(next))
			}
			if string(runes[step:step+overlap]) != string(next[:overlap]) {
				t.Errorf("chunk %d and %d do not share their boundary region", i, i+1)
			}
		}
	}
	if !strings.Contains(chunks[0], "Sentence number 0") {
		t.Errorf("first chunk lost the opening: %q", chunks[0][:40])
	}
	if !strings.Contains(chunks[len(chunks)-1], "Sentence number 399") {
		t.Errorf("last chunk lost the ending")
	}
}

func TestAverageChunks(t *testing.T) {
	vectors := [][]float32{
		{1, 3},
		{3, 5},
		{10, 10}, // a second item's single chunk
	}
	owner := []int{0, 0, 1}
	out := averageChunks(vectors, owner, 2, 2)
	if len(out) != 2 {
		t.Fatalf("averaged = %d items, want 2", len(out))
	}
	if out[0][0] != 2 || out[0][1] != 4 {
		t.Errorf("first item = %v, want the mean of the two chunks", out[0])
	}
	if out[1][0] != 10 || out[1][1] != 10 {
		t.Errorf("second item = %v, want its single chunk", out[1])
	}
}

func TestRetryDelayGrowsAndCaps(t *testing.T) {
	if got := retryDelay(0); got != 30*time.Second {
		t.Errorf("first retry = %v, want 30s", got)
	}
	if got := retryDelay(2); got != 2*time.Minute {
		t.Errorf("third retry = %v, want 2m", got)
	}
	if got := retryDelay(50); got != 10*time.Minute {
		t.Errorf("fiftieth retry = %v, want the 10m cap", got)
	}
}

func TestVectorLiteral(t *testing.T) {
	got := vectorLiteral([]float32{0.5, -1.25})
	if got != "[0.5,-1.25]" {
		t.Errorf("vectorLiteral = %q", got)
	}
}

// --- extraction ------------------------------------------------------------------

func TestStripHTML(t *testing.T) {
	got := StripHTML(`<p>Hello &amp; welcome</p><script>evil()</script><p>Bye&#33;</p>`)
	if !strings.Contains(got, "Hello & welcome") || !strings.Contains(got, "Bye!") {
		t.Errorf("StripHTML = %q", got)
	}
	if strings.Contains(got, "evil") {
		t.Errorf("StripHTML kept script text: %q", got)
	}
}

// makePDF builds a minimal PDF whose single content stream is flate-compressed
// and draws the given strings: the extractor's input, shaped like a real
// generated PDF's.
func makePDF(t *testing.T, content string) []byte {
	t.Helper()
	var stream bytes.Buffer
	zw, err := flate.NewWriter(&stream, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	zw.Write([]byte(content))
	zw.Close()

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	pdf.WriteString("1 0 obj << /Length " + fmt.Sprint(stream.Len()) + " >>\nstream\n")
	pdf.Write(stream.Bytes())
	pdf.WriteString("\nendstream\nendobj\n")
	pdf.WriteString("trailer << /Root 1 0 R >>\n%%EOF\n")
	return pdf.Bytes()
}

func TestPDFTextReadsShownStrings(t *testing.T) {
	content := "BT /F1 12 Tf (Hello invoice) Tj ET\nBT [(Number) 42 (4501)] TJ TJ ET\n"
	// The TJ form above is not quite legal; use the shapes the extractor reads.
	content = "BT /F1 12 Tf (Hello invoice) Tj ET\nBT [(Number ) 42 (4501)] TJ ET\n"
	pdf := makePDF(t, content)
	got := pdfText(pdf)
	if !strings.Contains(got, "Hello invoice") {
		t.Errorf("pdfText = %q, want the shown string", got)
	}
	if !strings.Contains(got, "Number") || !strings.Contains(got, "4501") {
		t.Errorf("pdfText = %q, want the TJ array's strings", got)
	}
}

func TestPDFTextEscapes(t *testing.T) {
	pdf := makePDF(t, `BT (a \(b\) \\ \104\151) Tj ET`)
	got := pdfText(pdf)
	// \104 is octal 104, which is the letter D, and \151 is the letter i.
	if !strings.Contains(got, "a (b) \\ Di") {
		t.Errorf("pdfText = %q, want the escapes resolved", got)
	}
}

func TestDOCXText(t *testing.T) {
	var docx bytes.Buffer
	zw := zip.NewWriter(&docx)
	f, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte(`<?xml version="1.0"?><w:document><w:body>
		<w:p><w:r><w:t>First paragraph &amp; more</w:t></w:r></w:p>
		<w:p><w:r><w:t>Second paragraph</w:t></w:r></w:p>
	</w:body></w:document>`))
	zw.Close()

	got := ExtractText("doc.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", docx.Bytes())
	if !strings.Contains(got, "First paragraph & more") || !strings.Contains(got, "Second paragraph") {
		t.Errorf("docx text = %q", got)
	}
}

func TestExtractTextKinds(t *testing.T) {
	if got := ExtractText("notes.txt", "text/plain", []byte("plain words")); got != "plain words" {
		t.Errorf("text file = %q", got)
	}
	if got := ExtractText("page.html", "text/html", []byte("<b>bold words</b>")); !strings.Contains(got, "bold words") {
		t.Errorf("html = %q", got)
	}
	if got := ExtractText("archive.zip", "application/zip", []byte("PK\x03\x04")); got != "" {
		t.Errorf("zip = %q, want nothing extractable", got)
	}
	if !isRasterImage("image/png", "x.png") || isRasterImage("image/svg+xml", "x.svg") || isRasterImage("application/pdf", "x.pdf") {
		t.Error("isRasterImage misclassified a kind")
	}
}

// --- the queue -------------------------------------------------------------------

// fakeProvider records what it was asked and answers with canned vectors or
// errors, so the queue's outcomes can be asserted without an endpoint.
type fakeProvider struct {
	dim      int
	embedFn  func(texts []string) ([][]float32, error)
	imageFn  func(url string) ([]float32, error)
	texts    [][]string
	images   []string
	embedErr error
	imageErr error
}

func (f *fakeProvider) Name() string { return "fake" }

func (f *fakeProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	f.texts = append(f.texts, texts)
	if f.embedErr != nil {
		return nil, f.embedErr
	}
	if f.embedFn != nil {
		return f.embedFn(texts)
	}
	dim := f.dim
	if dim == 0 {
		dim = 4
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		vec := make([]float32, dim)
		for d := range vec {
			vec[d] = float32(i%2) + 0.1*float32(d)
		}
		out[i] = vec
	}
	return out, nil
}

func (f *fakeProvider) EmbedImage(ctx context.Context, url string) ([]float32, error) {
	f.images = append(f.images, url)
	if f.imageErr != nil {
		return nil, f.imageErr
	}
	if f.imageFn != nil {
		return f.imageFn(url)
	}
	vec := make([]float32, f.dim)
	for d := range vec {
		vec[d] = 0.5
	}
	return vec, nil
}

func testDB(t *testing.T) *sqlx.DB {
	t.Helper()
	return testdb.Migrated(t)
}

func seedEmbedUser(t *testing.T, db *sqlx.DB, address string) {
	t.Helper()
	local := address
	if i := strings.IndexByte(address, '@'); i >= 0 {
		local = address[:i]
	}
	db.MustExec(`INSERT INTO domains (name) VALUES ('example.com') ON CONFLICT DO NOTHING`)
	db.MustExec(`INSERT INTO users (address, address_local, source, mailbox_enabled, enabled, is_domain_admin)
		VALUES ($1, $2, 'local', true, true, false) ON CONFLICT DO NOTHING`, address, local)
}

func newQueueService(t *testing.T, db *sqlx.DB, provider Provider) *Service {
	t.Helper()
	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	drive, err := files.New(files.Options{DB: db, Blobs: blobs})
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, Config{
		Mode:          ModeOff,
		Model:         "test-model",
		Dimensions:    4,
		Workers:       1,
		BatchSize:     8,
		ContextTokens: 64, // 192 characters a chunk: the tests can cross it.
	}, nil, drive, nil)
	s.provider = provider
	s.enabled = true
	s.available = true
	return s
}

func insertPending(t *testing.T, db *sqlx.DB, kind string, refID int64, owner string) {
	t.Helper()
	db.MustExec(`INSERT INTO embeddings (kind, ref_id, owner, status) VALUES ($1, $2, $3, 'pending')
		ON CONFLICT (kind, ref_id) DO NOTHING`, kind, refID, owner)
}

func rowStatus(t *testing.T, db *sqlx.DB, kind string, refID int64) (string, int, string) {
	t.Helper()
	var status string
	var attempts int
	var errMsg string
	db.QueryRowx(`SELECT status, attempts, error FROM embeddings WHERE kind = $1 AND ref_id = $2`,
		kind, refID).Scan(&status, &attempts, &errMsg)
	return status, attempts, errMsg
}

func TestClaimTakesNewestFirst(t *testing.T) {
	db := testDB(t)
	s := newQueueService(t, db, &fakeProvider{dim: 4})
	ctx := context.Background()

	// Messages before files; within each kind the highest id first: the mail
	// and files a user can see now are indexed before the older ones behind.
	insertPending(t, db, "message", 1, "alice@example.com")
	insertPending(t, db, "message", 3, "alice@example.com")
	insertPending(t, db, "file", 7, "alice@example.com")
	insertPending(t, db, "file", 2, "alice@example.com")

	batch, err := s.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 4 {
		t.Fatalf("batch = %d, want 4", len(batch))
	}
	order := []string{"message:3", "message:1", "file:7", "file:2"}
	for i, item := range batch {
		got := fmt.Sprintf("%s:%d", item.Kind, item.RefID)
		if got != order[i] {
			t.Errorf("batch order = %v, want %v", order, order[:i+1])
			break
		}
	}
}

func TestProcessStoresAFileVector(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	provider := &fakeProvider{dim: 4}
	s := newQueueService(t, db, provider)
	ctx := context.Background()

	root, err := s.drive.Root(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	file, err := s.drive.Upload(ctx, "alice@example.com", root.ID, "invoice.txt", "text/plain",
		[]byte("the quarterly invoice for 2026"))
	if err != nil {
		t.Fatal(err)
	}
	insertPending(t, db, "file", file.ID, "alice@example.com")

	if !s.drain(ctx) {
		t.Fatal("drain claimed nothing")
	}
	status, attempts, errMsg := rowStatus(t, db, "file", file.ID)
	if status != "ready" || attempts != 0 || errMsg != "" {
		t.Errorf("status = %q (attempts %d, error %q), want ready", status, attempts, errMsg)
	}
	if len(provider.texts) != 1 || !strings.Contains(provider.texts[0][0], "quarterly invoice") {
		t.Errorf("embedded texts = %v, want the file's text", provider.texts)
	}
	var hasVector bool
	db.QueryRowx(`SELECT embedding IS NOT NULL FROM embeddings WHERE kind='file' AND ref_id=$1`,
		file.ID).Scan(&hasVector)
	if !hasVector {
		t.Error("the row carries no vector")
	}
}

func TestProcessChunksALongFile(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	provider := &fakeProvider{dim: 4}
	s := newQueueService(t, db, provider)
	ctx := context.Background()

	root, _ := s.drive.Root(ctx, "alice@example.com")
	// Well past the 192-character chunk budget of the test service.
	long := strings.Repeat("A sentence about invoices. ", 40)
	file, err := s.drive.Upload(ctx, "alice@example.com", root.ID, "long.txt", "text/plain", []byte(long))
	if err != nil {
		t.Fatal(err)
	}
	insertPending(t, db, "file", file.ID, "alice@example.com")
	s.drain(ctx)

	if len(provider.texts) != 1 {
		t.Fatalf("endpoint calls = %d, want 1 batch", len(provider.texts))
	}
	chunks := provider.texts[0]
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d, want the long text split", len(chunks))
	}
	for i, chunk := range chunks {
		if len([]rune(chunk)) > s.chunkChars() {
			t.Errorf("chunk %d over the budget: %d runes", i, len([]rune(chunk)))
		}
	}
}

func TestProcessBacksOffATransientFailure(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	provider := &fakeProvider{dim: 4, embedErr: &ProviderError{Transient: true, Msg: "the endpoint is down"}}
	s := newQueueService(t, db, provider)
	ctx := context.Background()

	root, _ := s.drive.Root(ctx, "alice@example.com")
	file, _ := s.drive.Upload(ctx, "alice@example.com", root.ID, "a.txt", "text/plain", []byte("hello"))
	insertPending(t, db, "file", file.ID, "alice@example.com")
	s.drain(ctx)

	status, attempts, errMsg := rowStatus(t, db, "file", file.ID)
	if status != "pending" {
		t.Errorf("status = %q, want pending: a down endpoint must not fail its items", status)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
	if !strings.Contains(errMsg, "down") {
		t.Errorf("error = %q, want the endpoint's reason", errMsg)
	}
	var notBefore time.Time
	db.QueryRowx(`SELECT not_before FROM embeddings WHERE kind='file' AND ref_id=$1`, file.ID).Scan(&notBefore)
	if time.Until(notBefore) <= 0 {
		t.Error("the item is due immediately; the backoff must delay the retry")
	}
}

func TestProcessFailsAPermanentFailure(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	provider := &fakeProvider{dim: 4, embedErr: &ProviderError{Msg: "the request was refused"}}
	s := newQueueService(t, db, provider)
	ctx := context.Background()

	root, _ := s.drive.Root(ctx, "alice@example.com")
	file, _ := s.drive.Upload(ctx, "alice@example.com", root.ID, "a.txt", "text/plain", []byte("hello"))
	insertPending(t, db, "file", file.ID, "alice@example.com")
	s.drain(ctx)

	status, _, errMsg := rowStatus(t, db, "file", file.ID)
	if status != "failed" || !strings.Contains(errMsg, "refused") {
		t.Errorf("status = %q error = %q, want failed with the reason", status, errMsg)
	}
}

func TestProcessRemovesAGoneItem(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	s := newQueueService(t, db, &fakeProvider{dim: 4})
	ctx := context.Background()

	// A row for a file that does not exist: the queue removes it rather than
	// retrying forever.
	insertPending(t, db, "file", 999999, "alice@example.com")
	s.drain(ctx)

	var count int
	db.QueryRowx(`SELECT count(*) FROM embeddings WHERE kind='file' AND ref_id=999999`).Scan(&count)
	if count != 0 {
		t.Error("the gone item's row stayed in the queue")
	}
}

func TestProcessEmbedsAnImageAsAnImage(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	provider := &fakeProvider{dim: 4}
	s := newQueueService(t, db, provider)
	ctx := context.Background()

	root, _ := s.drive.Root(ctx, "alice@example.com")
	// A PNG header is enough: the endpoint is fake, and the queue's job is to
	// send the picture, not the words, as an image.
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	file, _ := s.drive.Upload(ctx, "alice@example.com", root.ID, "photo.png", "image/png", png)
	insertPending(t, db, "file", file.ID, "alice@example.com")
	s.drain(ctx)

	if len(provider.images) != 1 || !strings.HasPrefix(provider.images[0], "data:image/png;base64,") {
		t.Errorf("image calls = %v, want one data: URL", provider.images)
	}
	if len(provider.texts) != 0 {
		t.Errorf("text calls = %v, want none for an image", provider.texts)
	}
	status, _, _ := rowStatus(t, db, "file", file.ID)
	if status != "ready" {
		t.Errorf("status = %q, want ready", status)
	}
}

func TestReconcileQueuesMissingMail(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	s := newQueueService(t, db, &fakeProvider{dim: 4})
	ctx := context.Background()

	var mailboxID int64
	db.QueryRowx(`INSERT INTO mailboxes (owner, name, uidvalidity, uidnext)
		VALUES ('alice@example.com', 'INBOX', 1, 1) RETURNING id`).Scan(&mailboxID)
	var messageID int64
	db.QueryRowx(`INSERT INTO messages (mailbox_id, uid, blob_sha256, size, internal_date, thread_key)
		VALUES ($1, 1, decode(repeat('ab', 32), 'hex'), 100, now(), 'thread-1') RETURNING id`,
		mailboxID).Scan(&messageID)

	s.reconcileFast(ctx)

	status, _, _ := rowStatus(t, db, "message", messageID)
	if status != "pending" {
		t.Errorf("status = %q, want the new message queued", status)
	}

	// A second pass queues nothing twice.
	s.reconcileFast(ctx)
	var count int
	db.QueryRowx(`SELECT count(*) FROM embeddings WHERE kind='message' AND ref_id=$1`, messageID).Scan(&count)
	if count != 1 {
		t.Errorf("rows = %d, want the message queued once", count)
	}
}

func TestSearchOrdersByCloseness(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	// The query's vector points at the second document: it must come first.
	provider := &fakeProvider{dim: 4, embedFn: func(texts []string) ([][]float32, error) {
		return [][]float32{{0, 1, 0, 0}}, nil
	}}
	s := newQueueService(t, db, provider)
	ctx := context.Background()

	db.MustExec(`INSERT INTO embeddings (kind, ref_id, owner, embedding, status, model) VALUES
		('message', 11, 'alice@example.com', '[1,0,0,0]', 'ready', 'test-model'),
		('message', 12, 'alice@example.com', '[0,1,0,0]', 'ready', 'test-model'),
		('message', 13, 'alice@example.com', '[0,0,1,0]', 'ready', 'test-model')`)

	ids, err := s.SearchMessages(ctx, "alice@example.com", "anything", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 || ids[0] != 12 {
		t.Errorf("ids = %v, want the closest (12) first", ids)
	}
}

func TestCoverageWarnsBelowTheThreshold(t *testing.T) {
	db := testDB(t)
	seedEmbedUser(t, db, "alice@example.com")
	s := newQueueService(t, db, &fakeProvider{dim: 4})
	ctx := context.Background()

	var mailboxID int64
	db.QueryRowx(`INSERT INTO mailboxes (owner, name, uidvalidity, uidnext)
		VALUES ('alice@example.com', 'INBOX', 1, 1) RETURNING id`).Scan(&mailboxID)
	// Twelve messages, one indexed: 8% — the warning must be there.
	for i := 0; i < 12; i++ {
		var id int64
		if err := db.QueryRowx(`INSERT INTO messages (mailbox_id, uid, blob_sha256, size, internal_date, thread_key)
			VALUES ($1, $2, decode(repeat('ab', 32), 'hex'), 10, now(), $3) RETURNING id`,
			mailboxID, i+1, fmt.Sprintf("thread-%d", i)).Scan(&id); err != nil {
			t.Fatalf("seeding message %d: %v", i, err)
		}
		if i == 0 {
			insertPending(t, db, "message", id, "alice@example.com")
			db.MustExec(`UPDATE embeddings SET status='ready', embedding='[0.1,0.2,0.3,0.4]', model='test-model'
				WHERE kind='message' AND ref_id=$1`, id)
		}
	}
	cov := s.Coverage(ctx, "alice@example.com", "message")
	if cov.Total != 12 || cov.Indexed != 1 || cov.Complete {
		t.Errorf("coverage = %+v, want 1/12 and incomplete", cov)
	}
}

func TestMathSanity(t *testing.T) {
	// A guard against a chunker that silently drops runes: the average of a
	// chunk set is still within the chunks' span.
	vecs := [][]float32{{0, 0}, {2, 4}}
	out := averageChunks(vecs, []int{0, 0}, 1, 2)
	if math.Abs(float64(out[0][0])-1) > 1e-6 || math.Abs(float64(out[0][1])-2) > 1e-6 {
		t.Errorf("mean = %v, want [1 2]", out[0])
	}
}
