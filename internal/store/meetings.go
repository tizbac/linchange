package store

import (
	"context"
	"fmt"
	"time"
)

// Meeting is one row of the meetings table: a calendar event that also has a
// chat room and an invitation trail.
//
// The event itself - times, organiser, guest list with every answer - lives in
// events and attendees where every calendar client already reads it. This row
// adds only what a plain event does not carry, and joining to events is how a
// caller sees the whole meeting.
type Meeting struct {
	ID        int64  `db:"id"`
	UID       string `db:"uid"`
	EventID   int64  `db:"event_id"`
	Organizer string `db:"organizer"`
	// ChatConversation is the uid of the meeting's chat room in the local chat
	// store. It is empty when the room could not be opened, because a meeting
	// whose room failed is still a meeting.
	ChatConversation string `db:"chat_conversation"`
	// OneWay marks a webinar: only the presenter speaks until the presenter
	// grants somebody the floor.
	OneWay bool `db:"one_way"`
	// Host is the address of an explicitly named webinar host. Empty means the
	// organiser hosts, which is the default. The host may be a user of this
	// server or an external address; an explicitly named host is invited like
	// any guest, and the invitation token is the dedicated link that admits an
	// external host to the room.
	Host string `db:"host"`
	// ExpiresAt is when the join link and the room stop working.
	ExpiresAt time.Time `db:"expires_at"`
	CreatedAt time.Time `db:"created_at"`
}

// MeetingInvite is one guest's row in meeting_invites: the per-guest secret
// their RSVP link carries, and whether they are a user of this server (which is
// what decides whether they can open the meeting's chat room).
type MeetingInvite struct {
	MeetingID int64  `db:"meeting_id"`
	Address   string `db:"address"`
	IsLocal   bool   `db:"local"`
	RSVPToken string `db:"rsvp_token"`
}

// Local reports whether this guest has an account here.
//
// It is recorded when the invitation is made, when the address is checked
// against the users table, because that is the fact the meeting cares about and
// the users table may have changed by the time somebody asks.
func (i MeetingInvite) Local() bool { return i.IsLocal }

// Meetings reads and writes the meetings and meeting_invites tables.
type Meetings struct{}

// NewMeetings returns the repository. It is stateless, so this is free.
func NewMeetings() *Meetings { return &Meetings{} }

// Create writes a meeting and its invitation rows.
//
// Both halves belong to one caller-supplied querier, because a meeting whose
// event exists but whose RSVP tokens do not has invite links that cannot be
// answered by anybody - worse than having no meeting at all.
func (m *Meetings) Create(ctx context.Context, q Querier, meeting Meeting, invites []MeetingInvite) (Meeting, error) {
	err := q.QueryRowxContext(ctx, `
		INSERT INTO meetings (uid, event_id, organizer, chat_conversation, one_way, host, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, created_at, expires_at`,
		meeting.UID, meeting.EventID, meeting.Organizer, meeting.ChatConversation, meeting.OneWay, meeting.Host, meeting.ExpiresAt,
	).Scan(&meeting.ID, &meeting.CreatedAt, &meeting.ExpiresAt)
	if err != nil {
		return Meeting{}, fmt.Errorf("store: recording the meeting: %w", err)
	}
	for _, inv := range invites {
		if _, err := q.ExecContext(ctx, `
			INSERT INTO meeting_invites (meeting_id, address, local, rsvp_token)
			VALUES ($1, $2, $3, $4)`,
			meeting.ID, inv.Address, inv.IsLocal, inv.RSVPToken); err != nil {
			return Meeting{}, fmt.Errorf("store: recording an invitation: %w", err)
		}
	}
	return meeting, nil
}

// ActiveCountFor returns how many meetings an organiser has whose room has
// not expired. It is the same "non-expired" rule the meeting list uses, so a
// quota and the list cannot disagree about what counts.
func (m *Meetings) ActiveCountFor(ctx context.Context, q Querier, organizer string, now time.Time) (int, error) {
	var n int
	if err := q.GetContext(ctx, &n,
		`SELECT count(*) FROM meetings WHERE organizer = $1 AND expires_at > $2`, organizer, now); err != nil {
		return 0, fmt.Errorf("store: counting the organiser's meetings: %w", err)
	}
	return n, nil
}

// ByUID finds a meeting by the UID of its backing event.
func (m *Meetings) ByUID(ctx context.Context, q Querier, uid string) (Meeting, error) {
	var out Meeting
	err := q.GetContext(ctx, &out, `
		SELECT id, uid, event_id, organizer, chat_conversation, one_way, host, expires_at, created_at
		FROM meetings WHERE uid = $1`, uid)
	if IsNotFound(err) {
		return Meeting{}, ErrNotFound
	}
	if err != nil {
		return Meeting{}, fmt.Errorf("store: loading the meeting: %w", err)
	}
	return out, nil
}

// Invite returns one guest's invitation row.
func (m *Meetings) Invite(ctx context.Context, q Querier, meetingID int64, address string) (MeetingInvite, error) {
	var out MeetingInvite
	err := q.GetContext(ctx, &out, `
		SELECT meeting_id, address, local, rsvp_token
		FROM meeting_invites WHERE meeting_id = $1 AND address = $2`,
		meetingID, address)
	if IsNotFound(err) {
		return MeetingInvite{}, ErrNotFound
	}
	if err != nil {
		return MeetingInvite{}, fmt.Errorf("store: loading an invitation: %w", err)
	}
	return out, nil
}

// Invites returns every guest of a meeting, ordered by address.
//
// The order is fixed so that an invitation resend walks the list the same way
// twice, which is what makes comparing two runs meaningful.
func (m *Meetings) Invites(ctx context.Context, q Querier, meetingID int64) ([]MeetingInvite, error) {
	var out []MeetingInvite
	err := q.SelectContext(ctx, &out, `
		SELECT meeting_id, address, local, rsvp_token
		FROM meeting_invites WHERE meeting_id = $1
		ORDER BY address`, meetingID)
	if err != nil {
		return nil, fmt.Errorf("store: listing the invitations: %w", err)
	}
	return out, nil
}

// SetChatConversation records the local chat room a meeting's conversation
// lives in.
func (m *Meetings) SetChatConversation(ctx context.Context, q Querier, id int64, conversation string) error {
	if _, err := q.ExecContext(ctx,
		`UPDATE meetings SET chat_conversation = $2 WHERE id = $1`, id, conversation); err != nil {
		return fmt.Errorf("store: recording the meeting's chat room: %w", err)
	}
	return nil
}

// MeetingListRow is a meeting with the event fields a listing needs, so the
// web client draws one row without a second round trip per meeting.
type MeetingListRow struct {
	Meeting
	Summary   string    `db:"summary"`
	Location  string    `db:"location"`
	DTStart   time.Time `db:"dtstart"`
	DTEnd     time.Time `db:"dtend"`
	Timezone  string    `db:"timezone"`
	Status    string    `db:"status"`
	Cancelled bool      `db:"cancelled"`
	// AttendeeCount and AcceptedCount are computed here rather than in the
	// client because they are the two numbers that decide whether the row
	// reads as "waiting" or "answered".
	AttendeeCount int `db:"attendee_count"`
	AcceptedCount int `db:"accepted_count"`
	// MyPartStat is the caller's own answer, when the caller is on the guest
	// list. It is empty for a meeting the caller organises.
	MyPartStat string `db:"my_partstat"`
}

// ListFor returns one page of the meetings the address organises or is
// invited to, nearest first. Expired meetings are left out unless the caller
// asks for them: a link that no longer works is not something the list should
// fill with by default, but the organiser still needs a way to find one.
//
// Cancelled meetings are included: a meeting called off is something the
// people who were going to attend still need to see, not a row to hide.
func (m *Meetings) ListFor(ctx context.Context, q Querier, address string, includeExpired bool, limit, offset int) ([]MeetingListRow, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	var out []MeetingListRow
	err := q.SelectContext(ctx, &out, `
		SELECT m.id, m.uid, m.event_id, m.organizer, m.chat_conversation, m.one_way, m.host, m.expires_at, m.created_at,
		       e.summary, e.location, e.dtstart, e.dtend, e.timezone,
		       e.status, e.cancelled,
		       (SELECT count(*) FROM attendees a WHERE a.event_id = e.id)
		           AS attendee_count,
		       (SELECT count(*) FROM attendees a
		            WHERE a.event_id = e.id AND a.partstat = 'ACCEPTED')
		           AS accepted_count,
		       COALESCE((SELECT a.partstat FROM attendees a
		                  WHERE a.event_id = e.id AND a.address = $1), '')
		           AS my_partstat
		FROM meetings m
		JOIN events e ON e.id = m.event_id
		WHERE (m.organizer = $1
		   OR EXISTS (SELECT 1 FROM attendees a
		              WHERE a.event_id = e.id AND a.address = $1))
		  AND ($2 OR m.expires_at > now())
		ORDER BY e.dtstart ASC, e.id ASC
		LIMIT $3 OFFSET $4`, address, includeExpired, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("store: listing meetings: %w", err)
	}
	return out, nil
}

// CountFor returns how many meetings match ListFor's visibility rule, ignoring
// the page. The list page needs it for "1-20 of 34", and a query that counted
// only the current page would always say 20.
func (m *Meetings) CountFor(ctx context.Context, q Querier, address string, includeExpired bool) (int64, error) {
	var n int64
	err := q.GetContext(ctx, &n, `
		SELECT count(*)
		FROM meetings m
		JOIN events e ON e.id = m.event_id
		WHERE (m.organizer = $1
		   OR EXISTS (SELECT 1 FROM attendees a
		              WHERE a.event_id = e.id AND a.address = $1))
		  AND ($2 OR m.expires_at > now())`, address, includeExpired)
	if err != nil {
		return 0, fmt.Errorf("store: counting meetings: %w", err)
	}
	return n, nil
}
