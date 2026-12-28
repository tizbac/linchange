package xmpp

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jmoiron/sqlx"
)

// Archive is the message archive management store (XEP-0313): every routed
// message is kept per recipient account and per counterpart (a room JID or a
// peer address), so a client that reconnects can page through its history.
type Archive struct {
	db  *sqlx.DB
	log *slog.Logger
}

// NewArchive opens the archive store.
func NewArchive(db *sqlx.DB, log *slog.Logger) *Archive {
	return &Archive{db: db, log: log}
}

// ArchivedMessage is one stored message.
type ArchivedMessage struct {
	ID          int64     `db:"id"`
	Account     string    `db:"account"`
	Counterpart string    `db:"counterpart"`
	Stanza      string    `db:"stanza"`
	UID         string    `db:"uid"`
	ReceivedAt  time.Time `db:"received_at"`
}

// Put stores one archived message for an account. The stanza is the wire XML of
// the message as routed, with the recipient's JID rewritten to the counterpart
// the archive is keyed by.
func (a *Archive) Put(ctx context.Context, account, counterpart, stanza string) error {
	_, err := a.db.ExecContext(ctx, `
		INSERT INTO xmpp_mam (account, counterpart, stanza, uid, received_at)
		VALUES ($1, $2, $3, $4, now())`,
		account, counterpart, stanza, newUID())
	if err != nil {
		return fmt.Errorf("xmpp: archiving the message: %w", err)
	}
	return nil
}

// after is non-nil only messages received at or after it are returned; when
// before is non-nil only messages received before it.
func (a *Archive) Query(ctx context.Context, account, counterpart string, after, before *time.Time, limit int) ([]ArchivedMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	sql := `
		SELECT id, account, counterpart, stanza, uid, received_at
		FROM xmpp_mam WHERE account = $1`
	args := []any{account}
	n := 2
	// An empty counterpart means the whole archive for the account; otherwise
	// only that conversation.
	if counterpart != "" {
		sql += fmt.Sprintf(" AND counterpart = $%d", n)
		args = append(args, counterpart)
		n++
	}
	if after != nil {
		sql += fmt.Sprintf(" AND received_at >= $%d", n)
		args = append(args, *after)
		n++
	}
	if before != nil {
		sql += fmt.Sprintf(" AND received_at < $%d", n)
		args = append(args, *before)
		n++
	}
	sql += fmt.Sprintf(" ORDER BY received_at, id LIMIT $%d", n)
	args = append(args, limit)
	rows, err := a.db.QueryxContext(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("xmpp: querying the archive: %w", err)
	}
	defer rows.Close()
	var out []ArchivedMessage
	for rows.Next() {
		var m ArchivedMessage
		if err := rows.StructScan(&m); err != nil {
			return nil, fmt.Errorf("xmpp: scanning an archived message: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// First/Last helpers for the MAM result set: the client pages with rsm, but
// this server answers with the whole bounded page it was given.
func (a *Archive) Count(ctx context.Context, account, counterpart string) (int, error) {
	var n int
	err := a.db.QueryRowxContext(ctx, `
		SELECT count(*) FROM xmpp_mam WHERE account = $1 AND counterpart = $2`, account, counterpart).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("xmpp: counting the archive: %w", err)
	}
	return n, nil
}
