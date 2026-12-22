package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AddressCache is the composer's autocomplete cache: the addresses an account
// has seen across its own mail, with how often. It is a cache of a fact that
// lives in the message address rows — the migration backfilled it once and
// every path that files a message updates it as it goes — so drift can only
// mis-rank a suggestion, never invent an address.
type AddressCache struct{}

// NewAddressCache returns the repository. It is stateless, so this is free.
func NewAddressCache() *AddressCache { return &AddressCache{} }

// AddressSuggestion is one cached address with the figures the merge ranks by.
type AddressSuggestion struct {
	Address     string    `db:"address"`
	DisplayName string    `db:"display_name"`
	SentCount   int       `db:"sent_count"`
	TotalCount  int       `db:"total_count"`
	LastUsedAt  time.Time `db:"last_used_at"`
}

// Record adds one just-filed message's addresses to its owner's cache.
//
// The message and its address rows are the only input: the mailbox join
// decides who the owner is, whether the message lives in Sent (which is what
// the sent figure counts) and when it was filed, so every caller does the
// same thing regardless of which protocol filed the message. Call it after
// the message row and its addresses are committed — or within the transaction
// that wrote them — and treat a failure as a warning: an autocomplete cache
// is not worth failing a delivery over.
func (c *AddressCache) Record(ctx context.Context, qr Querier, messageID int64) error {
	const query = `
		WITH src AS (
			SELECT b.owner, m.internal_date AS filed,
			       (b.special_use = '\Sent' OR b.name = 'Sent') AS is_sent
			FROM messages m
			JOIN mailboxes b ON b.id = m.mailbox_id
			WHERE m.id = $1
		)
		INSERT INTO address_cache (owner, address, display_name, sent_count, total_count, last_used_at)
		SELECT src.owner,
		       lower(a.address),
		       COALESCE((array_agg(a.display_name ORDER BY a.header_name, a.position)
			             FILTER (WHERE btrim(a.display_name) <> ''))[1], ''),
		       count(*) FILTER (WHERE src.is_sent AND lower(a.header_name) <> 'from')::integer,
		       count(*)::integer,
		       src.filed
		FROM src
		JOIN message_addresses a ON a.message_id = $1
		WHERE btrim(a.address) <> '' AND lower(a.address) <> lower(src.owner)
		GROUP BY src.owner, lower(a.address), src.is_sent, src.filed
		ON CONFLICT (owner, address) DO UPDATE SET
			display_name = COALESCE(NULLIF(EXCLUDED.display_name, ''), address_cache.display_name),
			sent_count   = address_cache.sent_count + EXCLUDED.sent_count,
			total_count  = address_cache.total_count + EXCLUDED.total_count,
			last_used_at = GREATEST(COALESCE(address_cache.last_used_at, '-infinity'), EXCLUDED.last_used_at)`
	if _, err := qr.ExecContext(ctx, query, messageID); err != nil {
		return fmt.Errorf("store: recording address cache: %w", err)
	}
	return nil
}

// Suggest returns the owner's cached addresses matching a query, the ones
// used most in Sent first. The owner parameter is the whole authorization:
// only that owner's cache rows are read, so one account's correspondence can
// never surface in another's composer.
func (c *AddressCache) Suggest(ctx context.Context, qr Querier, owner, query string, limit int) ([]AddressSuggestion, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	prefix := likeEscape(query) + "%"
	contains := "%" + likeEscape(query) + "%"
	rows, err := qr.QueryxContext(ctx, `
		SELECT address, display_name, sent_count, total_count, last_used_at
		FROM address_cache
		WHERE owner = $1
		  AND (address LIKE $2
		       OR split_part(address, '@', 1) ILIKE $3
		       OR display_name ILIKE $3)
		ORDER BY sent_count DESC, total_count DESC,
		         last_used_at DESC NULLS LAST, display_name ASC, address ASC
		LIMIT $4`, owner, prefix, contains, limit)
	if err != nil {
		return nil, fmt.Errorf("store: suggesting cached addresses: %w", err)
	}
	defer rows.Close()
	var out []AddressSuggestion
	for rows.Next() {
		var row AddressSuggestion
		if err := rows.Scan(&row.Address, &row.DisplayName, &row.SentCount, &row.TotalCount, &row.LastUsedAt); err != nil {
			return nil, fmt.Errorf("store: scanning cached address: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterating cached addresses: %w", err)
	}
	return out, nil
}

// Counters returns the usage figures for a set of addresses, for merging into
// suggestions that came from an address book rather than the cache. Addresses
// with no cache row are absent from the map, which reads as zero usage.
func (c *AddressCache) Counters(ctx context.Context, qr Querier, owner string, addresses []string) (map[string]AddressSuggestion, error) {
	out := make(map[string]AddressSuggestion, len(addresses))
	if len(addresses) == 0 {
		return out, nil
	}
	// The placeholders are written out rather than expanded through sqlx.In:
	// the querier may be a transaction, and the expansion depends on the
	// driver's placeholder style.
	placeholders := make([]string, len(addresses))
	args := make([]any, 0, len(addresses)+1)
	args = append(args, owner)
	for i, address := range addresses {
		placeholders[i] = fmt.Sprintf("$%d", i+2)
		args = append(args, address)
	}
	query := fmt.Sprintf(`
		SELECT address, display_name, sent_count, total_count, last_used_at
		FROM address_cache
		WHERE owner = $1 AND address::text = ANY(ARRAY[%s]::text[])`,
		strings.Join(placeholders, ","))
	rows, err := qr.QueryxContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: reading cached address counters: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row AddressSuggestion
		if err := rows.Scan(&row.Address, &row.DisplayName, &row.SentCount, &row.TotalCount, &row.LastUsedAt); err != nil {
			return nil, fmt.Errorf("store: scanning cached address: %w", err)
		}
		out[strings.ToLower(row.Address)] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterating cached address counters: %w", err)
	}
	return out, nil
}

// likeEscape quotes the LIKE metacharacters in a user-typed query, so that a
// query of "%" matches the literal percent sign instead of every row.
func likeEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
