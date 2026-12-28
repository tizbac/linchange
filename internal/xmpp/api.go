package xmpp

import "context"

// Domain is the deployment's XMPP domain.
func (s *Server) Domain() string { return s.opts.Domain }

// WebSocketPath is the HTTP path browser clients upgrade on.
func (s *Server) WebSocketPath() string { return s.opts.WebSocketPath }

// Rooms exposes the room store so the HTTP layer can list and manage rooms
// for the web client, which talks XMPP for messages but REST for management.
func (s *Server) Rooms() *RoomStore { return s.rooms }

// MintCredential issues a web credential for the address, for the embedded
// client to present at sign-in.
func (s *Server) MintCredential(ctx context.Context, address string) (string, error) {
	return s.webAuth.Mint(ctx, address)
}

// RevokeCredential drops every web credential of the address (sign-out).
func (s *Server) RevokeCredential(ctx context.Context, address string) error {
	return s.webAuth.Revoke(ctx, address)
}

// Archive exposes the message archive so the HTTP layer can page a client's
// history without an XMPP stream.
func (s *Server) Archive() *Archive { return s.archive }

// MintGuestCredential issues a guest credential for a meeting invitee without
// an account. It returns the JID's local part and the token; the caller makes
// the guest a member of the meeting's room.
func (s *Server) MintGuestCredential(ctx context.Context, meetingUID, displayName string) (guestJID, token string, err error) {
	return s.guestAuth.Mint(ctx, meetingUID, displayName)
}

// Authenticate checks a sign-in credential and returns the address behind it.
// The order is the product decision: a web credential the linchange UI minted,
// then an application password (external clients), then the account password
// itself.
func (s *Server) Authenticate(ctx context.Context, login, password string) (string, error) {
	return s.authenticate(ctx, login, password)
}
