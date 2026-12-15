// Package delivery manages the persistent Postgres outbox, worker-driven retry
// scheduling, and Delivery Status Notification (DSN) bounce generation.
//
// The outbox is the source of truth for every outbound message: the delivery
// worker claims queued rows, delivers them over SMTP, updates per-recipient
// states, and defers or finalises messages when the last attempt is exhausted.
package delivery

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/mail"
	"strings"
	"time"

	"github.com/emersion/go-sasl"
	smtp "github.com/emersion/go-smtp"
)

// ---------------------------------------------------------------------------
// Outbox message representation.
// ---------------------------------------------------------------------------

// OutboxState mirrors the PostgreSQL outbox_state enum.
type OutboxState string

const (
	// Queued means the message has been submitted but not yet attempted.
	OutboxQueued OutboxState = "queued"
	// Sending means the delivery worker has started trying this message.
	OutboxSending OutboxState = "sending"
	// Sent means every recipient has been delivered successfully.
	OutboxSent OutboxState = "sent"
	// Deferred means at least one recipient could not be reached but the
	// message should be retried.
	OutboxDeferred OutboxState = "deferred"
	// Failed means all attempts are exhausted and the message will not be
	// retried. The next step is to generate a DSN bounce if configured.
	OutboxFailed OutboxState = "failed"
	// Bounced means the DSN bounce was generated.
	OutboxBounced OutboxState = "bounced"
)

// RecipientState mirrors the PostgreSQL recipient_state enum.
type RecipientState string

const (
	// RecipientPending means the recipient has not yet been attempted.
	RecipientPending RecipientState = "pending"
	// RecipientDelivered means the recipient received the message.
	RecipientDelivered RecipientState = "delivered"
	// RecipientDeferred means this recipient could not be reached but will be
	// retried on the next claim.
	RecipientDeferred RecipientState = "deferred"
	// RecipientFailed means all attempts for this recipient are exhausted.
	RecipientFailed RecipientState = "failed"
)

// OutboxRecipientKind mirrors the PostgreSQL outbox_recipient_kind enum.
type OutboxRecipientKind string

const (
	To  OutboxRecipientKind = "to"
	CC  OutboxRecipientKind = "cc"
	BCC OutboxRecipientKind = "bcc"
)

// OutboxMessage is one row of the outbox table plus its recipients.
type OutboxMessage struct {
	ID            int64             `db:"id"`
	SubmittedBy   string            `db:"submitted_by"`
	EnvelopeFrom  string            `db:"envelope_from"`
	BlobSHA256    []byte            `db:"blob_sha256"`
	Size          int64             `db:"size"`
	State         OutboxState       `db:"state"`
	Attempts      int               `db:"attempts"`
	NextAttemptAt time.Time         `db:"next_attempt_at"`
	LastError     string            `db:"last_error"`
	FailedAt      sql.NullTime      `db:"failed_at"`
	DSNAt         sql.NullTime      `db:"dsn_at"`
	SentAt        sql.NullTime      `db:"sent_at"`
	CreatedAt     time.Time         `db:"created_at"`
	Recipients    []OutboxRecipient `db:"-"`
}

// Unsettled returns the recipients a delivery pass still has to attempt.
//
// A recipient that was delivered or permanently refused on an earlier pass is
// left alone. This is what makes a message with nine delivered recipients and
// one deferred recipient retry only the one: re-sending the other nine would
// deliver the same mail twice.
func (m OutboxMessage) Unsettled() []OutboxRecipient {
	out := make([]OutboxRecipient, 0, len(m.Recipients))
	for _, r := range m.Recipients {
		if r.State == RecipientPending || r.State == RecipientDeferred {
			out = append(out, r)
		}
	}
	return out
}

// OutboxRecipient is one row of the outbox_recipients table.
type OutboxRecipient struct {
	Position    int                 `db:"position"`
	Address     string              `db:"address"`
	Kind        OutboxRecipientKind `db:"kind"`
	State       RecipientState      `db:"state"`
	Attempts    int                 `db:"attempts"`
	LastError   string              `db:"last_error"`
	DeliveredAt sql.NullTime        `db:"delivered_at"`
}

// ---------------------------------------------------------------------------
// Error types.
// ---------------------------------------------------------------------------

// ErrTransient is returned when a delivery failure is likely to succeed on
// retry. Callers defer and retry the message.
type ErrTransient struct{ Err error }

func (e *ErrTransient) Error() string { return "transient: " + e.Err.Error() }
func (e *ErrTransient) Unwrap() error { return e.Err }

// ErrPermanent is returned when a recipient address is definitively invalid.
// The delivery worker marks it failed immediately without retry.
type ErrPermanent struct{ Err error }

func (e *ErrPermanent) Error() string { return "permanent: " + e.Err.Error() }
func (e *ErrPermanent) Unwrap() error { return e.Err }

// ErrSMTP is returned when the remote server rejects the message or a command.
type ErrSMTP struct {
	Code int
	Text string
}

func (e *ErrSMTP) Error() string {
	return fmt.Sprintf("smtp %d: %s", e.Code, e.Text)
}

// ---------------------------------------------------------------------------
// SMTP client interface for decoupling delivery from the wire.
// ---------------------------------------------------------------------------

// SMTPClient sends a single message to one or more recipients. The caller owns
// the message bytes (already RFC 5322 serialised). The client opens and closes
// the network connection as needed.
type SMTPClient interface {
	// Send delivers msg to the given recipients. It must deliver to all
	// recipients or mark none; partial delivery within one call is handled
	// by the worker.
	//
	// If Send returns ErrTransient the worker should retry with backoff.
	// ErrPermanent means the address is bad and should not be retried.
	Send(ctx context.Context, from string, to []string, data []byte) error
}

// ---------------------------------------------------------------------------
// Retry backoff logic.
// ---------------------------------------------------------------------------

// BackoffConfig holds the parameters for exponential backoff.
type BackoffConfig struct {
	Base     time.Duration
	Max      time.Duration
	Lifetime time.Duration
}

// CalculateBackoff returns how long to wait before the next attempt given the
// current attempt count and the message's creation time.
//
// The delay doubles each attempt starting from Base, capped at Max. If the
// message is older than Lifetime it is considered expired.
func (c BackoffConfig) CalculateBackoff(attempts int, createdAt time.Time) (time.Duration, bool) {
	if c.Base <= 0 {
		return 0, true
	}

	// Apply exponential backoff: Base * 2^attempts.
	delay := c.Base
	for i := 0; i < attempts; i++ {
		delay *= 2
		if delay > c.Max {
			delay = c.Max
			break
		}
	}

	// Add jitter between 0% and 25% of delay to avoid thundering herd.
	jitter := time.Duration(rand.Float64() * float64(delay) * 0.25)
	delay += jitter

	// Check lifetime if configured.
	if c.Lifetime > 0 && time.Since(createdAt) > c.Lifetime {
		return 0, false // expired
	}

	return delay, true
}

// ---------------------------------------------------------------------------
// SMTP implementation using go-smtp and go-sasl.
// ---------------------------------------------------------------------------

// SMTPConfig holds the connection parameters for the SMTP client.
type SMTPConfig struct {
	Host           string
	Port           int
	TLS            bool
	RequireTLS     bool
	ConnectTimeout time.Duration
	CommandTimeout time.Duration
	Username       string
	Password       string
	// InsecureSkipVerify disables certificate verification. It is intended
	// for a local test peer and is refused whenever RequireTLS is set.
	InsecureSkipVerify bool
}

// smtpClient wraps an SMTP client and provides the Send method.
type smtpClient struct {
	cfg SMTPConfig
}

// NewSMTPClient creates a new SMTP client from the configuration.
func NewSMTPClient(cfg SMTPConfig) SMTPClient {
	return &smtpClient{cfg: cfg}
}

// dialSession connects to addr and starts a session with the server: TLS when
// the configuration asks for it and the server will have it, and in the clear
// when it will not.
//
// A server whose EHLO carries no STARTTLS extension is not a delivery
// failure. Relays, smart hosts and mail exchangers on a private network often
// take mail in the clear because that is all they were ever built to do, and
// treating their silence as an error deferred every message through them into
// the same wall until the retry lifetime ran out — the mail never left, and
// the log said so in a line that names no fault anybody could fix. An MTA that
// accepts mail without TLS still accepts the mail.
//
// What is deliberately not fallen back from is a server that offers STARTTLS
// and then fails it. That peer promised encryption and did not keep the
// promise, which is worth reporting rather than quietly sending the message
// on unencrypted after somebody in the middle had the chance to say no.
func (c *smtpClient) dialSession(ctx context.Context, dialer *net.Dialer, addr string) (*smtp.Client, error) {
	// Strict mode must be coherent before any bytes hit the wire: no
	// plaintext session can satisfy it, and a certificate check that was
	// turned off is not a verified peer. The error names the policy, never
	// any configured credential.
	if c.cfg.RequireTLS {
		if !c.cfg.TLS {
			return nil, fmt.Errorf("strict TLS required but SMTP TLS is disabled")
		}
		if c.cfg.InsecureSkipVerify {
			return nil, fmt.Errorf("strict TLS required but certificate verification is disabled")
		}
	}

	tlsConfig := &tls.Config{
		ServerName:         c.cfg.Host,
		InsecureSkipVerify: c.cfg.InsecureSkipVerify,
	}

	conn, err := dialSMTP(ctx, dialer, addr)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}

	if !c.cfg.TLS {
		return startPlainSession(conn)
	}

	s, err := smtp.NewClientStartTLS(conn, tlsConfig)
	if err == nil {
		return s, nil
	}
	// NewClientStartTLS closes the connection it gives up on, so carrying on
	// in the clear means dialling the server again rather than reusing it.
	if !startTLSUnsupported(err) {
		return nil, fmt.Errorf("STARTTLS: %w", err)
	}
	if c.cfg.RequireTLS {
		return nil, fmt.Errorf("STARTTLS required but not offered by the server: %w", err)
	}
	conn, err = dialSMTP(ctx, dialer, addr)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	return startPlainSession(conn)
}

// dialSMTP opens the connection the system resolver prefers, and then again
// over IPv4 alone when that attempt fails.
//
// A mail exchanger that publishes an AAAA record while this host has no IPv6
// route that works is reported as unreachable although it answers on IPv4 all
// day: the resolver offers the v6 address, the dial hangs or is refused, and a
// whole domain of mail is deferred behind one address family. Dialling the v4
// addresses afterwards costs one attempt next to that. When both attempts fail
// the message says so, because an error naming only the second attempt would
// hide the family the system actually chose first.
func dialSMTP(ctx context.Context, dialer *net.Dialer, addr string) (net.Conn, error) {
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err == nil {
		return conn, nil
	}
	v4, v4Err := dialer.DialContext(ctx, "tcp4", addr)
	if v4Err == nil {
		return v4, nil
	}
	return nil, fmt.Errorf("%v (and over IPv4: %w)", err, v4Err)
}

// startPlainSession greets a server that is being talked to in the clear.
func startPlainSession(conn net.Conn) (*smtp.Client, error) {
	s := smtp.NewClient(conn)
	if err := s.Hello("linchange"); err != nil {
		s.Close()
		return nil, fmt.Errorf("EHLO: %w", err)
	}
	return s, nil
}

// startTLSUnsupported reports whether err is go-smtp declining to continue
// because the server's EHLO advertised no STARTTLS extension.
//
// go-smtp returns that refusal as a plain error with nothing to inspect but
// its text, so this matches the text. A version that starts wrapping it
// differently stops matching, and the fallback then goes away rather than
// misfiring: a mismatch costs one deferral, a false positive would send mail
// in the clear against a server that does offer TLS.
func startTLSUnsupported(err error) bool {
	return err != nil && strings.Contains(err.Error(), "server doesn't support STARTTLS")
}

// Send delivers a message using go-smtp.
func (c *smtpClient) Send(ctx context.Context, from string, to []string, data []byte) error {
	dialer := &net.Dialer{
		Timeout: c.cfg.ConnectTimeout,
	}

	addr := net.JoinHostPort(c.cfg.Host, fmt.Sprintf("%d", c.cfg.Port))

	s, err := c.dialSession(ctx, dialer, addr)
	if err != nil {
		return &ErrTransient{Err: fmt.Errorf("SMTP connect: %w", err)}
	}
	defer s.Close()

	s.CommandTimeout = c.cfg.CommandTimeout

	if c.cfg.Username != "" && c.cfg.Password != "" {
		auth := sasl.NewPlainClient("", c.cfg.Username, c.cfg.Password)
		if err := s.Auth(auth); err != nil {
			return &ErrTransient{Err: fmt.Errorf("AUTH: %w", err)}
		}
	}

	if err := s.Mail(from, nil); err != nil {
		if smtpIsPermanent(err) {
			return &ErrPermanent{Err: fmt.Errorf("MAIL FROM: %w", err)}
		}
		return &ErrTransient{Err: fmt.Errorf("MAIL FROM: %w", err)}
	}

	// Attempt each recipient, collecting results.
	var (
		delivered []string
		permanent []string
		transient []string
	)

	for _, toAddr := range to {
		if err := s.Rcpt(toAddr, nil); err != nil {
			if smtpIsPermanent(err) {
				permanent = append(permanent, toAddr)
			} else {
				transient = append(transient, toAddr)
			}
			continue
		}
		delivered = append(delivered, toAddr)
	}

	// If all recipients permanently rejected, fail immediately.
	if len(permanent) > 0 && len(delivered) == 0 && len(transient) == 0 {
		return &ErrPermanent{Err: fmt.Errorf("all recipients rejected: %v", permanent)}
	}

	// Send DATA for recipients that accepted.
	if len(delivered) > 0 {
		if err := sendMailData(s, data); err != nil {
			s.Close()
			return &ErrTransient{Err: fmt.Errorf("DATA: %w", err)}
		}
	}

	// Try to send DATA for transient recipients (re-Rcpt + DATA).
	for _, addr := range transient {
		if err := s.Rcpt(addr, nil); err != nil {
			permanent = append(permanent, addr)
			continue
		}
		if err := sendMailData(s, data); err != nil {
			permanent = append(permanent, addr)
			continue
		}
		delivered = append(delivered, addr)
	}

	s.Close()

	if len(permanent) > 0 && len(delivered) == 0 {
		return &ErrPermanent{Err: fmt.Errorf("no recipients accepted: %v", permanent)}
	}
	if len(permanent) > 0 {
		return &ErrTransient{Err: fmt.Errorf("some recipients failed: %v", permanent)}
	}
	return nil
}

// RecipientOutcome is what became of each recipient of one SendEach call:
// the three groups are disjoint, and everybody is in exactly one of them.
type RecipientOutcome struct {
	Delivered []string
	Permanent []string
	Transient []string
	// Connected says the SMTP session opened at all. A failure before that
	// point is an exchanger that could not be reached rather than one that
	// declined the mail, and only the first kind is worth trying at the next
	// address the destination published.
	Connected bool
	// Reasons explains the failures above, keyed by recipient address (or by
	// "*" when a connection-level failure hit every recipient). Without it a
	// deferred message says only that something did not work, which is not
	// enough to find out what.
	Reasons map[string]string
}

func (o *RecipientOutcome) failTransient(rcpts []string, reason string) {
	if o.Reasons == nil {
		o.Reasons = map[string]string{}
	}
	for _, r := range rcpts {
		o.Reasons[r] = reason
	}
	o.Transient = append(o.Transient, rcpts...)
}

func (o *RecipientOutcome) failPermanent(rcpt, reason string) {
	if o.Reasons == nil {
		o.Reasons = map[string]string{}
	}
	o.Reasons[rcpt] = reason
	o.Permanent = append(o.Permanent, rcpt)
}

// SendEach delivers the message to each recipient in its own SMTP transaction
// and reports what became of that recipient, so a caller can settle one
// recipient's fate without guessing at the batch's. A failure to connect at
// all is transient for everybody: nothing was accepted and a retry is worth
// making.
func (c *smtpClient) SendEach(ctx context.Context, from string, to []string, data []byte) RecipientOutcome {
	var out RecipientOutcome
	if len(to) == 0 {
		return out
	}

	dialer := &net.Dialer{Timeout: c.cfg.ConnectTimeout}
	addr := net.JoinHostPort(c.cfg.Host, fmt.Sprintf("%d", c.cfg.Port))
	s, err := c.dialSession(ctx, dialer, addr)
	if err != nil {
		out.failTransient(to, fmt.Sprintf("connect %s: %v", addr, err))
		return out
	}
	out.Connected = true
	defer s.Close()
	s.CommandTimeout = c.cfg.CommandTimeout

	if c.cfg.Username != "" && c.cfg.Password != "" {
		auth := sasl.NewPlainClient("", c.cfg.Username, c.cfg.Password)
		if err := s.Auth(auth); err != nil {
			out.failTransient(to, fmt.Sprintf("AUTH: %v", err))
			return out
		}
	}

	for _, rcpt := range to {
		// Every recipient is its own transaction: MAIL FROM, RCPT, DATA. An
		// SMTP transaction covers one delivery, and reusing the envelope
		// across deliveries would make one recipient's failure the next
		// recipient's mail.
		if err := s.Mail(from, nil); err != nil {
			out.failTransient([]string{rcpt}, fmt.Sprintf("MAIL FROM: %v", err))
			continue
		}
		if err := s.Rcpt(rcpt, nil); err != nil {
			reason := fmt.Sprintf("RCPT TO: %v", err)
			if smtpIsPermanent(err) {
				out.failPermanent(rcpt, reason)
			} else {
				out.failTransient([]string{rcpt}, reason)
			}
			continue
		}
		if err := sendMailData(s, data); err != nil {
			out.failTransient([]string{rcpt}, fmt.Sprintf("DATA: %v", err))
			continue
		}
		out.Delivered = append(out.Delivered, rcpt)
	}
	return out
}

// smtpIsPermanent checks if an SMTP error indicates a permanent failure
// (5xx class).
func smtpIsPermanent(err error) bool {
	if err == nil {
		return false
	}
	var smtpErr *smtp.SMTPError
	if errors.As(err, &smtpErr) {
		return smtpErr.Code >= 500
	}
	// Connection/network errors are transient.
	var netErr net.Error
	return !errors.As(err, &netErr)
}

// sendMailData writes the message data to an SMTP connection.
func sendMailData(s *smtp.Client, data []byte) error {
	w, err := s.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

// ---------------------------------------------------------------------------
// DSN (Delivery Status Notification) bounce generation.
// ---------------------------------------------------------------------------

// DSNConfig holds the parameters for generating DSN bounces.
type DSNConfig struct {
	Enabled     bool
	FromAddress string
	Delay       time.Duration
}

// GenerateDSN creates a DSN bounce message for a failed outbox message. The
// report goes back to the original sender and names every recipient that did
// not get the message, with the reason the destination gave for refusing it.
//
// The shape follows RFC 3464: an auto-submitted plain-text message whose body
// lists the failed recipients, one block each, so a client that shows the body
// as a delivery report has something to show rather than a bare "failed".
// original is the headers of the message that failed, when they can be read;
// it is only used to quote the subject the sender sent.
func GenerateDSN(cfg DSNConfig, msg OutboxMessage, failedRecipients []OutboxRecipient, original *mail.Message) ([]byte, error) {
	if !cfg.Enabled {
		return nil, nil
	}

	if cfg.FromAddress == "" {
		return nil, errors.New("DSN: from_address not configured")
	}

	sender, err := mail.ParseAddress(cfg.FromAddress)
	if err != nil {
		return nil, fmt.Errorf("DSN: parse from_address %q: %w", cfg.FromAddress, err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", sender.String())
	fmt.Fprintf(&b, "To: %s\r\n", msg.SubmittedBy)
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123))
	fmt.Fprintf(&b, "Subject: Delivery Status Notification (Failure)\r\n")
	fmt.Fprintf(&b, "Auto-Submitted: auto-replied\r\n")
	fmt.Fprintf(&b, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&b, "Content-Type: text/plain; charset=utf-8\r\n")
	fmt.Fprintf(&b, "Content-Transfer-Encoding: 7bit\r\n")
	b.WriteString("\r\n")
	fmt.Fprintf(&b, "Your message was not delivered.\r\n")
	b.WriteString("\r\n")

	for _, r := range failedRecipients {
		reason := r.LastError
		if reason == "" {
			reason = msg.LastError
		}
		if reason == "" {
			reason = "delivery failed"
		}
		fmt.Fprintf(&b, "Recipient: %s\r\n", r.Address)
		fmt.Fprintf(&b, "  action: failed\r\n")
		fmt.Fprintf(&b, "  reason: %s\r\n", reason)
		b.WriteString("\r\n")
	}

	if original != nil {
		if subject := original.Header.Get("Subject"); subject != "" {
			fmt.Fprintf(&b, "Original message: %s\r\n", subject)
		}
		fmt.Fprintf(&b, "Sent from: %s\r\n", msg.EnvelopeFrom)
	}

	fmt.Fprintf(&b, "Attempts: %d\r\n", msg.Attempts)
	if msg.LastError != "" {
		fmt.Fprintf(&b, "Last error: %s\r\n", msg.LastError)
	}

	return []byte(b.String()), nil
}

// ---------------------------------------------------------------------------
// Blob helpers.
// ---------------------------------------------------------------------------

// BlobSHA256Hex returns the hex encoding of a SHA-256 digest.
func BlobSHA256Hex(digest []byte) string {
	return base64.StdEncoding.EncodeToString(digest)
}

// ErrBlobNotFound is returned when a blob is not found in storage.
var ErrBlobNotFound = errors.New("delivery: blob not found")

// ErrBlobCorrupt is returned when a blob's SHA-256 does not match.
var ErrBlobCorrupt = errors.New("delivery: blob SHA-256 mismatch")
