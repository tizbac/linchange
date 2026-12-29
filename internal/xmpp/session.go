package xmpp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"mellium.im/sasl"
	"mellium.im/xmlstream"
	"mellium.im/xmpp"
	"mellium.im/xmpp/jid"
	"mellium.im/xmpp/stanza"
	"mellium.im/xmpp/websocket"
)

// newUID is the archive entry id a client pages with.
func newUID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// client is one signed-in stream: a user address plus its resource, the rooms it
// has joined and the session it speaks over.
type client struct {
	srv      *Server
	session  *xmpp.Session
	addr     string
	resource string

	mu    sync.Mutex
	rooms map[string]string // room JID -> nick
}

func (c *client) inRoom(j string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.rooms[j]
	return ok
}

func (c *client) join(j, nick string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rooms == nil {
		c.rooms = map[string]string{}
	}
	c.rooms[j] = nick
}

func (c *client) leave(j string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.rooms, j)
}

func (c *client) nickIn(j string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.rooms[j]
	return n, ok
}

// register puts the stream in the local delivery registry.
func (s *Server) register(c *client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, ok := s.online[c.addr]
	if !ok {
		res = map[string]*client{}
		s.online[c.addr] = res
	}
	res[c.resource] = c
}

func (s *Server) unregister(c *client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if res, ok := s.online[c.addr]; ok {
		delete(res, c.resource)
		if len(res) == 0 {
			delete(s.online, c.addr)
		}
	}
	for roomJID, occupants := range s.roomsLive {
		for key, occupant := range occupants {
			if occupant == c {
				delete(occupants, key)
			}
		}
		_ = roomJID
	}
}

// localTargets returns the local streams of an address. The caller decides
// which of them to skip: a stanza must not bounce back to the stream that
// produced it, but every other stream of the address must receive it —
// whether or not it carries a resource. Two different people signing in
// without a resource share the empty one, so an exclusion by resource would
// silently drop the message; the sender is identified by its stream, not by
// the resource it happens to have.
func (s *Server) localTargets(addr string) []*client {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := s.online[addr]
	out := make([]*client, 0, len(res))
	for _, c := range res {
		out = append(out, c)
	}
	return out
}

// addOccupant records a stream in a room.
func (s *Server) addOccupant(roomJID string, c *client, nick string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	occ, ok := s.roomsLive[roomJID]
	if !ok {
		occ = map[string]*client{}
		s.roomsLive[roomJID] = occ
	}
	occ[c.addr+"@"+c.resource] = c
}

func (s *Server) removeOccupant(roomJID string, c *client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if occ, ok := s.roomsLive[roomJID]; ok {
		delete(occ, c.addr+"@"+c.resource)
	}
}

// roomOccupants returns the local streams in a room.
func (s *Server) roomOccupants(roomJID string) []*client {
	s.mu.Lock()
	defer s.mu.Unlock()
	occ := s.roomsLive[roomJID]
	out := make([]*client, 0, len(occ))
	for _, c := range occ {
		out = append(out, c)
	}
	return out
}

// serve runs one client-to-client stream: the connection is negotiated as an
// XMPP stream, the credential is checked during SASL, the resource is bound
// and the stanza loop starts. The framing argument selects the stream
// convention: a TCP connection speaks the classic <?xml?><stream:stream>
// header, a WebSocket connection speaks the <open/> framing its clients use.
func (s *Server) serve(ctx context.Context, rw io.ReadWriter, framing bool) {
	// The address the credential proved and the resource the binding assigned.
	// A client that follows the WebSocket framing convention sends no "from"
	// in its stream header, so what names the stream is the authenticated
	// address, not anything the client declared.
	var authed string
	var boundResource string
	permissions := func(n *sasl.Negotiator) bool {
		user, password, _ := n.Credentials()
		address, err := s.authenticate(ctx, string(user), string(password))
		if err != nil {
			if !errors.Is(err, errAuthFailed) {
				s.log.Error("xmpp: credential check failed", "error", err)
			}
			return false
		}
		authed = address
		return true
	}
	// The bound JID: always the address the credential proved — the address a
	// stream header declares is a claim, and the credential is the proof —
	// with the resource the client asked for, or a generated one when it
	// asked for none.
	bind := xmpp.BindCustom(func(_ jid.JID, resource string) (jid.JID, error) {
		j, err := jid.Parse(authed)
		if err != nil {
			return jid.JID{}, fmt.Errorf("xmpp: the authenticated address is unusable: %w", err)
		}
		base := j.Bare()
		if resource == "" {
			resource = randomResource()
		}
		boundResource = resource
		bound, err := base.WithResource(resource)
		if err != nil {
			return jid.JID{}, err
		}
		return bound, nil
	})
	// A TCP connection on a certified listener starts plaintext and upgrades on
	// STARTTLS: that is what the client port is standardised to, and what every
	// real client (Conversations included) negotiates before it will send a
	// credential. The session is therefore not Secure yet, and the feature list
	// leads with the upgrade; SASL and bind appear on the reopened stream. The
	// WebSocket path is already secure (TLS terminates at the HTTP layer) and a
	// certificate-less TCP listener stays a private-network convenience: both
	// keep the Secure bit so SASL and bind advertise at once — without it a
	// client is offered no way to authenticate.
	state := xmpp.Secure
	streamCfg := xmpp.StreamConfig{
		Features: []xmpp.StreamFeature{
			xmpp.SASLServer(permissions, sasl.Plain),
			bind,
		},
	}
	if !framing && s.tlsConfig != nil {
		state = 0
		streamCfg.Features = append(
			[]xmpp.StreamFeature{xmpp.StartTLS(s.tlsConfig.Clone())},
			streamCfg.Features...)
	}
	cfg := func(*xmpp.Session, *xmpp.StreamConfig) xmpp.StreamConfig {
		return streamCfg
	}
	negotiate := xmpp.NewNegotiator(cfg)
	if framing {
		// The WebSocket negotiator switches the session to the <open/> framing
		// convention the browser clients speak; the same features and the same
		// negotiation run underneath it.
		negotiate = websocket.Negotiator(cfg)
	}
	session, err := xmpp.ReceiveSession(ctx, rw, state, negotiate)
	if err != nil {
		if !errors.Is(err, errAuthFailed) {
			s.log.Debug("xmpp: stream closed", "error", err)
		}
		return
	}
	c := &client{
		srv:      s,
		session:  session,
		addr:     authed,
		resource: boundResource,
	}
	s.register(c)
	defer s.unregister(c)
	s.log.Debug("xmpp: session bound", "address", c.addr, "resource", c.resource)
	// The deployment's default room exists for every signed-in member, so
	// chat works the moment someone signs in: no invitation, no discovery,
	// just the room everyone belongs to. It is keyed by the deployment's own
	// XMPP domain, so it is the same room for every account here whatever
	// their mail domain is. Guests of a meeting are not members of the
	// deployment and get no such room.
	if !strings.HasPrefix(c.addr, "guest-") {
		if _, err := s.rooms.EnsureOrgDefaultRoom(ctx, s.opts.Domain, c.addr); err != nil {
			s.log.Warn("xmpp: preparing the organization room failed", "address", c.addr, "error", err)
		}
	}
	if err := session.Serve(c); err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
		s.log.Debug("xmpp: session ended", "error", err)
	}
}

// randomResource is the resource a binding assigns when the client asked for
// none: an opaque token, the shape a generated resource has.
func randomResource() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand does not fail on a healthy system; a constant is a
		// degenerate resource, not a dropped stream.
		return "0000000000000000"
	}
	return hex.EncodeToString(buf[:])
}

// HandleXMPP routes one incoming stanza.
//
// The session hands the handler a token reader positioned inside the element
// (after its start element) and an encoder that writes back on the same stream.
// The whole element is captured as wire XML first - it is what gets archived,
// forwarded and broadcast - and the typed views the routing decisions need are
// decoded from that capture, so nothing an extension carries is lost.
func (c *client) HandleXMPP(t xmlstream.TokenReadEncoder, start *xml.StartElement) error {
	c.srv.log.Debug("xmpp: stanza received", "address", c.addr, "element", start.Name.Local, "to", attrOf(start, "to"), "type", attrOf(start, "type"))
	raw, err := captureElement(t, *start)
	if err != nil {
		return err
	}
	ctx := context.Background()
	switch start.Name.Local {
	case "message":
		var m messageView
		if err := xml.Unmarshal([]byte(raw), &m); err != nil {
			return err
		}
		if m.Type == stanza.GroupChatMessage {
			return c.routeGroupChat(ctx, raw, m)
		}
		return c.routeChat(ctx, raw, m)
	case "presence":
		var p presenceView
		if err := xml.Unmarshal([]byte(raw), &p); err != nil {
			return err
		}
		return c.handlePresence(ctx, p, t)
	case "iq":
		var iq iqView
		if err := xml.Unmarshal([]byte(raw), &iq); err != nil {
			return err
		}
		return c.handleIQ(ctx, t, iq)
	default:
		return nil
	}
}

// messageView is the routing view of a <message>: the attributes plus the
// children this server looks at. The capture keeps everything else.
type messageView struct {
	stanza.Message
	Body    string `xml:"body"`
	Subject string `xml:"subject"`
	Thread  string `xml:"thread"`
	// The XEP-0085 chat state elements: a message carrying one of these and
	// no content is an ephemeral hint about the sender — a typing indicator,
	// not a message to archive or replay.
	Composing *chatStateEl `xml:"http://jabber.org/protocol/chatstates composing"`
	Paused    *chatStateEl `xml:"http://jabber.org/protocol/chatstates paused"`
	Active    *chatStateEl `xml:"http://jabber.org/protocol/chatstates active"`
	Gone      *chatStateEl `xml:"http://jabber.org/protocol/chatstates gone"`
	Inactive  *chatStateEl `xml:"http://jabber.org/protocol/chatstates inactive"`
}

// chatStateEl is one XEP-0085 chat state element: its presence is the signal,
// it carries no content.
type chatStateEl struct{}

// isChatState says whether the message is a chat state notification: one of
// the XEP-0085 states and no content of its own. A message that carries both
// content and a state is a message; the state rides along with it.
func (m messageView) isChatState() bool {
	if m.Body != "" || m.Subject != "" {
		return false
	}
	return m.Composing != nil || m.Paused != nil || m.Active != nil || m.Gone != nil || m.Inactive != nil
}

// presenceView is the routing view of a <presence>, including the nick child
// the base stanza does not carry.
type presenceView struct {
	stanza.Presence
	Nick string `xml:"nick"`
}

// iqView is the routing view of an <iq>. The query and request children keep
// their namespaces through their XMLName, which is what decides which answer
// the server gives; the request also carries the XEP-0363 slot's description.
type iqView struct {
	stanza.IQ
	Query   queryEl   `xml:"query"`
	Request requestEl `xml:"request"`
}

// queryEl captures the payload's name, the query's handle, and — when the
// payload is a XEP-0004 data form — the fields it submitted. The queryid is
// what the client matches the pushed result set against; the fields are how
// an XEP-0313 query names the conversation it wants.
type queryEl struct {
	XMLName xml.Name
	QueryID string   `xml:"queryid,attr"`
	X       dataForm `xml:"x"`
}

// dataForm is a XEP-0004 data form: the fields a MAM query submits with it.
type dataForm struct {
	Type   string      `xml:"type,attr"`
	Fields []formField `xml:"field"`
}

// formField is one data-form field: its variable name and its values.
type formField struct {
	Var    string   `xml:"var,attr"`
	Values []string `xml:"value"`
}

// requestEl is an XEP-0363 slot request: the file it describes.
type requestEl struct {
	XMLName     xml.Name
	Filename    string `xml:"filename,attr"`
	Size        string `xml:"size,attr"`
	ContentType string `xml:"content-type,attr"`
}

// routeChat delivers a one-to-one message: archive for the sender, deliver to
// the recipient's local streams and publish it on the cluster bus so the other
// instances deliver it too.
func (c *client) routeChat(ctx context.Context, raw string, m messageView) error {
	to := m.To.String()
	if to == "" {
		return nil
	}
	target := bare(to)
	if m.isChatState() {
		// XEP-0085: a chat state is ephemeral. It is forwarded as it arrived
		// and never archived — the history is for messages, not for typing
		// hints that mean nothing once delivered.
		for _, dest := range c.srv.localTargets(target) {
			if dest == c {
				continue
			}
			c.sendTo(dest.session, raw)
		}
		c.srv.publishMessage(ctx, MessageEvent{
			From:   c.addr,
			To:     []string{target},
			Stanza: raw,
			Sender: c.addr,
			Except: c.resource,
		})
		return nil
	}
	// Both parties keep the message in their archive: the sender's copy of
	// what they sent, the recipient's copy of what they received, so the
	// history is complete for whoever looks (XEP-0313).
	_ = c.srv.archive.Put(ctx, c.addr, target, raw)
	_ = c.srv.archive.Put(ctx, target, c.addr, raw)
	for _, dest := range c.srv.localTargets(target) {
		if dest == c {
			// The sender's own stream already has the message; sending it
			// back would bounce.
			continue
		}
		c.sendTo(dest.session, raw)
	}
	c.srv.publishMessage(ctx, MessageEvent{
		From:   c.addr,
		To:     []string{target},
		Stanza: raw,
		Sender: c.addr,
		Except: c.resource,
	})
	return nil
}

// routeGroupChat broadcasts a room message to its occupants and keeps a copy in
// every member's archive, online or not.
func (c *client) routeGroupChat(ctx context.Context, raw string, m messageView) error {
	roomJID := m.To.String()
	if roomJID == "" {
		return nil
	}
	room, err := c.srv.rooms.GetByJID(ctx, roomJID)
	if err != nil {
		return nil
	}
	nick, ok := c.nickIn(roomJID)
	if !ok {
		return nil
	}
	if m.isChatState() {
		// XEP-0085: a chat state is ephemeral. It is forwarded from the room
		// and the sender's nick — that is what lets the occupants' clients
		// render the hint against the right occupant — and never archived.
		routed := groupMessage{
			XMLName:   xml.Name{Local: "message", Space: "jabber:client"},
			Type:      stanza.GroupChatMessage,
			From:      jidOf(room.JID + "/" + nick),
			Composing: m.Composing,
			Paused:    m.Paused,
			Active:    m.Active,
			Gone:      m.Gone,
			Inactive:  m.Inactive,
		}
		out, err := xml.Marshal(routed)
		if err != nil {
			return err
		}
		stanzaXML := string(out)
		for _, occupant := range c.srv.roomOccupants(roomJID) {
			if occupant == c {
				continue
			}
			c.sendTo(occupant.session, stanzaXML)
		}
		c.srv.publishMessage(ctx, MessageEvent{
			From:   c.addr,
			Room:   roomJID,
			Stanza: stanzaXML,
			Sender: c.addr,
			Except: c.resource,
		})
		return nil
	}
	// The routed form: from the room and the sender's nick, to no one in
	// particular, groupchat type. The message carries an XEP-0359 stanza id —
	// the sender's own when it has one, a fresh one otherwise — so every copy
	// of the message shares one identity: a client that sees the same message
	// twice, once live and once out of the archive, recognises the duplicate
	// instead of rendering it twice.
	id := strings.TrimSpace(m.ID)
	if id == "" {
		id = newUID()
	}
	routed := groupMessage{
		XMLName: xml.Name{Local: "message", Space: "jabber:client"},
		ID:      id,
		Type:    stanza.GroupChatMessage,
		From:    jidOf(room.JID + "/" + nick),
		Body:    m.Body,
		Subject: m.Subject,
		Thread:  m.Thread,
	}
	stanzaXML, err := xml.Marshal(routed)
	if err != nil {
		return err
	}
	out := string(stanzaXML)
	members, err := c.srv.rooms.Members(ctx, room.ID)
	if err != nil {
		return err
	}
	for _, member := range members {
		_ = c.srv.archive.Put(ctx, member.Address, roomJID, out)
	}
	for _, occupant := range c.srv.roomOccupants(roomJID) {
		if occupant == c {
			continue
		}
		c.sendTo(occupant.session, out)
	}
	c.srv.publishMessage(ctx, MessageEvent{
		From:   c.addr,
		Room:   roomJID,
		Stanza: out,
		Sender: c.addr,
		Except: c.resource,
	})
	return nil
}

// groupMessage is the wire form of a routed room message: from the room and
// the sender's nick, in the client namespace. The element name carries no tag
// on purpose — encoding/xml drops the namespace of an XMLName field whose tag
// names it, so the name and namespace are set in the literal instead.
type groupMessage struct {
	XMLName   xml.Name
	ID        string             `xml:"id,attr,omitempty"`
	Type      stanza.MessageType `xml:"type,attr"`
	From      jid.JID            `xml:"from,attr"`
	Body      string             `xml:"body,omitempty"`
	Subject   string             `xml:"subject,omitempty"`
	Thread    string             `xml:"thread,omitempty"`
	Composing *chatStateEl       `xml:"http://jabber.org/protocol/chatstates composing,omitempty"`
	Paused    *chatStateEl       `xml:"http://jabber.org/protocol/chatstates paused,omitempty"`
	Active    *chatStateEl       `xml:"http://jabber.org/protocol/chatstates active,omitempty"`
	Gone      *chatStateEl       `xml:"http://jabber.org/protocol/chatstates gone,omitempty"`
	Inactive  *chatStateEl       `xml:"http://jabber.org/protocol/chatstates inactive,omitempty"`
}

func (c *client) handlePresence(ctx context.Context, p presenceView, t xmlstream.TokenReadEncoder) error {
	to := p.To.String()
	if to == "" {
		return nil
	}
	room, err := c.srv.rooms.GetByJID(ctx, bare(to))
	if err == nil {
		return c.handleRoomPresence(ctx, p, room, t)
	}
	if p.Type == stanza.ProbePresence {
		target := bare(to)
		if target == c.addr {
			return nil
		}
		for _, dest := range c.srv.localTargets(target) {
			c.sendTo(dest.session, marshalStanza(stanza.Presence{
				Type: stanza.AvailablePresence,
				From: jidOf(c.addr + "/" + c.resource),
			}))
		}
	}
	return nil
}

func (c *client) handleRoomPresence(ctx context.Context, p presenceView, room Room, t xmlstream.TokenReadEncoder) error {
	if p.Type == stanza.UnavailablePresence {
		nick := c.nickOf(room.JID)
		c.leave(room.JID)
		c.srv.removeOccupant(room.JID, c)
		out := marshalStanza(stanza.Presence{
			Type: stanza.UnavailablePresence,
			From: jidOf(room.JID + "/" + nick),
		})
		for _, occupant := range c.srv.roomOccupants(room.JID) {
			if occupant != c {
				c.sendTo(occupant.session, out)
			}
		}
		return nil
	}
	// The nick the client asked for lives in the join presence's "to" address
	// (room@conference.example.org/nick), not in an element.
	nick := p.To.Resourcepart()
	if nick == "" {
		nick = strings.SplitN(c.addr, "@", 2)[0]
	}
	// The organization-wide room is open to the domain; every other room is
	// members-only, so a stranger who guesses its JID cannot walk in. Meeting
	// rooms and guest credentials make their members here before they join.
	aff := AffiliationNone
	if !room.OrgDefault {
		a, err := c.srv.rooms.Membership(ctx, room.ID, c.addr)
		if err != nil || a == AffiliationNone {
			// XEP-0045 §7.5: a members-only room refuses a stranger with a
			// forbidden error, so the client can tell the user why.
			c.writeSelf(t, `<presence from='`+xmlEscape(room.JID+"/"+nick)+`' type='error'>`+
				`<error type='auth'><forbidden xmlns='urn:ietf:params:xml:ns:xmpp-stanzas'/>`+
				`<text xmlns='urn:ietf:params:xml:ns:xmpp-stanzas'>This room is members-only</text>`+
				`</error></presence>`)
			return nil
		}
		aff = a
	}
	c.join(room.JID, nick)
	c.srv.addOccupant(room.JID, c, nick)
	// XEP-0045 §7.2: the joiner's own presence carries its item and status
	// code 110 — that code is what tells the client the presence is its own
	// and the room is entered. The joiner's presence towards the room carries
	// the same item without the code.
	item := `<item affiliation='` + aff + `' role='participant'/>`
	self := `<presence from='` + xmlEscape(room.JID+"/"+nick) + `' type='available'>` +
		`<x xmlns='http://jabber.org/protocol/muc#user'>` + item +
		`<status code='110'/></x></presence>`
	joiner := `<presence from='` + xmlEscape(room.JID+"/"+nick) + `' type='available'>` +
		`<x xmlns='http://jabber.org/protocol/muc#user'>` + item + `</x></presence>`
	// The joiner learns about the room and its occupants; the occupants learn
	// about the joiner.
	c.writeSelf(t, self)
	for _, occupant := range c.srv.roomOccupants(room.JID) {
		if occupant == c {
			continue
		}
		on, ok := occupant.nickIn(room.JID)
		if !ok {
			continue
		}
		c.writeSelf(t, `<presence from='`+xmlEscape(room.JID+"/"+on)+`' type='available'/>`)
		c.sendTo(occupant.session, joiner)
	}
	return nil
}

// writeSelf writes one stanza back on the caller's own stream: the session
// holds its output lock while the handler runs, so only the token stream the
// handler was given may write here.
func (c *client) writeSelf(t xmlstream.TokenReadEncoder, stanzaXML string) {
	_ = feedTokens(t, stanzaXML)
}

func (c *client) nickOf(roomJID string) string {
	n, _ := c.nickIn(roomJID)
	return n
}

func (c *client) handleIQ(ctx context.Context, t xmlstream.TokenReadEncoder, iq iqView) error {
	// The payload element decides the answer; its namespace is what the client
	// asked for. An XEP-0313 query is submitted as a "set" — its data form is
	// the query — while discovery and upload-slot requests arrive as "get".
	switch {
	case iq.Query.XMLName.Space == "urn:xmpp:mam:2":
		return c.answerMAM(ctx, t, iq)
	case iq.Type == stanza.GetIQ && iq.Query.XMLName.Space == "http://jabber.org/protocol/disco#info":
		return answerDisco(t, iq)
	case iq.Type == stanza.GetIQ && iq.Request.XMLName.Space == "urn:xmpp:http:upload:0":
		return c.answerUploadSlot(ctx, t, iq)
	}
	return nil
}

// embeddedStanza returns an archived stanza ready to sit inside a forwarded
// envelope: with the client namespace declared, the forwarded message is a
// jabber:client message and not an element of the forwarding protocol — a
// stanza archived before namespaces were declared would otherwise inherit
// the envelope's.
func embeddedStanza(stanza string) string {
	const open = "<message"
	if !strings.HasPrefix(stanza, open) {
		return stanza
	}
	end := strings.Index(stanza, ">")
	if end < 0 || strings.Contains(stanza[:end], "xmlns") {
		return stanza
	}
	return stanza[:len(open)] + ` xmlns='jabber:client'` + stanza[len(open):]
}

// answerMAM replies to an XEP-0313 query. The archived messages go back as
// pushed <message> stanzas carrying a <result> element — the shape clients
// collect while the query is in flight — and the IQ result closes the set with
// its <fin>. A groupchat query names the room by the IQ's "to" rather than a
// "with" field, and the pushed messages carry the room as their from: that is
// what tells the client the history is the room's and not a stray message.
func (c *client) answerMAM(ctx context.Context, t xmlstream.TokenReadEncoder, iq iqView) error {
	with := ""
	for _, f := range iq.Query.X.Fields {
		if f.Var == "with" && len(f.Values) > 0 {
			with = f.Values[0]
		}
	}
	// The conversation the archive is asked for: the data form's "with", or —
	// for a groupchat query, which carries no "with" — the room the query is
	// addressed to. Without either, the whole archive for the account comes
	// back.
	counterpart := with
	if counterpart == "" {
		counterpart = bare(iq.To.String())
	}
	messages, err := c.srv.archive.Query(ctx, c.addr, counterpart, nil, nil, 50)
	if err != nil {
		return err
	}
	// The pushed form is anonymous for a one-to-one history — the client reads
	// that as its own account's archive — and carries the room for a groupchat
	// history, which is what the client checks the messages against.
	outerFrom := ""
	if _, err := c.srv.rooms.GetByJID(ctx, counterpart); err == nil {
		outerFrom = counterpart
	}
	for _, m := range messages {
		var b strings.Builder
		b.WriteString(`<message`)
		if outerFrom != "" {
			b.WriteString(` from='`)
			b.WriteString(xmlEscape(outerFrom))
			b.WriteString(`'`)
		}
		b.WriteString(`><result xmlns='urn:xmpp:mam:2' queryid='`)
		b.WriteString(xmlEscape(iq.Query.QueryID))
		b.WriteString(`' id='`)
		b.WriteString(xmlEscape(m.UID))
		b.WriteString(`'><forwarded xmlns='urn:xmpp:forward:0'>`)
		b.WriteString(`<delay xmlns='urn:xmpp:delay' stamp='`)
		b.WriteString(m.ReceivedAt.UTC().Format(time.RFC3339))
		b.WriteString(`'/>`)
		// The archived stanza is already wire XML; feeding it through keeps
		// the history byte-identical to what was routed, with the client
		// namespace declared so it survives the forwarded envelope.
		b.WriteString(embeddedStanza(m.Stanza))
		b.WriteString(`</forwarded></result></message>`)
		if err := feedTokens(t, b.String()); err != nil {
			return err
		}
	}
	return feedTokens(t, `<iq type='result' id='`+xmlEscape(iq.ID)+`'><fin xmlns='urn:xmpp:mam:2'/></iq>`)
}

// feedTokens writes a wire-XML document back through the handler's stream.
func feedTokens(t xmlstream.TokenReadEncoder, doc string) error {
	d := xml.NewDecoder(strings.NewReader(doc))
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := t.EncodeToken(tok); err != nil {
			return err
		}
	}
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func answerDisco(t xmlstream.TokenReadEncoder, iq iqView) error {
	// The upload service is advertised with its data form (XEP-0363 §3), so a
	// client that asks "who takes uploads" finds the server and its ceiling.
	// The form carries the jabber:x:data namespace of its own: inside a
	// disco#info query an undeclared <x> would inherit the query's namespace,
	// and a client looking for a data form would not see it. The size field is
	// named "max-file-size" exactly, as the XEP requires.
	doc := `<iq type='result' id='` + xmlEscape(iq.ID) + `'><query xmlns='http://jabber.org/protocol/disco#info'>` +
		`<identity category='server' type='im' name='linchange'/>` +
		`<feature var='urn:xmpp:mam:2'/>` +
		`<feature var='http://jabber.org/protocol/disco#info'/>` +
		`<feature var='urn:xmpp:http:upload:0'/>` +
		`<x type='result' xmlns='jabber:x:data'>` +
		`<field var='FORM_TYPE' type='hidden'><value>urn:xmpp:http:upload:0</value></field>` +
		`<field var='max-file-size'><value>` + fmt.Sprintf("%d", maxUploadBytes) + `</value></field>` +
		`</x>` +
		`</query></iq>`
	return feedTokens(t, doc)
}

// answerUploadSlot grants one XEP-0363 slot: the token in the put URL is the
// credential for the single upload it names, and the get URL is where the
// uploaded file will live. The bytes become an item of the unified blob store.
func (c *client) answerUploadSlot(ctx context.Context, t xmlstream.TokenReadEncoder, iq iqView) error {
	base := strings.TrimSuffix(c.srv.opts.PublicURL, "/")
	token, err := c.srv.newUploadToken(c.addr, "", iq.Request.Filename, iq.Request.ContentType, 0)
	if err != nil {
		return err
	}
	doc := `<iq type='result' id='` + xmlEscape(iq.ID) + `'>` +
		`<slot xmlns='urn:xmpp:http:upload:0'>` +
		`<get url='` + xmlEscape(base+"/xmpp/files/"+token) + `'/>` +
		`<put url='` + xmlEscape(base+"/xmpp/upload/"+token) + `' max-file-size='` + fmt.Sprintf("%d", maxUploadBytes) + `'/>` +
		`</slot></iq>`
	return feedTokens(t, doc)
}

// captureElement copies the element whose start element has already been
// consumed into wire XML: the start element with its attributes, every child
// token up to the matching end element, and the end element. This is the form
// that is archived, forwarded and broadcast, so an extension a client sent
// survives the round trip untouched.
func captureElement(t xml.TokenReader, start xml.StartElement) (string, error) {
	var b strings.Builder
	b.WriteString("<")
	b.WriteString(start.Name.Local)
	for _, attr := range start.Attr {
		b.WriteString(" ")
		if attr.Name.Space != "" {
			b.WriteString(attr.Name.Space)
			b.WriteString(":")
		}
		b.WriteString(attr.Name.Local)
		b.WriteString(`="`)
		b.WriteString(xmlEscape(attr.Value))
		b.WriteString(`"`)
	}
	b.WriteString(">")
	// Tokens are read straight from t. The session decoder that produced the
	// start element has already balanced it on its own stack, and a second
	// decoder over the same stream — however it is made — keeps a stack of its
	// own and rejects the end element it never saw pushed. Reading the tokens
	// directly is the only way to capture an element the stream is inside of.
	//
	// The children go through one encoder, not a fresh one per token: an
	// encoder tracks the elements it has opened, and a new one would reject
	// the end tag of a child it never saw the start of.
	var children strings.Builder
	enc := xml.NewEncoder(&children)
	for {
		tok, err := t.Token()
		if err == io.EOF {
			return "", errors.New("xmpp: the stanza was truncated")
		}
		if err != nil {
			return "", err
		}
		if ee, ok := tok.(xml.EndElement); ok && ee.Name == start.Name {
			break
		}
		if err := enc.EncodeToken(tok); err != nil {
			return "", err
		}
	}
	if err := enc.Flush(); err != nil {
		return "", err
	}
	b.WriteString(children.String())
	b.WriteString("</")
	b.WriteString(start.Name.Local)
	b.WriteString(">")
	return b.String(), nil
}

// sendTo writes one marshalled stanza to another stream. The session serialises
// its output, so pushes from any goroutine are safe as long as they do not
// happen inside the target stream's own handler.
func (c *client) sendTo(session *xmpp.Session, stanzaXML string) {
	r := xml.NewDecoder(strings.NewReader(stanzaXML))
	_ = session.Send(context.Background(), tokenReader{r: r})
}

// tokenReader adapts an xml.Decoder to the token reader the session sends from.
type tokenReader struct{ r *xml.Decoder }

func (a tokenReader) Token() (xml.Token, error) { return a.r.Token() }

// bare returns the bare JID: the address with any resource removed. The bare
// form is what the online directory and the room store are keyed by, so a
// stanza addressed to a full JID has to be reduced to it before either is
// looked up.
func bare(j string) string {
	if slash := strings.IndexByte(j, '/'); slash > 0 {
		return j[:slash]
	}
	return j
}

// attrOf reads one attribute off a start element, for diagnostics.
func attrOf(start *xml.StartElement, name string) string {
	for _, attr := range start.Attr {
		if attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func marshalStanza(v any) string {
	b, err := xml.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func jidOf(s string) jid.JID {
	j, err := jid.Parse(s)
	if err != nil {
		return jid.JID{}
	}
	return j
}
