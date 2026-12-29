// Package xmpp is linchange's built-in XMPP server: the chat backbone the web
// chat client, the meetings rooms and external XMPP clients (Conversations on
// Android and friends) all speak to.
//
// It is embedded in the linchange server process and shares the deployment's
// database. Users sign in with the JID of their mail address; the credential is
// checked in this order: a short-lived web session credential the linchange web
// UI minted for the embedded client, an application password (the same lcapp_
// tokens mail and calendar use, which is what external clients hold), or the
// account password itself (refused where the deployment refuses it, through
// mailauth). Rooms are multi-user chats stored in the database; every message
// that is routed is archived for its recipients (XEP-0313 message archive
// management) and published on the cluster event framework, so several
// linchange instances sharing one database deliver each other's messages.
//
// The server speaks client-to-client on a TCP listener (STARTTLS when a
// certificate is configured) and on a WebSocket upgrade for browser clients.
package xmpp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/cluster"
)

// Options configures the server.
type Options struct {
	// DB is the deployment database; rooms, affiliations and the message
	// archive live in it.
	DB *sqlx.DB
	// Log receives the server's diagnostics.
	Log *slog.Logger
	// Domain is the XMPP domain of this deployment. Rooms live under
	// conference.<Domain>; user JIDs are their mail addresses and need not
	// match it.
	Domain string
	// Verifier checks account passwords and application passwords.
	Verifier *mailauth.Verifier
	// Blobs is the unified blob store attachments become items of.
	Blobs *blobstore.Store
	// Cluster is the inter-instance sync framework. A message routed by this
	// instance is published on it so the other members deliver it to the
	// streams they hold; nil keeps the server to one instance.
	Cluster *cluster.Bus
	// Listen is the TCP address for client-to-client connections, for
	// external XMPP clients. Empty disables the TCP listener; the WebSocket
	// endpoint serves browser clients either way.
	Listen string
	// PublicURL is the base URL clients reach the HTTP half of the server
	// at (attachment uploads and files); the XEP-0363 slot URLs are built
	// from it.
	PublicURL string
	// TLS certifies the listener when both files are set: the listener then
	// advertises STARTTLS and upgrades the stream on request. Without them the
	// listener speaks plaintext and must stay on a private network.
	TLSCert string
	TLSKey  string
	// WebSocketPath is the HTTP path the browser clients upgrade on. The
	// linchange server mounts the returned handler.
	WebSocketPath string
}

// Server is the embedded XMPP server.
type Server struct {
	opts    Options
	log     *slog.Logger
	rooms   *RoomStore
	archive *Archive
	cluster *cluster.Bus
	slots   *slotStore
	blobs   *blobstore.Store

	mu        sync.Mutex
	online    map[string]map[string]*client // address -> resource -> session
	roomsLive map[string]map[string]*client // room JID -> stream key -> session
	webAuth   *WebCredentials
	guestAuth *GuestCredentials
	listener  net.Listener
	tlsConfig *tls.Config
}

// New builds the server. Call Start to begin listening.
func New(opts Options) (*Server, error) {
	if opts.Domain == "" {
		return nil, errors.New("xmpp: a domain is required")
	}
	if opts.DB == nil {
		return nil, errors.New("xmpp: a database is required")
	}
	if opts.Verifier == nil {
		return nil, errors.New("xmpp: a credential verifier is required")
	}
	if opts.Blobs == nil {
		return nil, errors.New("xmpp: a blob store is required for attachments")
	}
	s := &Server{
		opts:      opts,
		log:       opts.Log,
		online:    map[string]map[string]*client{},
		roomsLive: map[string]map[string]*client{},
	}
	s.rooms = NewRoomStore(opts.DB, opts.Domain, opts.Log)
	s.archive = NewArchive(opts.DB, opts.Log)
	s.webAuth = NewWebCredentials(opts.DB)
	s.guestAuth = NewGuestCredentials(opts.DB)
	s.slots = newSlotStore()
	s.blobs = opts.Blobs
	s.cluster = opts.Cluster
	if s.cluster != nil {
		s.cluster.Subscribe(topicMessage, s.handleClusterMessage)
	}
	return s, nil
}

// ConferenceDomain is the domain rooms live under.
func (s *Server) ConferenceDomain() string { return "conference." + s.opts.Domain }

// Handler returns the HTTP handler that upgrades browser clients on the
// configured WebSocket path.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			// The browser client runs on the linchange origin and talks to
			// this server over the same connection; origin checks are the
			// browser's own same-origin policy, not this server's.
			OriginPatterns: []string{"*"},
			// XMPP over WebSocket (RFC 7395) names the "xmpp" subprotocol, and
			// the clients here offer it. A server that stays silent while a
			// client offers a protocol fails the handshake in the browser, so
			// it is selected back; a client that offers none simply continues
			// without one.
			Subprotocols: []string{"xmpp"},
		})
		if err != nil {
			s.log.WarnContext(r.Context(), "xmpp: websocket accept failed", "error", err)
			return
		}
		ctx := r.Context()
		// The WebSocket clients speak the <open/> framing convention, so the
		// session negotiates in framing mode.
		s.serve(ctx, &wsReadWriter{c: conn}, true)
	})
}

// wsReadWriter adapts a WebSocket connection to the byte stream the XMPP
// session negotiates on. XMPP over WebSocket frames one stanza (or a small
// batch) per WebSocket message; the adapter hands each message's bytes to the
// session in order.
type wsReadWriter struct {
	c       *websocket.Conn
	pending []byte
}

func (w *wsReadWriter) Read(p []byte) (int, error) {
	for len(w.pending) == 0 {
		_, msg, err := w.c.Read(context.Background())
		if err != nil {
			return 0, err
		}
		w.pending = msg
	}
	n := copy(p, w.pending)
	w.pending = w.pending[n:]
	return n, nil
}

func (w *wsReadWriter) Write(p []byte) (int, error) {
	return len(p), w.c.Write(context.Background(), websocket.MessageText, p)
}

// Start listens for client-to-client connections when a listen address is
// configured and blocks until ctx is done. The WebSocket endpoint is served by
// the HTTP handler the linchange server mounts, so a deployment without a TCP
// address still runs.
func (s *Server) Start(ctx context.Context) error {
	if s.opts.TLSCert != "" && s.opts.TLSKey != "" {
		cert, err := tls.LoadX509KeyPair(s.opts.TLSCert, s.opts.TLSKey)
		if err != nil {
			return fmt.Errorf("xmpp: loading the certificate: %w", err)
		}
		s.tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}
	if s.opts.Listen == "" {
		s.log.Info("xmpp: no TCP listener configured; serving browser clients only")
		<-ctx.Done()
		return nil
	}
	ln, err := net.Listen("tcp", s.opts.Listen)
	if err != nil {
		return fmt.Errorf("xmpp: listening on %s: %w", s.opts.Listen, err)
	}
	s.listener = ln
	s.log.InfoContext(ctx, "xmpp: listening", "address", ln.Addr().String(), "tls", s.tlsConfig != nil)
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("xmpp: accepting: %w", err)
		}
		// A TLS-configured listener upgrades on STARTTLS request, the way the
		// client port is standardised: the stream opens plaintext and the
		// feature list offers the upgrade before anything else. Wrapping the
		// connection before the stream exists would leave every real client
		// (which negotiates STARTTLS on the client port) unable to speak to it
		// at all.
		go s.serve(ctx, conn, false)
	}
}
