// Package notifications stores per-user application notifications: mail
// arrivals, poll invitations and anything else the header bell and the
// notifications page show.
package notifications

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/store"
)

type Notification struct {
	ID        int64      `json:"id" db:"id"`
	Kind      string     `json:"kind" db:"kind"`
	Title     string     `json:"title" db:"title"`
	Body      string     `json:"body" db:"body"`
	Link      string     `json:"link" db:"link"`
	Read      bool       `json:"read" db:"read"`
	ReadAt    *time.Time `json:"readAt,omitempty" db:"read_at"`
	CreatedAt time.Time  `json:"createdAt" db:"created_at"`
}

// Limits keep a burst of notifications from growing one account's inbox or
// rows without bound. Older notifications beyond MaxPerUser are pruned.
const (
	MaxPerUser    = 500
	MaxTitleChars = 200
	MaxBodyChars  = 1000
	MaxLinkChars  = 500
)

func truncate(value string, max int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}

type Service struct {
	db *sqlx.DB
}

func New(db *sqlx.DB) *Service { return &Service{db: db} }

// Create stores one notification for an account. Failures are returned so the
// caller can log them; callers on mail/poll side effects treat them as best
// effort.
func (s *Service) Create(ctx context.Context, owner, kind, title, body, link string) error {
	owner = strings.ToLower(strings.TrimSpace(owner))
	if owner == "" {
		return fmt.Errorf("notifications: an owner is required")
	}
	title = truncate(title, MaxTitleChars)
	if title == "" {
		title = "Notification"
	}
	kind = truncate(kind, 40)
	if kind == "" {
		kind = "general"
	}
	body = truncate(body, MaxBodyChars)
	link = truncate(link, MaxLinkChars)
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO notifications (owner, kind, title, body, link)
		VALUES ($1, $2, $3, $4, $5)`, owner, kind, title, body, link); err != nil {
		return fmt.Errorf("notifications: creating notification: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM notifications
		WHERE owner = $1 AND id IN (
			SELECT id FROM notifications WHERE owner = $1
			ORDER BY created_at DESC, id DESC OFFSET $2
		)`, owner, MaxPerUser); err != nil {
		return fmt.Errorf("notifications: pruning old notifications: %w", err)
	}
	return nil
}

func (s *Service) List(ctx context.Context, owner string, limit int) ([]Notification, int64, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := make([]Notification, 0)
	if err := s.db.SelectContext(ctx, &out, `
		SELECT id, kind, title, body, link, read_at IS NOT NULL AS read,
		       read_at, created_at
		FROM notifications
		WHERE owner = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2`, owner, limit); err != nil {
		return nil, 0, fmt.Errorf("notifications: listing: %w", err)
	}
	var unread int64
	if err := s.db.GetContext(ctx, &unread,
		`SELECT count(*) FROM notifications WHERE owner = $1 AND read_at IS NULL`, owner); err != nil {
		return nil, 0, fmt.Errorf("notifications: counting unread: %w", err)
	}
	return out, unread, nil
}

func (s *Service) UnreadCount(ctx context.Context, owner string) (int64, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	var n int64
	err := s.db.GetContext(ctx, &n,
		`SELECT count(*) FROM notifications WHERE owner = $1 AND read_at IS NULL`, owner)
	return n, err
}

func (s *Service) MarkRead(ctx context.Context, owner string, id int64) error {
	owner = strings.ToLower(strings.TrimSpace(owner))
	res, err := s.db.ExecContext(ctx, `
		UPDATE notifications SET read_at = COALESCE(read_at, now())
		WHERE id = $1 AND owner = $2`, id, owner)
	if err != nil {
		return fmt.Errorf("notifications: marking read: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *Service) MarkAllRead(ctx context.Context, owner string) error {
	owner = strings.ToLower(strings.TrimSpace(owner))
	_, err := s.db.ExecContext(ctx, `
		UPDATE notifications SET read_at = now()
		WHERE owner = $1 AND read_at IS NULL`, owner)
	return err
}

func (s *Service) Delete(ctx context.Context, owner string, id int64) error {
	owner = strings.ToLower(strings.TrimSpace(owner))
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM notifications WHERE id = $1 AND owner = $2`, id, owner)
	if err != nil {
		return fmt.Errorf("notifications: deleting: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}
