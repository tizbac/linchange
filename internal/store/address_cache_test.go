package store_test

import (
	"context"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/store"
)

// cacheOwner provisions one account for the cache tests and returns its
// address.
func cacheOwner(t *testing.T, db *sqlx.DB, address string) string {
	t.Helper()
	if err := store.NewUsers().Create(context.Background(), db, store.CreateUserRequest{
		Address: address, Source: policy.SourceLocal,
	}); err != nil {
		t.Fatalf("creating %s: %v", address, err)
	}
	return address
}

// seedFolder creates one mailbox for an owner and returns its id.
func seedFolder(t *testing.T, db *sqlx.DB, owner, name, specialUse string) int64 {
	t.Helper()
	var id int64
	err := db.GetContext(context.Background(), &id, `
		INSERT INTO mailboxes (owner, name, uidvalidity, uidnext, special_use)
		VALUES ($1, $2, 1, 1, NULLIF($3, '')) RETURNING id`, owner, name, specialUse)
	if err != nil {
		t.Fatalf("creating mailbox %s: %v", name, err)
	}
	return id
}

// seedFiledMail files one message into a folder with the given header
// addresses — (header, address, display name) triples — and returns its id.
// The date is how old the message is, so ordering tests can say "recent".
func seedFiledMail(t *testing.T, db *sqlx.DB, mailboxID int64, ageDays int, addrs ...[3]string) int64 {
	t.Helper()
	ctx := context.Background()
	var maxUID int64
	if err := db.GetContext(ctx, &maxUID,
		`SELECT COALESCE(max(uid), 0) FROM messages WHERE mailbox_id = $1`, mailboxID); err != nil {
		t.Fatalf("reading the highest uid: %v", err)
	}
	var msgID int64
	err := db.GetContext(ctx, &msgID, `
		INSERT INTO messages (mailbox_id, uid, blob_sha256, size, internal_date, thread_key)
		VALUES ($1, $2, '\x00', 10, now() - make_interval(days => $3), 'thread') RETURNING id`,
		mailboxID, maxUID+1, ageDays)
	if err != nil {
		t.Fatalf("inserting message: %v", err)
	}
	for i, addr := range addrs {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO message_addresses (message_id, header_name, address, display_name, position)
			VALUES ($1, $2, $3, $4, $5)`, msgID, addr[0], addr[1], addr[2], i); err != nil {
			t.Fatalf("inserting address row: %v", err)
		}
	}
	return msgID
}

func TestAddressCacheRecordReceivedMail(t *testing.T) {
	db := testMigratedDB(t)
	owner := cacheOwner(t, db, "alice@example.com")
	ctx := context.Background()
	inbox := seedFolder(t, db, owner, "INBOX", "")

	// The correspondent writes from Bob@Example.com; the owner is also in To,
	// which is not a suggestion for herself.
	msgID := seedFiledMail(t, db, inbox, 3,
		[3]string{"From", "Bob@Example.com", "Bob Smith"},
		[3]string{"To", owner, ""},
	)
	if err := store.NewAddressCache().Record(ctx, db, msgID); err != nil {
		t.Fatalf("Record: %v", err)
	}

	got, err := store.NewAddressCache().Suggest(ctx, db, owner, "bob", 10)
	if err != nil {
		t.Fatalf("Suggest: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("suggestions = %+v, want exactly the correspondent", got)
	}
	if got[0].Address != "bob@example.com" {
		t.Errorf("address = %q, want the lower-cased correspondent", got[0].Address)
	}
	if got[0].DisplayName != "Bob Smith" {
		t.Errorf("display name = %q, want the name the header carried", got[0].DisplayName)
	}
	if got[0].TotalCount != 1 || got[0].SentCount != 0 {
		t.Errorf("counts = %d total / %d sent, want 1 / 0 for received mail",
			got[0].TotalCount, got[0].SentCount)
	}
}

func TestAddressCacheRecordSentMailCountsUsage(t *testing.T) {
	db := testMigratedDB(t)
	owner := cacheOwner(t, db, "alice@example.com")
	ctx := context.Background()
	sent := seedFolder(t, db, owner, "Sent", `\Sent`)

	// Two messages the owner sent to the same person: one by special-use
	// folder, one that merely happens to be named Sent-like… the special_use
	// marks the folder, and the From header is the owner, not a suggestion.
	msgID := seedFiledMail(t, db, sent, 5,
		[3]string{"From", owner, "Alice"},
		[3]string{"To", "carol@example.com", "Carol"},
		[3]string{"Cc", "carol@example.com", ""},
	)
	if err := store.NewAddressCache().Record(ctx, db, msgID); err != nil {
		t.Fatalf("Record: %v", err)
	}
	older := seedFiledMail(t, db, seedFolder(t, db, owner, "Archive", ""), 40,
		[3]string{"From", "carol@example.com", "Carol"},
	)
	if err := store.NewAddressCache().Record(ctx, db, older); err != nil {
		t.Fatalf("Record: %v", err)
	}

	counters, err := store.NewAddressCache().Counters(ctx, db, owner, []string{"carol@example.com"})
	if err != nil {
		t.Fatalf("Counters: %v", err)
	}
	row, ok := counters["carol@example.com"]
	if !ok {
		t.Fatalf("no cache row for carol: %+v", counters)
	}
	// To and Cc in the same message are two appearances; the received message
	// adds a third. None of them is "sent" except the two in the Sent folder.
	if row.TotalCount != 3 {
		t.Errorf("total_count = %d, want 3", row.TotalCount)
	}
	if row.SentCount != 2 {
		t.Errorf("sent_count = %d, want 2 (To and Cc of the Sent message)", row.SentCount)
	}
	if row.DisplayName != "Carol" {
		t.Errorf("display_name = %q, want the first non-empty name", row.DisplayName)
	}
}

func TestAddressCacheRecordKeepsTheNewestNameAndDate(t *testing.T) {
	db := testMigratedDB(t)
	owner := cacheOwner(t, db, "alice@example.com")
	ctx := context.Background()
	inbox := seedFolder(t, db, owner, "INBOX", "")

	first := seedFiledMail(t, db, inbox, 10,
		[3]string{"From", "bob@example.com", "Old Name"},
	)
	if err := store.NewAddressCache().Record(ctx, db, first); err != nil {
		t.Fatalf("Record: %v", err)
	}
	// A later message with no name must not erase the name the cache holds;
	// the newest message that does carry one wins.
	blank := seedFiledMail(t, db, inbox, 5,
		[3]string{"From", "bob@example.com", ""},
	)
	if err := store.NewAddressCache().Record(ctx, db, blank); err != nil {
		t.Fatalf("Record: %v", err)
	}
	counters, err := store.NewAddressCache().Counters(ctx, db, owner, []string{"bob@example.com"})
	if err != nil {
		t.Fatalf("Counters: %v", err)
	}
	if counters["bob@example.com"].DisplayName != "Old Name" {
		t.Errorf("display_name = %q, want the name the older message carried",
			counters["bob@example.com"].DisplayName)
	}
	if counters["bob@example.com"].TotalCount != 2 {
		t.Errorf("total_count = %d, want 2", counters["bob@example.com"].TotalCount)
	}

	renamed := seedFiledMail(t, db, inbox, 1,
		[3]string{"From", "bob@example.com", "New Name"},
	)
	if err := store.NewAddressCache().Record(ctx, db, renamed); err != nil {
		t.Fatalf("Record: %v", err)
	}
	counters, err = store.NewAddressCache().Counters(ctx, db, owner, []string{"bob@example.com"})
	if err != nil {
		t.Fatalf("Counters: %v", err)
	}
	if counters["bob@example.com"].DisplayName != "New Name" {
		t.Errorf("display_name = %q, want the newest name", counters["bob@example.com"].DisplayName)
	}
}

func TestAddressCacheSuggestOrdersBySentUsage(t *testing.T) {
	db := testMigratedDB(t)
	owner := cacheOwner(t, db, "alice@example.com")
	ctx := context.Background()
	sent := seedFolder(t, db, owner, "Sent", `\Sent`)
	inbox := seedFolder(t, db, owner, "INBOX", "")

	// dave is written to often but only in received mail; carol is written to
	// rarely but in Sent. The composer asks for Sent usage first.
	for i := 0; i < 4; i++ {
		msgID := seedFiledMail(t, db, inbox, 30-i,
			[3]string{"From", "dave@example.com", "Dave"},
		)
		if err := store.NewAddressCache().Record(ctx, db, msgID); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	msgID := seedFiledMail(t, db, sent, 1,
		[3]string{"From", owner, ""},
		[3]string{"To", "carol@example.com", "Carol"},
	)
	if err := store.NewAddressCache().Record(ctx, db, msgID); err != nil {
		t.Fatalf("Record: %v", err)
	}

	got, err := store.NewAddressCache().Suggest(ctx, db, owner, "a", 10)
	if err != nil {
		t.Fatalf("Suggest: %v", err)
	}
	if len(got) < 2 {
		t.Fatalf("suggestions = %+v, want both correspondents", got)
	}
	if got[0].Address != "carol@example.com" {
		t.Errorf("first suggestion = %s (sent %d), want carol@example.com — most used in Sent first",
			got[0].Address, got[0].SentCount)
	}
	if got[0].SentCount != 1 || got[1].Address != "dave@example.com" {
		t.Errorf("ordering = %+v, want carol (1 sent) before dave (0 sent)", got)
	}
}

func TestAddressCacheSuggestMatchesNamesAndLocalParts(t *testing.T) {
	db := testMigratedDB(t)
	owner := cacheOwner(t, db, "alice@example.com")
	ctx := context.Background()
	inbox := seedFolder(t, db, owner, "INBOX", "")

	msgID := seedFiledMail(t, db, inbox, 2,
		[3]string{"From", "john.doe@example.test", "John Doe"},
		[3]string{"From", "jane@example.test", ""},
	)
	if err := store.NewAddressCache().Record(ctx, db, msgID); err != nil {
		t.Fatalf("Record: %v", err)
	}

	// A display name, in parts and whole.
	for query, want := range map[string]string{
		"john": "john.doe@example.test",
		"doe":  "john.doe@example.test", // the local part, not just the prefix
		"jane": "jane@example.test",
	} {
		got, err := store.NewAddressCache().Suggest(ctx, db, owner, query, 10)
		if err != nil {
			t.Fatalf("Suggest(%q): %v", query, err)
		}
		found := false
		for _, row := range got {
			if row.Address == want {
				found = true
			}
		}
		if !found {
			t.Errorf("Suggest(%q) = %+v, want %s among the results", query, got, want)
		}
	}

	// A percent sign in the query is a literal, not a wildcard.
	got, err := store.NewAddressCache().Suggest(ctx, db, owner, "%", 10)
	if err != nil {
		t.Fatalf("Suggest(%%): %v", err)
	}
	for _, row := range got {
		if row.Address == "john.doe@example.test" || row.Address == "jane@example.test" {
			t.Errorf("Suggest(%%) returned %s — the wildcard was not escaped", row.Address)
		}
	}

	// An empty query suggests nothing rather than everything.
	got, err = store.NewAddressCache().Suggest(ctx, db, owner, "  ", 10)
	if err != nil {
		t.Fatalf("Suggest(empty): %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Suggest(empty) = %+v, want nothing", got)
	}
}

func TestAddressCacheIsPerOwner(t *testing.T) {
	db := testMigratedDB(t)
	alice := cacheOwner(t, db, "alice@example.com")
	bob := cacheOwner(t, db, "bob@example.com")
	ctx := context.Background()
	inbox := seedFolder(t, db, alice, "INBOX", "")

	msgID := seedFiledMail(t, db, inbox, 1,
		[3]string{"From", "carol@example.com", "Carol"},
	)
	if err := store.NewAddressCache().Record(ctx, db, msgID); err != nil {
		t.Fatalf("Record: %v", err)
	}

	got, err := store.NewAddressCache().Suggest(ctx, db, bob, "carol", 10)
	if err != nil {
		t.Fatalf("Suggest: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("bob sees %+v, want nothing: the cache is alice's correspondence", got)
	}
}

// TestAddressCacheBackfillSQL mirrors the backfill statement of migration
// 0048: the same aggregation over the address rows the server has always
// kept, run here against mail filed after the migration so the figures can be
// asserted. If the migration and this statement drift, one of them is wrong.
func TestAddressCacheBackfillSQL(t *testing.T) {
	db := testMigratedDB(t)
	owner := cacheOwner(t, db, "alice@example.com")
	ctx := context.Background()
	sent := seedFolder(t, db, owner, "Sent", `\Sent`)
	inbox := seedFolder(t, db, owner, "INBOX", "")

	seedFiledMail(t, db, inbox, 9,
		[3]string{"From", "bob@example.com", "Bob Smith"},
	)
	seedFiledMail(t, db, sent, 4,
		[3]string{"From", owner, "Alice"},
		[3]string{"To", "bob@example.com", ""},
	)
	seedFiledMail(t, db, sent, 2,
		[3]string{"From", owner, ""},
		[3]string{"To", "bob@example.com", "Bob Smith"},
	)

	_, err := db.ExecContext(ctx, `
		INSERT INTO address_cache (owner, address, display_name, sent_count, total_count, last_used_at)
		SELECT b.owner,
		       lower(a.address),
		       COALESCE((array_agg(a.display_name ORDER BY a.header_name, a.position)
			             FILTER (WHERE btrim(a.display_name) <> ''))[1], ''),
		       count(*) FILTER (WHERE (b.special_use = '\Sent' OR b.name = 'Sent')
			                    AND lower(a.header_name) <> 'from')::integer,
		       count(*)::integer,
		       max(m.internal_date)
		FROM message_addresses a
		JOIN messages m  ON m.id = a.message_id
		JOIN mailboxes b ON b.id = m.mailbox_id
		WHERE btrim(a.address) <> ''
		  AND lower(a.address) <> lower(b.owner)
		GROUP BY b.owner, lower(a.address)
		ON CONFLICT (owner, address) DO NOTHING`)
	if err != nil {
		t.Fatalf("running the backfill statement: %v", err)
	}

	counters, err := store.NewAddressCache().Counters(ctx, db, owner, []string{"bob@example.com"})
	if err != nil {
		t.Fatalf("Counters: %v", err)
	}
	row, ok := counters["bob@example.com"]
	if !ok {
		t.Fatalf("backfill produced no row for bob: %+v", counters)
	}
	if row.TotalCount != 3 {
		t.Errorf("total_count = %d, want 3 (one received, two sent)", row.TotalCount)
	}
	if row.SentCount != 2 {
		t.Errorf("sent_count = %d, want 2 (the two Sent messages, From excluded)", row.SentCount)
	}
	if row.DisplayName != "Bob Smith" {
		t.Errorf("display_name = %q, want the non-empty name", row.DisplayName)
	}
}
