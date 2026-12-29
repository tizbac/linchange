package httpapi

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/xmpp"
)

// mountXMPP mounts the HTTP half of the built-in XMPP server under /api/v1:
// the REST routes the web chat client manages rooms and credentials with, and
// the WebSocket upgrade browser clients connect on.
//
// The web UI never sees an application password: it signs in to XMPP with a
// short-lived credential the session mints here (POST /xmpp/credential) and
// the embedded client presents to the WebSocket endpoint. External clients
// (Conversations and friends) use the TCP listener with application passwords
// instead; this surface is for the signed-in browser only.
func (s *Server) mountXMPP(r chi.Router) {
	if s.xmpp == nil {
		return
	}
	r.Route("/xmpp", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Use(s.requirePasswordChanged)
			// What the embedded client needs to connect: the domain, the
			// socket path and the signer's own JID.
			r.Get("/config", s.handleXMPPConfig)
			// The web credential. Minted while the session lives, revoked on
			// sign-out; its digest is all that is stored.
			r.Post("/credential", s.handleXMPPCredentialMint)
			r.Delete("/credential", s.handleXMPPCredentialRevoke)
			// Rooms.
			r.Get("/rooms", s.handleXMPPRoomList)
			r.Post("/rooms", s.handleXMPPRoomCreate)
			r.Get("/rooms/{jid}/members", s.handleXMPPRoomMembers)
			r.Post("/rooms/{jid}/members", s.handleXMPPRoomAddMember)
			r.Post("/rooms/{jid}/join", s.handleXMPPRoomJoin)
		})
	})
}

// mountXMPPTransport mounts the non-REST paths: the WebSocket upgrade the
// browser clients connect on, and the attachment upload and file endpoints.
// They authenticate themselves (the socket with the web credential during
// SASL, the file endpoints with a bearer credential) because a browser cannot
// set an Authorization header on a WebSocket and an external client has no
// session at all.
func (s *Server) mountXMPPTransport(r chi.Router) {
	if s.xmpp == nil {
		return
	}
	path := s.xmpp.WebSocketPath()
	if path == "" {
		path = "/xmpp/websocket"
	}
	r.Handle(path, s.xmpp.Handler())
	// The attachment endpoints sit under /xmpp, not beneath the socket path:
	// the slot URLs the XMPP server hands out name /xmpp/upload and /xmpp/files,
	// and a browser fetching one — a plain link with no credential — has no
	// reason to know where the socket lives. The prefixes must stay in step with
	// the URLs answerUploadSlot builds.
	r.Handle("/xmpp/upload/*", s.xmpp.UploadHandler())
	r.Handle("/xmpp/files/*", s.xmpp.FileHandler())
}

func (s *Server) handleXMPPConfig(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]any{
		"domain":         s.xmpp.Domain(),
		"conference":     s.xmpp.ConferenceDomain(),
		"websocket_path": s.xmpp.WebSocketPath(),
		"jid":            Principal(r.Context()).Address,
	})
}

func (s *Server) handleXMPPCredentialMint(w http.ResponseWriter, r *http.Request) {
	token, err := s.xmpp.MintCredential(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.log.ErrorContext(r.Context(), "minting the xmpp web credential failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "the credential could not be issued")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) handleXMPPCredentialRevoke(w http.ResponseWriter, r *http.Request) {
	if err := s.xmpp.RevokeCredential(r.Context(), Principal(r.Context()).Address); err != nil {
		s.writeError(w, http.StatusInternalServerError, "the credential could not be revoked")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleXMPPRoomList(w http.ResponseWriter, r *http.Request) {
	rooms, err := s.xmpp.Rooms().ListForAddress(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "the rooms could not be listed")
		return
	}
	type roomView struct {
		JID        string `json:"jid"`
		Title      string `json:"title"`
		Domain     string `json:"domain"`
		OrgDefault bool   `json:"org_default"`
		CreatedBy  string `json:"created_by"`
	}
	out := make([]roomView, 0, len(rooms))
	for _, room := range rooms {
		out = append(out, roomView{room.JID, room.Title, room.Domain, room.OrgDefault, room.CreatedBy})
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"rooms": out})
}

func (s *Server) handleXMPPRoomCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "the room could not be parsed")
		return
	}
	address := Principal(r.Context()).Address
	domain := addressDomain(address)
	if domain == "" {
		s.writeError(w, http.StatusBadRequest, "your address has no organization")
		return
	}
	// Every member of the domain sees the organization-wide room; creating
	// one makes sure it exists before the new room is looked for.
	if _, err := s.xmpp.Rooms().EnsureOrgDefaultRoom(r.Context(), domain, address); err != nil {
		s.writeError(w, http.StatusInternalServerError, "the organization room could not be prepared")
		return
	}
	room, err := s.xmpp.Rooms().Create(r.Context(), domain, body.Title, address)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "the room could not be created")
		return
	}
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"jid":    room.JID,
		"title":  room.Title,
		"domain": room.Domain,
	})
}

func (s *Server) handleXMPPRoomMembers(w http.ResponseWriter, r *http.Request) {
	room, err := s.xmppRoomOrFail(w, r)
	if err != nil {
		return
	}
	members, err := s.xmpp.Rooms().Members(r.Context(), room.ID)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "the members could not be listed")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

func (s *Server) handleXMPPRoomAddMember(w http.ResponseWriter, r *http.Request) {
	room, err := s.xmppRoomOrFail(w, r)
	if err != nil {
		return
	}
	address := Principal(r.Context()).Address
	affiliation, err := s.xmpp.Rooms().Membership(r.Context(), room.ID, address)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "the membership could not be loaded")
		return
	}
	if affiliation != xmpp.AffiliationOwner && affiliation != xmpp.AffiliationAdmin {
		s.writeError(w, http.StatusForbidden, "only the room's owners and admins may add members")
		return
	}
	var body struct {
		Address     string `json:"address"`
		Affiliation string `json:"affiliation"`
	}
	if err := decodeJSON(w, r, &body); err != nil || body.Address == "" {
		s.writeError(w, http.StatusBadRequest, "the member could not be parsed")
		return
	}
	if body.Affiliation == "" {
		body.Affiliation = xmpp.AffiliationMember
	}
	if err := s.xmpp.Rooms().AddMember(r.Context(), room.ID, body.Address, body.Affiliation); err != nil {
		s.writeError(w, http.StatusInternalServerError, "the member could not be added")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleXMPPRoomJoin(w http.ResponseWriter, r *http.Request) {
	room, err := s.xmppRoomOrFail(w, r)
	if err != nil {
		return
	}
	address := Principal(r.Context()).Address
	// A room is an organization's space: anyone in the domain may join its
	// rooms, the organization-wide one included.
	if addressDomain(address) != strings.ToLower(room.Domain) {
		s.writeError(w, http.StatusForbidden, "this room belongs to another organization")
		return
	}
	if err := s.xmpp.Rooms().AddMember(r.Context(), room.ID, address, xmpp.AffiliationMember); err != nil {
		s.writeError(w, http.StatusInternalServerError, "you could not join the room")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) xmppRoomOrFail(w http.ResponseWriter, r *http.Request) (xmpp.Room, error) {
	jid := chi.URLParam(r, "jid")
	room, err := s.xmpp.Rooms().GetByJID(r.Context(), jid)
	if err != nil {
		s.writeError(w, http.StatusNotFound, "no such room")
		return xmpp.Room{}, err
	}
	return room, nil
}

func addressDomain(address string) string {
	at := strings.IndexByte(address, '@')
	if at < 0 {
		return ""
	}
	return strings.ToLower(address[at+1:])
}
