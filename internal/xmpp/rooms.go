package xmpp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/jmoiron/sqlx"
)

// Room affiliations, as far as this server enforces them: an owner or admin
// manages the room's members, a member posts.
const (
	AffiliationOwner  = "owner"
	AffiliationAdmin  = "admin"
	AffiliationMember = "member"
	AffiliationNone   = "none"
)

// Room is a multi-user chat room.
type Room struct {
	ID         int64  `db:"id"`
	JID        string `db:"jid"`
	Domain     string `db:"domain"`
	Title      string `db:"title"`
	CreatedBy  string `db:"created_by"`
	OrgDefault bool   `db:"org_default"`
	CreatedAt  string `db:"created_at"`
}

// RoomStore keeps rooms and their memberships in the deployment database, so
// every linchange instance sees the same rooms.
type RoomStore struct {
	db     *sqlx.DB
	domain string
	log    *slog.Logger
}

// NewRoomStore opens the room store.
func NewRoomStore(db *sqlx.DB, domain string, log *slog.Logger) *RoomStore {
	return &RoomStore{db: db, domain: domain, log: log}
}

var roomSlug = regexp.MustCompile(`[^a-z0-9-]+`)

// RoomJID is the JID of a room local part under this server's conference domain.
func (s *RoomStore) RoomJID(local string) string {
	return local + "@" + s.conferenceDomain()
}

func (s *RoomStore) conferenceDomain() string { return "conference." + s.domain }

// EnsureOrgDefaultRoom makes sure the organization-wide room exists: the room
// every member of the domain can join without an invitation. It is created on
// first use so a deployment that never chats does not carry empty rooms.
func (s *RoomStore) EnsureOrgDefaultRoom(ctx context.Context, domain, createdBy string) (Room, error) {
	local := strings.SplitN(domain, ".", 2)[0]
	jid := s.RoomJID(local)
	var room Room
	err := s.db.QueryRowxContext(ctx, `
		SELECT id, jid, domain, title, created_by, org_default, created_at::text
		FROM xmpp_rooms WHERE jid = $1`, jid).StructScan(&room)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Room{}, fmt.Errorf("xmpp: loading the organization room: %w", err)
	}
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.db.ExecContext(ctx, `
			INSERT INTO xmpp_rooms (jid, domain, title, created_by, org_default)
			VALUES ($1, $2, $3, $4, true)
			ON CONFLICT (jid) DO NOTHING`, jid, domain, domain+" chat", createdBy)
		if err != nil {
			return Room{}, fmt.Errorf("xmpp: creating the organization room: %w", err)
		}
		err = s.db.QueryRowxContext(ctx, `
			SELECT id, jid, domain, title, created_by, org_default, created_at::text
			FROM xmpp_rooms WHERE jid = $1`, jid).StructScan(&room)
		if err != nil {
			return Room{}, fmt.Errorf("xmpp: loading the organization room: %w", err)
		}
	}
	// Every account that signs in belongs to the organization room: the room
	// is open to the domain to join, and the membership is what keeps a copy
	// of the room's messages in each account's archive.
	if err := s.AddMember(ctx, room.ID, createdBy, AffiliationMember); err != nil {
		return Room{}, fmt.Errorf("xmpp: adding the member to the organization room: %w", err)
	}
	return room, nil
}

// Create makes a room under the given organization. The creator becomes its
// owner. The local part is the slug of the title; a taken slug gets a numeric
// suffix so two rooms can share a name.
func (s *RoomStore) Create(ctx context.Context, domain, title, createdBy string) (Room, error) {
	slug := roomSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(title)), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "room"
	}
	for attempt := 0; attempt < 50; attempt++ {
		local := slug
		if attempt > 0 {
			local = fmt.Sprintf("%s-%d", slug, attempt+1)
		}
		jid := s.RoomJID(local)
		var existing int
		err := s.db.QueryRowxContext(ctx, `SELECT count(*) FROM xmpp_rooms WHERE jid = $1`, jid).Scan(&existing)
		if err != nil {
			return Room{}, fmt.Errorf("xmpp: checking room names: %w", err)
		}
		if existing > 0 {
			continue
		}
		tx, err := s.db.BeginTxx(ctx, nil)
		if err != nil {
			return Room{}, fmt.Errorf("xmpp: beginning the room transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, `
			INSERT INTO xmpp_rooms (jid, domain, title, created_by, org_default)
			VALUES ($1, $2, $3, $4, false)`, jid, domain, title, createdBy)
		if err != nil {
			if strings.Contains(err.Error(), "duplicate key") {
				continue
			}
			return Room{}, fmt.Errorf("xmpp: creating the room: %w", err)
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO xmpp_room_members (room_id, address, affiliation)
			SELECT id, $1, $2 FROM xmpp_rooms WHERE jid = $3`, createdBy, AffiliationOwner, jid)
		if err != nil {
			return Room{}, fmt.Errorf("xmpp: making the creator an owner: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return Room{}, fmt.Errorf("xmpp: committing the room: %w", err)
		}
		return s.GetByJID(ctx, jid)
	}
	return Room{}, errors.New("xmpp: no free room name")
}

// GetByJID loads one room.
func (s *RoomStore) GetByJID(ctx context.Context, jid string) (Room, error) {
	var room Room
	err := s.db.QueryRowxContext(ctx, `
		SELECT id, jid, domain, title, created_by, org_default, created_at::text
		FROM xmpp_rooms WHERE jid = $1`, jid).StructScan(&room)
	if errors.Is(err, sql.ErrNoRows) {
		return Room{}, sql.ErrNoRows
	}
	if err != nil {
		return Room{}, fmt.Errorf("xmpp: loading the room: %w", err)
	}
	return room, nil
}

// ListForAddress returns the rooms the address may see: the deployment's
// default room, which every member belongs to, and the rooms it is a member
// of.
func (s *RoomStore) ListForAddress(ctx context.Context, address string) ([]Room, error) {
	rows, err := s.db.QueryxContext(ctx, `
		SELECT r.id, r.jid, r.domain, r.title, r.created_by, r.org_default, r.created_at::text
		FROM xmpp_rooms r
		WHERE r.org_default
		   OR EXISTS (SELECT 1 FROM xmpp_room_members m WHERE m.room_id = r.id AND m.address = $1)
		ORDER BY r.title`, address)
	if err != nil {
		return nil, fmt.Errorf("xmpp: listing rooms: %w", err)
	}
	defer rows.Close()
	var rooms []Room
	for rows.Next() {
		var room Room
		if err := rows.StructScan(&room); err != nil {
			return nil, fmt.Errorf("xmpp: scanning a room: %w", err)
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

// Membership is one address's place in a room.
type Membership struct {
	Address     string `db:"address"`
	Affiliation string `db:"affiliation"`
}

// Membership loads one address's affiliation, or AffiliationNone.
func (s *RoomStore) Membership(ctx context.Context, roomID int64, address string) (string, error) {
	var affiliation string
	err := s.db.QueryRowxContext(ctx, `
		SELECT affiliation FROM xmpp_room_members WHERE room_id = $1 AND address = $2`, roomID, address).Scan(&affiliation)
	if errors.Is(err, sql.ErrNoRows) {
		return AffiliationNone, nil
	}
	if err != nil {
		return "", fmt.Errorf("xmpp: loading the membership: %w", err)
	}
	return affiliation, nil
}

// AddMember grants (or changes) an affiliation.
func (s *RoomStore) AddMember(ctx context.Context, roomID int64, address, affiliation string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO xmpp_room_members (room_id, address, affiliation)
		VALUES ($1, $2, $3)
		ON CONFLICT (room_id, address) DO UPDATE SET affiliation = EXCLUDED.affiliation`,
		roomID, address, affiliation)
	if err != nil {
		return fmt.Errorf("xmpp: changing the membership: %w", err)
	}
	return nil
}

// Members lists a room's memberships.
func (s *RoomStore) Members(ctx context.Context, roomID int64) ([]Membership, error) {
	rows, err := s.db.QueryxContext(ctx, `
		SELECT address, affiliation FROM xmpp_room_members WHERE room_id = $1 ORDER BY address`, roomID)
	if err != nil {
		return nil, fmt.Errorf("xmpp: listing the members: %w", err)
	}
	defer rows.Close()
	var out []Membership
	for rows.Next() {
		var m Membership
		if err := rows.StructScan(&m); err != nil {
			return nil, fmt.Errorf("xmpp: scanning a member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
