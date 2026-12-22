package embeddings

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The refusals the search endpoints answer with when the index cannot run.
// The browser turns each into a hint rather than an error page: AI search is
// a toggle, and a toggle that is not there yet says so.
var (
	ErrDisabled    = errors.New("AI search is not enabled on this server")
	ErrNotRunnable = errors.New("the AI search index is not available on this database")
)

// searchTimeout bounds one search — the query's embedding and the vector scan
// together — so a slow endpoint answers as "unavailable", not as a hung page.
const searchTimeout = 20 * time.Second

// coverageCompletePercent is the share of an owner's mail and files that must
// carry vectors before AI search calls the index complete. Below it, the
// search answers with a warning that results may be incomplete: the index is
// still working through the backlog, newest first.
const coverageCompletePercent = 90

// Coverage is how much of one owner's mail or files the index holds.
type Coverage struct {
	Indexed  int  `json:"indexed"`
	Total    int  `json:"total"`
	Complete bool `json:"complete"`
}

// notRunnableErr is the refusal for an index that is on but cannot run.
func (s *Service) notRunnableErr() error {
	if !s.enabled {
		return ErrDisabled
	}
	return ErrNotRunnable
}

// SearchMessages returns the ids of the owner's messages closest in meaning to
// the query, nearest first. The folder, when given, restricts the search the
// way the word search's folder does.
func (s *Service) SearchMessages(ctx context.Context, owner, query string, folderID int64, limit int) ([]int64, error) {
	if !s.Available() {
		return nil, s.notRunnableErr()
	}
	qctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	lit, model, err := s.queryVector(qctx, owner, query)
	if err != nil {
		return nil, err
	}
	q := `
		SELECT e.ref_id FROM embeddings e
		WHERE e.kind = 'message' AND e.owner = $1 AND e.status = 'ready' AND e.model = $2`
	args := []any{owner, model}
	n := 2
	if folderID > 0 {
		n++
		q += fmt.Sprintf(` AND e.ref_id IN (SELECT id FROM messages WHERE folder_id = $%d)`, n)
		args = append(args, folderID)
	}
	q += fmt.Sprintf(` ORDER BY e.embedding <=> $%d::vector LIMIT $%d`, n+1, n+2)
	args = append(args, lit, boundedLimit(limit))
	return s.searchIDs(qctx, q, args...)
}

// SearchFiles returns the ids of the owner's files closest in meaning to the
// query. The query is text, or — when imageDataURL is given — an image: the
// same vector space answers both, so a picture is found by picture and by the
// words on it, and a description is found by the pictures it matches.
func (s *Service) SearchFiles(ctx context.Context, owner, query, imageDataURL string, limit int) ([]int64, error) {
	if !s.Available() {
		return nil, s.notRunnableErr()
	}
	qctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	model := s.modelFor(qctx, owner)
	var lit string
	if imageDataURL != "" {
		vec, err := s.provider.EmbedImage(qctx, imageDataURL)
		if err != nil {
			return nil, err
		}
		if len(vec) != s.cfg.Dimensions {
			return nil, &ProviderError{Msg: fmt.Sprintf(
				"the model produced %d dimensions, the index expects %d", len(vec), s.cfg.Dimensions)}
		}
		lit = vectorLiteral(vec)
	} else {
		var err error
		lit, model, err = s.queryVector(qctx, owner, query)
		if err != nil {
			return nil, err
		}
	}
	q := fmt.Sprintf(`
		SELECT e.ref_id FROM embeddings e
		WHERE e.kind = 'file' AND e.owner = $1 AND e.status = 'ready' AND e.model = $2
		ORDER BY e.embedding <=> $3::vector LIMIT $4`)
	return s.searchIDs(qctx, q, owner, model, lit, boundedLimit(limit))
}

// queryVector embeds the query — chunked to the model's context like any other
// text, and averaged — and returns its literal beside the model the owner's
// index is kept with.
func (s *Service) queryVector(ctx context.Context, owner, query string) (string, string, error) {
	model := s.modelFor(ctx, owner)
	// The query half of the model's search shape: the same prefix the model
	// was trained to answer with, so a query meets the documents it indexed.
	vec, err := s.embedText(ctx, "task: search result | query: "+query)
	if err != nil {
		return "", "", err
	}
	return vectorLiteral(vec), model, nil
}

// embedText turns one text into one vector, however long it is: chunks within
// the model's context, embedded together, averaged into a single vector.
func (s *Service) embedText(ctx context.Context, text string) ([]float32, error) {
	chunks := chunkText(text, s.chunkChars())
	owner := make([]int, len(chunks))
	vectors, err := s.provider.Embed(ctx, chunks)
	if err != nil {
		return nil, err
	}
	if len(vectors) != len(chunks) {
		return nil, &ProviderError{Msg: fmt.Sprintf(
			"the endpoint answered %d vectors for %d chunks", len(vectors), len(chunks))}
	}
	averaged := averageChunks(vectors, owner, 1, s.cfg.Dimensions)
	if len(averaged) == 0 || averaged[0] == nil {
		return nil, &ProviderError{Msg: "the embeddings endpoint answered nothing for the query"}
	}
	vec := averaged[0]
	if len(vec) != s.cfg.Dimensions {
		return nil, &ProviderError{Msg: fmt.Sprintf(
			"the model produced %d dimensions, the index expects %d — check ai.embedding_dimensions",
			len(vec), s.cfg.Dimensions)}
	}
	return vec, nil
}

func (s *Service) searchIDs(ctx context.Context, query string, args ...any) ([]int64, error) {
	rows, err := s.db.QueryxContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("embeddings: the search failed: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("embeddings: the search failed: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// boundedLimit keeps a search page within bounds.
func boundedLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}

// Coverage reports how much of one owner's mail or files ("message" or "file")
// carries vectors. The search endpoints carry it with their results, and the
// browser shows the warning when Complete is false: the index is still
// working, and results may be incomplete until it has.
//
// A count that cannot be taken answers complete rather than warning: a broken
// measurement is no reason to tell the user their search is partial.
func (s *Service) Coverage(ctx context.Context, owner, kind string) Coverage {
	out := Coverage{Complete: true}
	if !s.Available() {
		return out
	}
	var indexed, total int
	var err error
	switch kind {
	case "file":
		indexed, err = s.count(ctx, `
			SELECT count(*) FROM embeddings
			WHERE kind = 'file' AND owner = $1 AND status = 'ready'`, owner)
		if err == nil {
			total, err = s.count(ctx, `
				SELECT count(*) FROM drive_files f
				JOIN drive_folders df ON df.id = f.folder_id
				WHERE df.owner = $1 AND f.trashed_at IS NULL`, owner)
		}
	default:
		indexed, err = s.count(ctx, `
			SELECT count(*) FROM embeddings
			WHERE kind = 'message' AND owner = $1 AND status = 'ready'`, owner)
		if err == nil {
			total, err = s.count(ctx, `
				SELECT count(*) FROM messages m
				JOIN mailboxes mb ON mb.id = m.mailbox_id
				WHERE mb.owner = $1 AND NOT ('\Deleted' = ANY(m.flags))`, owner)
		}
	}
	if err != nil {
		s.log.Error("embeddings: the coverage count failed", "kind", kind, "error", err)
		return Coverage{Complete: true}
	}
	out.Indexed = indexed
	out.Total = total
	if total > 0 && indexed*100 < total*coverageCompletePercent {
		out.Complete = false
	}
	return out
}

func (s *Service) count(ctx context.Context, query string, args ...any) (int, error) {
	var n int
	if err := s.db.GetContext(ctx, &n, query, args...); err != nil {
		return 0, err
	}
	return n, nil
}
