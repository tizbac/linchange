package xmpp_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/xml"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"mellium.im/sasl"
	"mellium.im/xmlstream"
	"mellium.im/xmpp"
	"mellium.im/xmpp/jid"
	"mellium.im/xmpp/stanza"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/auth/secret"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
	linxmpp "github.com/linchange/linchange/internal/xmpp"
)

// TestNativeClientOverTCP is the external-client path end to end: what
// Conversations on Android does. Two clients sign in to the TCP listener with
// application passwords (never a web credential, never the account password),
// exchange a one-to-one message, and find the conversation in their archives
// afterwards.
func TestNativeClientOverTCP(t *testing.T) {
	db := testdb.Migrated(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.Default()

	const (
		alice = "alice@example.com"
		bob   = "bob@example.com"
	)
	for _, address := range []string{alice, bob} {
		local := address[:len(address)-len("@example.com")]
		if _, err := db.ExecContext(ctx,
			`INSERT INTO users (address, source, address_local) VALUES ($1, 'local', $2)`,
			address, local); err != nil {
			t.Fatalf("creating %s: %v", address, err)
		}
	}
	aliceToken, alicePrefix := createAppPassword(t, ctx, db, alice)
	bobToken, _ := createAppPassword(t, ctx, db, bob)

	// Check the credential the way the server will, stage by stage, so a
	// rejection here reports the real error instead of surfacing as a silent
	// SASL failure.
	principal, err := store.LoadPrincipal(ctx, db, alice)
	if err != nil {
		t.Fatalf("loading %s: %v", alice, err)
	}
	// As mailauth does once the credential is proved: a loaded principal is
	// not yet authenticated, and every protocol action asks that first.
	principal.Authenticated = true
	if err := principal.Can(policy.ActionXMPP); err != nil {
		t.Fatalf("policy for %s: %v", alice, err)
	}
	row, err := store.NewApplicationTokens().Find(ctx, db, alicePrefix)
	if err != nil {
		t.Fatalf("finding %s's application password: %v", alice, err)
	}
	if !strings.EqualFold(row.Address, alice) {
		t.Fatalf("token belongs to %s, not %s", row.Address, alice)
	}
	verifier := mailauth.NewWithOptions(db, log, nil, mailauth.Options{})
	if _, err := verifier.Authenticate(ctx, alice, aliceToken, policy.ActionXMPP); err != nil {
		t.Fatalf("verifying %s's application password: %v", alice, err)
	}

	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("opening the blob store: %v", err)
	}
	addr := freePort(t)
	srv, err := linxmpp.New(linxmpp.Options{
		DB:       db,
		Log:      log,
		Domain:   "example.com",
		Verifier: verifier,
		Blobs:    blobs,
		Listen:   addr,
	})
	if err != nil {
		t.Fatalf("building the server: %v", err)
	}
	go func() {
		_ = srv.Start(ctx)
	}()
	waitForListener(t, addr)

	aliceConn := dialNative(t, ctx, addr, alice, aliceToken)
	bobConn := dialNative(t, ctx, addr, bob, bobToken)
	defer aliceConn.Close()
	defer bobConn.Close()

	// Bob receives alice's message.
	received := make(chan string, 4)
	serveMessages(bobConn, received)
	if err := sendChat(aliceConn, ctx, alice, bob, "hello from a native client"); err != nil {
		t.Fatalf("sending: %v", err)
	}
	select {
	case body := <-received:
		if body != "hello from a native client" {
			t.Fatalf("bob received %q", body)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("bob never received the message (alice archive=%d, bob archive=%d)",
			archiveCount(t, ctx, db, alice), archiveCount(t, ctx, db, bob))
	}

	// Both archives hold the conversation: the sender's copy of what they sent
	// and the recipient's copy of what they received.
	for _, account := range []string{alice, bob} {
		if n := archiveCount(t, ctx, db, account); n == 0 {
			t.Fatalf("%s has an empty archive", account)
		}
	}
}

// createAppPassword stores an application password for address and returns the
// credential in the shape mailauth expects: lcapp_<prefix>_<secret>, plus the
// prefix the credential carries. The prefix is alphanumeric because mailauth
// splits the credential on the first underscore.
func createAppPassword(t *testing.T, ctx context.Context, db *sqlx.DB, address string) (string, string) {
	t.Helper()
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	prefix := randomAlnum(t, 12, alphabet)
	secretPart, err := secret.Generate(32)
	if err != nil {
		t.Fatalf("generating the secret: %v", err)
	}
	_, err = store.NewApplicationTokens().Create(ctx, db, address, prefix,
		hexOf(secret.Hash(secretPart)), "native client test")
	if err != nil {
		t.Fatalf("creating the application password: %v", err)
	}
	return "lcapp_" + prefix + "_" + secretPart, prefix
}

func randomAlnum(t *testing.T, n int, alphabet string) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("reading randomness: %v", err)
	}
	out := make([]byte, n)
	for i, b := range buf {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out)
}

func hexOf(b []byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexDigits[v>>4]
		out[i*2+1] = hexDigits[v&0xf]
	}
	return string(out)
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserving a port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func waitForListener(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the xmpp listener never came up on %s", addr)
}

// dialNative signs a client in over a plain TCP connection to addr with its
// application password, the way an external XMPP client does. The connection is
// dialed directly rather than discovered by DNS, so the test points at its own
// listener.
func dialNative(t *testing.T, ctx context.Context, addr, address, token string) *xmpp.Session {
	t.Helper()
	j, err := jid.Parse(address)
	if err != nil {
		t.Fatalf("parsing %s: %v", address, err)
	}
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dialing %s: %v", addr, err)
	}
	// A bounded negotiation: a server that never answers the stream is a
	// failure to report, not a hang to wait out.
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The session claims Secure, exactly as the server does: the transport is
	// trusted (TLS terminates at the proxy or the listener), and the Secure bit
	// is what lets the client negotiate the SASL feature at all — mellium
	// gates every advertised feature on the local state, so a client that does
	// not claim Secure is offered no way to authenticate.
	session, err := xmpp.NewSession(dialCtx, j.Domain(), j, conn, xmpp.Secure,
		xmpp.NewNegotiator(func(*xmpp.Session, *xmpp.StreamConfig) xmpp.StreamConfig {
			return xmpp.StreamConfig{
				Features: []xmpp.StreamFeature{
					xmpp.BindResource(),
					xmpp.SASL(address, token, sasl.Plain),
				},
			}
		}))
	if err != nil {
		t.Fatalf("signing in %s: %v", address, err)
	}
	if err := session.Send(ctx, stanza.Presence{Type: stanza.AvailablePresence}.Wrap(nil)); err != nil {
		t.Fatalf("sending presence for %s: %v", address, err)
	}
	t.Logf("signed in %s", address)
	return session
}

// chatMessage is a one-to-one message with a body.
type chatMessage struct {
	stanza.Message
	Body string `xml:"body"`
}

// sendChat sends a one-to-one message. The stanza is marshalled and fed as
// tokens: Message.Wrap only emits the start element, so the body has to travel
// as part of the encoded stanza rather than through Wrap.
func sendChat(session *xmpp.Session, ctx context.Context, from, to, body string) error {
	m := chatMessage{
		Message: stanza.Message{
			To:   jid.MustParse(to),
			From: jid.MustParse(from),
			Type: stanza.ChatMessage,
		},
		Body: body,
	}
	raw, err := xml.Marshal(m)
	if err != nil {
		return err
	}
	return session.Send(ctx, xmlTokenReader{d: xml.NewDecoder(bytes.NewReader(raw))})
}

// xmlTokenReader feeds an xml.Decoder's tokens to the session's Send.
type xmlTokenReader struct{ d *xml.Decoder }

func (r xmlTokenReader) Token() (xml.Token, error) { return r.d.Token() }

// serveMessages routes every message body the client receives to ch. The
// handler's token reader sits inside the element (past its start), so the body
// is read as a child rather than by decoding the whole stanza. The tokens are
// read straight from the reader: the session's own decoder is already
// balancing the message element, and a second decoder over the same stream
// would keep a stack of its own and reject the end element it never pushed.
func serveMessages(session *xmpp.Session, ch chan<- string) {
	go func() {
		_ = session.Serve(xmpp.HandlerFunc(func(t xmlstream.TokenReadEncoder, start *xml.StartElement) error {
			if start.Name.Local != "message" {
				return nil
			}
			for {
				tok, err := t.Token()
				if err != nil {
					if err == io.EOF {
						return nil
					}
					return err
				}
				if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "body" {
					var body strings.Builder
					for {
						child, err := t.Token()
						if err != nil {
							return err
						}
						if ee, ok := child.(xml.EndElement); ok && ee.Name == se.Name {
							break
						}
						if cd, ok := child.(xml.CharData); ok {
							body.WriteString(string(cd))
						}
					}
					if body.Len() > 0 {
						ch <- body.String()
					}
				}
				if ee, ok := tok.(xml.EndElement); ok && ee.Name == start.Name {
					return nil
				}
			}
		}))
	}()
}

func archiveCount(t *testing.T, ctx context.Context, db *sqlx.DB, account string) int {
	t.Helper()
	var n int
	err := db.QueryRowxContext(ctx,
		`SELECT count(*) FROM xmpp_mam WHERE account = $1`, account).Scan(&n)
	if err != nil {
		t.Fatalf("counting %s's archive: %v", account, err)
	}
	return n
}
