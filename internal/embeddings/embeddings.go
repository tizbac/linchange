// Package embeddings is the index behind AI search: message headers and
// bodies, and drive files, are turned into vectors by a configured endpoint
// and stored in PostgreSQL with pgvector, and searching retrieves by meaning
// instead of by words.
//
// The index is a durable queue as much as a store. Every item that still
// needs an embedding is a row with a status in the embeddings table, claimed
// by a small pool of background workers, so:
//
//   - a restart resumes exactly where it stopped — the rows are the record;
//   - an endpoint that is down backs its items off and retries them on a
//     timer instead of failing them permanently;
//   - the work runs off the request path, in bounded batches, and no request
//     ever waits for an embedding to be computed;
//   - a panic in one item — a hostile PDF, a malformed document — is recovered
//     and fails that item, never the server.
//
// Indexing runs newest first: the mail and files a user can see now are
// embedded before the older ones behind them, so the index is useful the
// moment it is switched on.
package embeddings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/webmail"
)

// BuiltinEndpoint is the address the linchange-ai service listens on: the
// llama.cpp server running the embeddinggemma model, started by its own
// systemd unit. A crash restarts the unit without this server noticing, and
// the index resumes where it left off.
const BuiltinEndpoint = "http://127.0.0.1:8191/v1"

// Modes the configuration accepts.
const (
	ModeOff     = "off"
	ModeBuiltin = "builtin"
)

// maxImageBytes bounds the image bytes sent to the endpoint: a very large
// picture is refused rather than carried, and the item says so.
const maxImageBytes = 8 << 20

// Config is what the deployment says about the index.
type Config struct {
	// Mode is off, builtin, or the URL of an OpenAI-compatible endpoint.
	Mode string
	// URL overrides the builtin service's address; in URL mode the URL is
	// the mode.
	URL string
	// APIKey authenticates against a URL endpoint; the builtin service needs
	// no key.
	APIKey string
	// Model is the deployment's embedding model; an organization may override
	// it for its own members.
	Model string
	// Dimensions is the vector width the model produces, recorded beside every
	// vector and checked before one is stored.
	Dimensions int
	// ContextTokens is the model's context window: text longer than one window
	// is split into partially overlapping chunks and their vectors averaged.
	// Zero means the deployment's default (8192).
	ContextTokens int
	// ModelForOwner resolves the model one owner's items are embedded with —
	// the organization's override, or the deployment's when there is none.
	// Empty means the deployment's Model for everybody.
	ModelForOwner func(ctx context.Context, owner string) string
	// Workers is the size of the background pool. One or two is right: the
	// endpoint, not the pool, is the bottleneck, and a small pool is what keeps
	// the indexing from competing with requests for CPU.
	Workers int
	// BatchSize is how many items one claim takes and one endpoint call
	// carries.
	BatchSize int
	// FastInterval is how often the queue looks for new work: new mail, new
	// files, edited files, and the reclaim of items a crashed server left
	// half-claimed.
	FastInterval time.Duration
	// SlowInterval is how often the deep scan runs: the backfill of items the
	// fast scan's watermark passed, and the re-queue of vectors a model change
	// obsoleted.
	SlowInterval time.Duration
}

// Service owns the queue and the searches. It is safe to use before Start:
// the searches answer "not available" until the index is running.
type Service struct {
	db       *sqlx.DB
	cfg      Config
	provider Provider
	mail     *webmail.Service
	drive    *files.Service
	log      *slog.Logger

	enabled   bool // the deployment turned the index on
	available bool // and the database has the table to keep it in

	notify chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	lastErr string
}

// New builds the service. Nothing is started; call Start with the server's
// context.
func New(db *sqlx.DB, cfg Config, mail *webmail.Service, drive *files.Service, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	s := &Service{
		db:     db,
		cfg:    cfg,
		mail:   mail,
		drive:  drive,
		log:    log,
		notify: make(chan struct{}, 1),
	}
	switch {
	case mode == "" || mode == ModeOff:
		s.cfg.Mode = ModeOff
	case mode == ModeBuiltin:
		s.cfg.Mode = ModeBuiltin
		if strings.TrimSpace(cfg.URL) == "" {
			s.cfg.URL = BuiltinEndpoint
		}
		s.provider = NewHTTPProvider(s.cfg.URL, cfg.APIKey, cfg.Model, 2*time.Minute)
	case strings.HasPrefix(mode, "http://"), strings.HasPrefix(mode, "https://"):
		s.cfg.Mode = "url"
		s.cfg.URL = mode
		s.provider = NewHTTPProvider(mode, cfg.APIKey, cfg.Model, 2*time.Minute)
	default:
		// The configuration validator refuses this before the server starts;
		// reaching here means a hand-built config, and the index stays off
		// rather than guessing at an endpoint.
		s.log.Warn("embeddings: unknown mode, the index stays off", "mode", cfg.Mode)
		s.cfg.Mode = ModeOff
	}
	if s.cfg.Dimensions <= 0 {
		s.cfg.Dimensions = 768
	}
	if s.cfg.ContextTokens <= 0 {
		s.cfg.ContextTokens = 8192
	}
	if s.cfg.Model == "" {
		s.cfg.Model = "embeddinggemma-2"
	}
	if s.cfg.Workers <= 0 {
		s.cfg.Workers = 2
	}
	if s.cfg.BatchSize <= 0 {
		s.cfg.BatchSize = 8
	}
	if s.cfg.FastInterval <= 0 {
		s.cfg.FastInterval = 15 * time.Second
	}
	if s.cfg.SlowInterval <= 0 {
		s.cfg.SlowInterval = 5 * time.Minute
	}
	s.enabled = s.cfg.Mode != ModeOff
	return s
}

// Enabled reports whether the deployment turned the index on.
func (s *Service) Enabled() bool { return s.enabled }

// Available reports whether the index can actually run: on, and the database
// carries the pgvector table.
func (s *Service) Available() bool { return s.enabled && s.available }

// Start brings the queue up. It is a no-op when the index is off or the
// database cannot carry it, and it never fails the server: an index that
// cannot start reports why and stays out of the way.
func (s *Service) Start(ctx context.Context) {
	if !s.enabled {
		return
	}
	var table string
	err := s.db.GetContext(ctx, &table, `SELECT to_regclass('public.embeddings')::text`)
	if err != nil {
		s.log.Error("embeddings: the index is configured but the database could not be asked about it",
			"error", err)
		return
	}
	if table == "" || table == "null" {
		s.log.Warn("embeddings: the index is configured but this database has no pgvector — " +
			"AI search stays unavailable; run PostgreSQL with the pgvector extension to enable it")
		return
	}
	s.available = true

	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	for i := 0; i < s.cfg.Workers; i++ {
		s.wg.Add(1)
		go s.supervise(runCtx, fmt.Sprintf("worker-%d", i), s.workerLoop)
	}
	s.wg.Add(1)
	go s.supervise(runCtx, "reconciler", func(ctx context.Context) { s.reconcileLoop(ctx) })
	s.wake()
}

// Stop ends the queue and waits for the workers to leave their current item.
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

// supervise runs one background goroutine so that a panic in it is logged and
// the goroutine ends, instead of taking the process down with it. The loops
// inside recover per item as well; this is the last net.
func (s *Service) supervise(ctx context.Context, name string, fn func(context.Context)) {
	defer s.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("embeddings: a background goroutine panicked and was stopped",
				"part", name, "panic", r)
		}
	}()
	fn(ctx)
}

// safe runs one unit of background work behind a recover: a panic fails that
// unit, logs, and the loop goes on.
func (s *Service) safe(part string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("embeddings: recovered from a panic in background work",
				"part", part, "panic", r)
		}
	}()
	fn()
}

func (s *Service) wake() {
	select {
	case s.notify <- struct{}{}:
	default:
		// Already awake; the workers will see the new rows on their next pass.
	}
}

func (s *Service) setError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	s.lastErr = err.Error()
	s.mu.Unlock()
}

// --- the queue -----------------------------------------------------------------

func (s *Service) workerLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.notify:
		case <-time.After(2 * time.Second):
			// A safety pulse: a wake that was coalesced away, or a row that
			// became due, must not wait for the next scan to be picked up.
		}
		for {
			if ctx.Err() != nil {
				return
			}
			var drained bool
			s.safe("drain", func() { drained = s.drain(ctx) })
			if !drained {
				break
			}
		}
	}
}

// claimItem is one queued item, as the worker holds it.
type claimItem struct {
	Kind     string
	RefID    int64
	Owner    string
	Attempts int
}

// drain claims one batch and processes it; it reports whether there is more
// work to take.
func (s *Service) drain(ctx context.Context) bool {
	batch, err := s.claim(ctx)
	if err != nil {
		s.setError(err)
		s.log.Error("embeddings: claiming the queue failed", "error", err)
		return false
	}
	if len(batch) == 0 {
		return false
	}
	s.process(ctx, batch)
	return true
}

// claim takes one batch of pending items, newest first: messages before
// files, and within each the highest id first, so the mail and files a user
// can see now are indexed before the older ones behind them.
func (s *Service) claim(ctx context.Context) ([]claimItem, error) {
	rows, err := s.db.QueryxContext(ctx, `
		UPDATE embeddings SET status = 'processing', updated_at = now()
		WHERE ctid IN (
			SELECT ctid FROM embeddings
			WHERE status = 'pending' AND not_before <= now()
			ORDER BY CASE kind WHEN 'message' THEN 0 ELSE 1 END, ref_id DESC
			LIMIT $1
		)
		RETURNING kind, ref_id, owner, attempts`, s.cfg.BatchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []claimItem
	for rows.Next() {
		var item claimItem
		if err := rows.Scan(&item.Kind, &item.RefID, &item.Owner, &item.Attempts); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// errGone marks an item whose message or file no longer exists — or sits in
// the trash: its row is removed rather than retried.
var errGone = errors.New("embeddings: the item is gone")

// errRetryable marks a failure that is the infrastructure's, not the item's:
// a database blip while reading the content, for example. The item is backed
// off, not failed.
type errRetryable struct{ error }

// itemState is where one item ended up after its content was read.
type itemState int

const (
	stateReady  itemState = iota // has text or an image to embed
	stateGone                    // the row leaves the queue
	stateRetry                   // back off and try again later
	stateFailed                  // the item is permanently out
)

// prepared is one claimed item on its way through the queue.
type prepared struct {
	item   claimItem
	state  itemState
	text   string
	image  string // a data: URL, for images
	reason string // the failure or retry reason
}

// process embeds one claimed batch. The texts go to the endpoint in a single
// call — the endpoint, not the pool, is the bottleneck — and the outcome is
// applied per item: stored, backed off, failed or removed. Nothing here runs
// on a request's goroutine, and every step is behind a recover.
func (s *Service) process(ctx context.Context, batch []claimItem) {
	preps := make([]prepared, 0, len(batch))
	for _, item := range batch {
		p := prepared{item: item, state: stateReady}
		s.safe("item-content", func() {
			content, err := s.itemContent(ctx, item)
			switch {
			case err == nil:
				p.text, p.image = content.text, content.image
			case errors.Is(err, errGone):
				p.state, p.reason = stateGone, ""
			default:
				var retry errRetryable
				if errors.As(err, &retry) {
					p.state, p.reason = stateRetry, retry.Error()
				} else {
					p.state, p.reason = stateFailed, err.Error()
				}
			}
		})
		preps = append(preps, p)
	}

	// The gone items leave the queue entirely.
	var gone []claimItem
	for _, p := range preps {
		if p.state == stateGone {
			gone = append(gone, p.item)
		}
	}
	s.remove(ctx, gone)

	// Content that could not be read backs off; content that cannot be read
	// at all fails, each item with its own reason.
	var retries []claimItem
	var failed []claimItem
	reasonOf := make(map[int64]string, len(preps))
	for _, p := range preps {
		switch p.state {
		case stateRetry:
			retries = append(retries, p.item)
		case stateFailed:
			failed = append(failed, p.item)
			reasonOf[p.item.RefID] = p.reason
		}
	}
	s.backoff(ctx, retries, "the content could not be read; it will be retried")
	s.fail(ctx, failed, func(item claimItem) string { return reasonOf[item.RefID] })

	// The texts, chunked to the model's context and embedded in one call. A
	// message or a document longer than one window becomes partially
	// overlapping chunks, and the item's vector is the mean of their vectors:
	// the whole text is represented, and nothing is silently truncated.
	var textIdx []int
	var chunkOwner []int // which prepared item each chunk belongs to
	var texts []string
	for i := range preps {
		if preps[i].state == stateReady && preps[i].image == "" && preps[i].text != "" {
			textIdx = append(textIdx, i)
			for _, chunk := range chunkText(preps[i].text, s.chunkChars()) {
				chunkOwner = append(chunkOwner, len(textIdx)-1)
				texts = append(texts, chunk)
			}
		}
	}
	if len(textIdx) > 0 {
		vectors, err := s.provider.Embed(ctx, texts)
		if err == nil {
			vectors = averageChunks(vectors, chunkOwner, len(textIdx), s.cfg.Dimensions)
		}
		s.applyVectors(ctx, textIdx, preps, vectors, err)
	}

	// The images, one call each: the multimodal shape carries one image per
	// request, and an image endpoint that is down backs each of them off on
	// its own.
	for i := range preps {
		p := &preps[i]
		if p.state != stateReady || p.image == "" {
			continue
		}
		vec, err := s.provider.EmbedImage(ctx, p.image)
		s.applyVector(ctx, i, preps, vec, err)
	}
}

// applyVectors stores one batch endpoint answer, or spreads its failure over
// the items it was asked for.
func (s *Service) applyVectors(ctx context.Context, idx []int, preps []prepared, vectors [][]float32, err error) {
	items := pickIdx(preps, idx)
	if err != nil {
		var pe *ProviderError
		if errors.As(err, &pe) && pe.Transient {
			s.backoff(ctx, items, pe.Msg)
		} else {
			s.fail(ctx, items, func(claimItem) string { return err.Error() })
		}
		s.setError(err)
		return
	}
	if len(vectors) != len(idx) {
		s.backoff(ctx, items, fmt.Sprintf("the endpoint answered %d vectors for %d inputs", len(vectors), len(idx)))
		return
	}
	for k, i := range idx {
		s.applyVector(ctx, i, preps, vectors[k], nil)
	}
}

// applyVector stores one item's vector, or records why it could not be.
func (s *Service) applyVector(ctx context.Context, i int, preps []prepared, vec []float32, err error) {
	item := preps[i].item
	if err != nil {
		var pe *ProviderError
		if errors.As(err, &pe) && pe.Transient {
			s.backoff(ctx, []claimItem{item}, pe.Msg)
		} else {
			s.fail(ctx, []claimItem{item}, func(claimItem) string { return err.Error() })
		}
		s.setError(err)
		return
	}
	if len(vec) != s.cfg.Dimensions {
		s.fail(ctx, []claimItem{item}, func(claimItem) string {
			return fmt.Sprintf(
				"the model produced %d dimensions, the index expects %d — check ai.embedding_dimensions",
				len(vec), s.cfg.Dimensions)
		})
		return
	}
	s.store(ctx, item, vec)
}

func (s *Service) store(ctx context.Context, item claimItem, vec []float32) {
	s.safe("store", func() {
		literal := vectorLiteral(vec)
		model := s.modelFor(ctx, item.Owner)
		res, err := s.db.ExecContext(ctx, `
			UPDATE embeddings
			SET status = 'ready', embedding = $1::vector, model = $2, error = '',
			    attempts = 0, processed_at = now(), updated_at = now()
			WHERE kind = $3 AND ref_id = $4 AND owner = $5 AND status = 'processing'`,
			literal, model, item.Kind, item.RefID, item.Owner)
		if err != nil {
			s.setError(err)
			s.log.Error("embeddings: storing a vector failed", "kind", item.Kind, "id", item.RefID, "error", err)
			return
		}
		// Zero rows means the item was re-queued or removed while it was being
		// embedded — an edited file, a deleted message. The queue decides what
		// happens next; this answer is dropped.
		if n, _ := res.RowsAffected(); n == 0 {
			s.log.Debug("embeddings: dropped a vector for an item the queue had moved on",
				"kind", item.Kind, "id", item.RefID)
		}
	})
}

// backoff returns items to the queue with a growing delay: an endpoint that
// is down is retried on a timer, and its items are never failed for it. The
// state write outlives the run context — a server going down must not leave
// an item claimed forever.
func (s *Service) backoff(ctx context.Context, items []claimItem, reason string) {
	if len(items) == 0 {
		return
	}
	writeCtx := context.WithoutCancel(ctx)
	for _, item := range items {
		delay := retryDelay(item.Attempts)
		if _, err := s.db.ExecContext(writeCtx, `
			UPDATE embeddings
			SET status = 'pending', attempts = attempts + 1,
			    not_before = now() + make_interval(secs => $1::double precision),
			    error = $2, updated_at = now()
			WHERE kind = $3 AND ref_id = $4 AND status = 'processing'`,
			delay.Seconds(), reason, item.Kind, item.RefID); err != nil {
			s.setError(err)
			s.log.Error("embeddings: backing an item off failed", "kind", item.Kind, "id", item.RefID, "error", err)
		}
	}
	s.wake()
}

// retryDelay is the backoff for an item that has failed attempts times: thirty
// seconds, doubling, up to ten minutes.
func retryDelay(attempts int) time.Duration {
	const cap = 10 * time.Minute
	d := 30 * time.Second
	for i := 0; i < attempts && i < 20; i++ {
		d *= 2
		if d >= cap {
			return cap
		}
	}
	return d
}

// fail marks items permanently out, each with its own reason.
func (s *Service) fail(ctx context.Context, items []claimItem, reasonFor func(claimItem) string) {
	if len(items) == 0 {
		return
	}
	writeCtx := context.WithoutCancel(ctx)
	for _, item := range items {
		if _, err := s.db.ExecContext(writeCtx, `
			UPDATE embeddings
			SET status = 'failed', error = $1, updated_at = now()
			WHERE kind = $2 AND ref_id = $3 AND status = 'processing'`,
			reasonFor(item), item.Kind, item.RefID); err != nil {
			s.log.Error("embeddings: failing an item failed", "kind", item.Kind, "id", item.RefID, "error", err)
		}
	}
}

func (s *Service) remove(ctx context.Context, items []claimItem) {
	if len(items) == 0 {
		return
	}
	writeCtx := context.WithoutCancel(ctx)
	for _, item := range items {
		if _, err := s.db.ExecContext(writeCtx, `
			DELETE FROM embeddings WHERE kind = $1 AND ref_id = $2`,
			item.Kind, item.RefID); err != nil {
			s.log.Error("embeddings: removing a gone item failed", "kind", item.Kind, "id", item.RefID, "error", err)
		}
	}
}

func pickIdx(preps []prepared, idx []int) []claimItem {
	out := make([]claimItem, 0, len(idx))
	for _, i := range idx {
		out = append(out, preps[i].item)
	}
	return out
}

// vectorLiteral renders a vector in the text form pgvector stores: the values
// between square brackets, comma separated.
func vectorLiteral(vec []float32) string {
	parts := make([]string, len(vec))
	for i, v := range vec {
		parts[i] = strconv.FormatFloat(float64(v), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// chunkChars is the character budget one chunk may carry: three characters a
// token, on the safe side of the model's context window, so a chunk never
// overflows the endpoint even for text that tokenizes densely.
func (s *Service) chunkChars() int {
	chars := s.cfg.ContextTokens * 3
	if chars < 1024 {
		chars = 1024
	}
	return chars
}

// chunkText splits text longer than the model's context into partially
// overlapping chunks. The overlap is a tenth of a chunk: a sentence straddling
// a cut appears whole in both chunks around it, so its meaning survives the
// split. Cuts prefer a paragraph or sentence boundary near the end of the
// chunk, so chunks read as text and not as sliced ribbons.
func chunkText(text string, maxChars int) []string {
	runes := []rune(text)
	if maxChars <= 0 || len(runes) <= maxChars {
		return []string{text}
	}
	overlap := maxChars / 10
	if overlap < 64 {
		overlap = 64
	}
	if overlap >= maxChars {
		overlap = maxChars / 4
	}
	step := maxChars - overlap
	var chunks []string
	for start := 0; start < len(runes); start += step {
		end := start + maxChars
		if end >= len(runes) {
			chunks = append(chunks, string(runes[start:]))
			break
		}
		// Move the cut back to the nearest paragraph or sentence end inside
		// the last fifth of the chunk, when one is there: the overlap then
		// carries the boundary, and neither chunk loses the sentence's tail.
		// The cut never falls before the next chunk's start, so consecutive
		// chunks always overlap and no rune is skipped between them.
		cut := end
		lowest := end - maxChars/5
		if floor := start + step; lowest < floor {
			lowest = floor
		}
		for i := end; i > lowest; i-- {
			if runes[i-1] == '\n' || (i >= 2 && runes[i-1] == '.' && runes[i-2] == ' ') {
				cut = i
				break
			}
		}
		chunks = append(chunks, string(runes[start:cut]))
	}
	return chunks
}

// averageChunks folds each item's chunk vectors into one vector: their mean.
// The chunks of one item are the ones the endpoint answered for it, in order;
// a chunk count that disagrees with the vector count is an error the caller
// spreads over the item, not something to average away.
func averageChunks(vectors [][]float32, chunkOwner []int, items, dims int) [][]float32 {
	if len(vectors) != len(chunkOwner) {
		// Leave the mismatch for applyVectors to report: it spreads the
		// endpoint's failure over the items the call was asked for.
		return vectors
	}
	sums := make([][]float32, items)
	counts := make([]int, items)
	for i, vec := range vectors {
		item := chunkOwner[i]
		if sums[item] == nil {
			sums[item] = make([]float32, dims)
		}
		for d, v := range vec {
			if d < dims {
				sums[item][d] += v
			}
		}
		counts[item]++
	}
	out := make([][]float32, items)
	for i := range out {
		if counts[i] == 0 {
			continue
		}
		mean := make([]float32, dims)
		for d := range mean {
			mean[d] = sums[i][d] / float32(counts[i])
		}
		out[i] = mean
	}
	return out
}

// --- content -------------------------------------------------------------------

type itemContent struct {
	text  string
	image string
}

// itemContent reads what one item is made of: a message's headers and body,
// or a file's extracted text — or, for an image, the image itself, so that a
// picture can be found by picture and by the words on it.
func (s *Service) itemContent(ctx context.Context, item claimItem) (itemContent, error) {
	switch item.Kind {
	case "message":
		if s.mail == nil {
			return itemContent{}, errRetryable{errors.New("the mail service is not available")}
		}
		detail, err := s.mail.Message(ctx, item.Owner, item.RefID)
		if err != nil {
			if isNotFound(err) {
				return itemContent{}, errGone
			}
			return itemContent{}, errRetryable{err}
		}
		for _, flag := range detail.Flags {
			if flag == `\Deleted` {
				return itemContent{}, errGone
			}
		}
		// The document half of the model's search shape: the title it ranks
		// by, and the text it reads.
		title := detail.Subject
		if strings.TrimSpace(title) == "" {
			title = "none"
		}
		return itemContent{text: "title: " + title + " | text: " + buildMessageText(detail)}, nil
	case "file":
		if s.drive == nil {
			return itemContent{}, errRetryable{errors.New("the files service is not available")}
		}
		file, data, err := s.drive.Get(ctx, item.Owner, item.RefID)
		if err != nil {
			if isNotFound(err) {
				return itemContent{}, errGone
			}
			return itemContent{}, errRetryable{err}
		}
		if file.TrashedAt != nil {
			return itemContent{}, errGone
		}
		mime := strings.ToLower(strings.TrimSpace(file.MIME))
		if isRasterImage(mime, file.Name) {
			if int64(len(data)) > maxImageBytes {
				return itemContent{}, fmt.Errorf("the image is %d bytes, above the %d byte limit for embedding",
					len(data), maxImageBytes)
			}
			return itemContent{image: dataURL(mime, data)}, nil
		}
		text := ExtractText(file.Name, mime, data)
		if strings.TrimSpace(text) == "" {
			// Nothing could be read out of it: the name and the type are still
			// worth searching by, and a file called "invoice-2026.pdf" should
			// be findable by "invoice" even if its pages are scans.
			text = fmt.Sprintf("File: %s (%s)", file.Name, mime)
		}
		return itemContent{text: "title: " + file.Name + " | text: " + text}, nil
	default:
		return itemContent{}, fmt.Errorf("unknown item kind %q", item.Kind)
	}
}

// buildMessageText renders what the model sees for one message: the headers
// that identify it and the body that answers about it.
func buildMessageText(d webmail.MessageDetail) string {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\n", addressField(d.From))
	fmt.Fprintf(&b, "To: %s\n", addressField(d.To))
	if cc := addressField(d.Cc); cc != "" {
		fmt.Fprintf(&b, "Cc: %s\n", cc)
	}
	if d.Subject != "" {
		fmt.Fprintf(&b, "Subject: %s\n", d.Subject)
	}
	if !d.Date.IsZero() {
		fmt.Fprintf(&b, "Date: %s\n", d.Date.Format(time.RFC1123Z))
	}
	b.WriteString("\n")
	body := strings.TrimSpace(d.TextBody)
	if body == "" {
		body = strings.TrimSpace(StripHTML(d.HTMLBody))
	}
	if body == "" {
		body = "(the message has no text body)"
	}
	const bodyLimit = 8000
	if runes := []rune(body); len(runes) > bodyLimit {
		body = string(runes[:bodyLimit]) + "\n… (truncated)"
	}
	b.WriteString(body)
	return b.String()
}

func addressField(addrs []webmail.Address) string {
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

// modelFor resolves the model one owner's items carry: the organization's
// override when there is one, the deployment's otherwise.
func (s *Service) modelFor(ctx context.Context, owner string) string {
	if s.cfg.ModelForOwner != nil {
		if m := strings.TrimSpace(s.cfg.ModelForOwner(ctx, owner)); m != "" {
			return m
		}
	}
	return s.cfg.Model
}

// isNotFound recognises the not-found answers of the mail, files and store
// layers: an item behind one of them is gone, and its row leaves the queue.
func isNotFound(err error) bool {
	return errors.Is(err, store.ErrNotFound) ||
		errors.Is(err, webmail.ErrNotFound) ||
		errors.Is(err, files.ErrNotFound)
}

// --- the reconciler ------------------------------------------------------------

func (s *Service) reconcileLoop(ctx context.Context) {
	fast := time.NewTicker(s.cfg.FastInterval)
	slow := time.NewTicker(s.cfg.SlowInterval)
	defer fast.Stop()
	defer slow.Stop()

	// Resume at once: pending work from before a restart, and anything that
	// arrived while the server was down, start being indexed immediately.
	s.safe("reconcile-fast", func() { s.reconcileFast(ctx) })
	s.wake()

	for {
		select {
		case <-ctx.Done():
			return
		case <-fast.C:
			s.safe("reconcile-fast", func() { s.reconcileFast(ctx) })
			s.wake()
		case <-slow.C:
			s.safe("reconcile-slow", func() { s.reconcileSlow(ctx) })
			s.wake()
		}
	}
}

// reconcileFast is the frequent pass: new mail and new files above the
// watermark, edited files re-queued, and items a crashed server left claimed
// returned to the queue. Every statement is bounded, so the pass never turns
// into a long transaction.
func (s *Service) reconcileFast(ctx context.Context) {
	// New messages. Message ids only ever grow, so everything above the newest
	// item already seen is new — newest first, so a backlog is indexed from
	// the most recent mail down.
	s.queueMissing(ctx, `
		INSERT INTO embeddings (kind, ref_id, owner, status)
		SELECT 'message', m.id, mb.owner, 'pending'
		FROM messages m
		JOIN mailboxes mb ON mb.id = m.mailbox_id
		WHERE m.id > COALESCE(
			(SELECT MAX(ref_id) FROM embeddings
			 WHERE kind = 'message' AND status <> 'pending'), 0)
		ORDER BY m.id DESC
		LIMIT 200
		ON CONFLICT (kind, ref_id) DO NOTHING`)

	// New files, the same way.
	s.queueMissing(ctx, `
		INSERT INTO embeddings (kind, ref_id, owner, status)
		SELECT 'file', f.id, df.owner, 'pending'
		FROM drive_files f
		JOIN drive_folders df ON df.id = f.folder_id
		WHERE f.id > COALESCE(
			(SELECT MAX(ref_id) FROM embeddings
			 WHERE kind = 'file' AND status <> 'pending'), 0)
		ORDER BY f.id DESC
		LIMIT 200
		ON CONFLICT (kind, ref_id) DO NOTHING`)

	// Edited files: a replaced or renamed file keeps its id, so the watermark
	// cannot see the change — its updated_at past the last embedding is what
	// re-queues it. A draft, by contrast, is saved as a new message and the
	// first pass above already carries it.
	s.safe("requeue-edited", func() {
		if _, err := s.db.ExecContext(ctx, `
			UPDATE embeddings SET status = 'pending', error = '', attempts = 0,
				not_before = now(), updated_at = now()
			WHERE ctid IN (
				SELECT e.ctid
				FROM embeddings e
				JOIN drive_files f ON f.id = e.ref_id
				WHERE e.kind = 'file' AND e.status IN ('ready', 'failed')
				  AND f.updated_at > COALESCE(e.processed_at, e.created_at)
				LIMIT 100
			)`); err != nil {
			s.setError(err)
			s.log.Error("embeddings: re-queueing edited files failed", "error", err)
		}
	})

	// Items a server restart left claimed: ten minutes without a touch is a
	// crashed worker, and the item goes back to the queue.
	s.safe("reclaim", func() {
		if _, err := s.db.ExecContext(ctx, `
			UPDATE embeddings SET status = 'pending', not_before = now(), updated_at = now()
			WHERE status = 'processing' AND updated_at < now() - interval '10 minutes'`); err != nil {
			s.log.Error("embeddings: reclaiming stale items failed", "error", err)
		}
	})
}

// reconcileSlow is the deep pass: the backfill of items the watermark passed
// (mail that arrived out of order, rows whose embedding was removed), and the
// re-queue of vectors an organization's model change obsoleted.
func (s *Service) reconcileSlow(ctx context.Context) {
	s.queueMissing(ctx, `
		INSERT INTO embeddings (kind, ref_id, owner, status)
		SELECT 'message', m.id, mb.owner, 'pending'
		FROM messages m
		JOIN mailboxes mb ON mb.id = m.mailbox_id
		WHERE NOT EXISTS (
			SELECT 1 FROM embeddings e WHERE e.kind = 'message' AND e.ref_id = m.id)
		ORDER BY m.id DESC
		LIMIT 200
		ON CONFLICT (kind, ref_id) DO NOTHING`)

	s.queueMissing(ctx, `
		INSERT INTO embeddings (kind, ref_id, owner, status)
		SELECT 'file', f.id, df.owner, 'pending'
		FROM drive_files f
		JOIN drive_folders df ON df.id = f.folder_id
		WHERE NOT EXISTS (
			SELECT 1 FROM embeddings e WHERE e.kind = 'file' AND e.ref_id = f.id)
		ORDER BY f.id DESC
		LIMIT 200
		ON CONFLICT (kind, ref_id) DO NOTHING`)

	// A model change re-queues what the old model produced, owner by owner:
	// vectors of different models must not meet in one search.
	s.safe("model-reset", func() { s.resetStaleModels(ctx) })
}

func (s *Service) queueMissing(ctx context.Context, query string) {
	res, err := s.db.ExecContext(ctx, query)
	if err != nil {
		s.setError(err)
		s.log.Error("embeddings: queueing missing items failed", "error", err)
		return
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		s.wake()
	}
}

func (s *Service) resetStaleModels(ctx context.Context) {
	owners, err := s.db.QueryxContext(ctx, `
		SELECT DISTINCT owner FROM embeddings
		WHERE status IN ('ready', 'processing') LIMIT 50`)
	if err != nil {
		s.log.Error("embeddings: reading the indexed owners failed", "error", err)
		return
	}
	defer owners.Close()
	var list []string
	for owners.Next() {
		var owner string
		if err := owners.Scan(&owner); err == nil {
			list = append(list, owner)
		}
	}
	for _, owner := range list {
		current := s.modelFor(ctx, owner)
		if _, err := s.db.ExecContext(ctx, `
			UPDATE embeddings SET status = 'pending', model = '', error = '',
				attempts = 0, not_before = now(), updated_at = now()
			WHERE owner = $1 AND status = 'ready' AND model <> $2`,
			owner, current); err != nil {
			s.log.Error("embeddings: re-queueing stale vectors failed", "owner", owner, "error", err)
		}
	}
}

// --- status --------------------------------------------------------------------

// Counts is how many items sit in each state of the queue.
type Counts struct {
	Pending    int `json:"pending"`
	Processing int `json:"processing"`
	Ready      int `json:"ready"`
	Failed     int `json:"failed"`
}

// Status is what the administration page shows: whether the index is on and
// can run, what it runs with, and where the queue stands.
type Status struct {
	Enabled    bool   `json:"enabled"`
	Available  bool   `json:"available"`
	Mode       string `json:"mode"`
	Model      string `json:"model"`
	Dimensions int    `json:"dimensions"`
	Endpoint   string `json:"endpoint,omitempty"`
	Counts     Counts `json:"counts"`
	LastError  string `json:"last_error,omitempty"`
}

// Status reads the queue's state. It never fails: a database that cannot be
// asked answers with the zeros it already knows.
func (s *Service) Status(ctx context.Context) Status {
	out := Status{
		Enabled:    s.enabled,
		Available:  s.available,
		Mode:       s.cfg.Mode,
		Model:      s.cfg.Model,
		Dimensions: s.cfg.Dimensions,
	}
	if s.enabled && s.provider != nil {
		out.Endpoint = s.provider.Name()
	}
	if s.available {
		rows, err := s.db.QueryxContext(ctx, `
			SELECT status, count(*) FROM embeddings GROUP BY status`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var status string
				var n int
				if err := rows.Scan(&status, &n); err == nil {
					switch status {
					case "pending":
						out.Counts.Pending = n
					case "processing":
						out.Counts.Processing = n
					case "ready":
						out.Counts.Ready = n
					case "failed":
						out.Counts.Failed = n
					}
				}
			}
		}
	}
	s.mu.Lock()
	out.LastError = s.lastErr
	s.mu.Unlock()
	return out
}
