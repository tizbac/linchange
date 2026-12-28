package xmpp

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
)

// guestCredentialTTL is how long a guest credential stays usable. A meeting
// chat is short-lived by nature; the credential dies with it.
const guestCredentialTTL = 48 * time.Hour

// GuestCredentials mints the short-lived credentials meeting invitees without
// an account sign in to the meeting's room with. The invitation token is what
// authorises them; this table is the XMPP half of that authorship.
type GuestCredentials struct {
	db *sqlx.DB
}

// NewGuestCredentials opens the guest credential store.
func NewGuestCredentials(db *sqlx.DB) *GuestCredentials {
	return &GuestCredentials{db: db}
}

// Mint issues a credential for a guest of a meeting. The guest signs in with
// the returned JID and the token as the password.
func (g *GuestCredentials) Mint(ctx context.Context, meetingUID, displayName string) (guestJID, token string, err error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", fmt.Errorf("xmpp: minting a guest credential: %w", err)
	}
	token = hex.EncodeToString(raw[:])
	// The JID carries a short random part so two guests of the same meeting
	// (or of different meetings) never collide on the room's occupant list.
	var short [4]byte
	if _, err := rand.Read(short[:]); err != nil {
		return "", "", fmt.Errorf("xmpp: minting a guest credential: %w", err)
	}
	guestJID = "guest-" + hex.EncodeToString(short[:])
	_, err = g.db.ExecContext(ctx, `
		INSERT INTO xmpp_guest_credentials (token_hash, guest_jid, meeting_uid, display_name, expires_at)
		VALUES ($1, $2, $3, $4, now() + $5::interval)`,
		hashToken(token), guestJID, meetingUID, displayName,
		fmt.Sprintf("%d seconds", int(guestCredentialTTL.Seconds())))
	if err != nil {
		return "", "", fmt.Errorf("xmpp: storing the guest credential: %w", err)
	}
	return guestJID, token, nil
}

// Resolve maps a presented credential to the guest's JID and meeting, or false
// when it is not a live guest credential.
func (g *GuestCredentials) Resolve(ctx context.Context, token string) (guestJID, meetingUID string, ok bool, err error) {
	err = g.db.QueryRowContext(ctx, `
		SELECT guest_jid, meeting_uid FROM xmpp_guest_credentials
		WHERE token_hash = $1 AND expires_at > now()`, hashToken(token)).Scan(&guestJID, &meetingUID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("xmpp: resolving the guest credential: %w", err)
	}
	return guestJID, meetingUID, true, nil
}

// RevokeForMeeting drops every credential of a meeting (the meeting ended).
func (g *GuestCredentials) RevokeForMeeting(ctx context.Context, meetingUID string) error {
	_, err := g.db.ExecContext(ctx, `DELETE FROM xmpp_guest_credentials WHERE meeting_uid = $1`, meetingUID)
	return err
}