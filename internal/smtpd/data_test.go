package smtpd

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/linchange/linchange/config"
	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/auth/password"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/delivery"
	"github.com/linchange/linchange/internal/store"
	"github.com/linchange/linchange/internal/testdb"
)

func dataBackend(t *testing.T, cfg config.Submission, maxRecipients int) (*Backend, *session) {
	t.Helper()
	db := testdb.Migrated(t)
	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("blob store: %v", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend := NewBackend(
		db, cfg, store.NewAliases(), mailauth.New(db, log, nil),
		delivery.NewOutboxRepository(db), blobs, log, store.NewSendCounters(),
		store.NewSharedMailboxes(), store.NewSharedMailboxGrants(), maxRecipients,
	)
	if err := store.NewUsers().Create(context.Background(), db, store.CreateUserRequest{
		Address: "alice@example.com", Source: policy.SourceLocal,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	hash, err := password.Hash("pw", config.Argon2Params{
		MemoryKib: 8 * 1024, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32,
	})
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if err := store.NewCredentials().Set(context.Background(), db, "alice@example.com", hash); err != nil {
		t.Fatalf("set credential: %v", err)
	}
	return backend, &session{
		backend: backend, authenticated: true,
		identity: "alice@example.com", from: "alice@example.com",
	}
}

func rawWithHeaders(to []string) []byte {
	var b strings.Builder
	b.WriteString("From: alice@example.com\r\n")
	b.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	b.WriteString("Subject: test\r\n\r\nbody\r\n")
	return []byte(b.String())
}

func countOutbox(t *testing.T, b *Backend) (messages, recipients int) {
	t.Helper()
	if err := b.db.Get(&messages, `SELECT count(*) FROM outbox`); err != nil {
		t.Fatal(err)
	}
	if err := b.db.Get(&recipients, `SELECT count(*) FROM outbox_recipients`); err != nil {
		t.Fatal(err)
	}
	return
}

func TestDataUsesEnvelopeRecipientsNotHeaderRecipients(t *testing.T) {
	backend, s := dataBackend(t, config.Submission{}, 100)
	if err := s.Rcpt("bob@example.com", nil); err != nil {
		t.Fatalf("rcpt bob: %v", err)
	}
	if err := s.Rcpt("hidden@example.com", nil); err != nil {
		t.Fatalf("rcpt hidden: %v", err)
	}
	msg := rawWithHeaders([]string{"header-only@example.com"})
	if err := s.Data(bytes.NewReader(msg)); err != nil {
		t.Fatalf("Data: %v", err)
	}
	var addrs []string
	if err := backend.db.Select(&addrs, `SELECT address FROM outbox_recipients ORDER BY position`); err != nil {
		t.Fatal(err)
	}
	if len(addrs) != 2 || addrs[0] != "bob@example.com" || addrs[1] != "hidden@example.com" {
		t.Fatalf("outbox recipients = %v, want the envelope recipients", addrs)
	}
}

func TestDataEnforcesRecipientCapAndDailyLimit(t *testing.T) {
	backend, s := dataBackend(t, config.Submission{DailySendLimit: 1}, 1)
	if err := s.Rcpt("bob@example.com", nil); err != nil {
		t.Fatalf("rcpt: %v", err)
	}
	if err := s.Rcpt("carol@example.com", nil); err == nil {
		t.Fatal("recipient cap was not enforced at RCPT")
	}
	if err := s.Data(bytes.NewReader(rawWithHeaders([]string{"bob@example.com"}))); err != nil {
		t.Fatalf("first Data: %v", err)
	}
	// A new transaction on the same authenticated identity is over the cap.
	s.Reset()
	if err := s.Rcpt("bob@example.com", nil); err != nil {
		t.Fatalf("rcpt second: %v", err)
	}
	if err := s.Data(bytes.NewReader(rawWithHeaders([]string{"bob@example.com"}))); err == nil {
		t.Fatal("second send passed a daily limit of one")
	}
	msgs, recips := countOutbox(t, backend)
	if msgs != 1 || recips != 1 {
		t.Fatalf("outbox = %d messages / %d recipients, want 1/1", msgs, recips)
	}
	var count int
	if err := backend.db.Get(&count, `SELECT count FROM send_counters WHERE owner = 'alice@example.com'`); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("send counter = %d, want 1", count)
	}
}
