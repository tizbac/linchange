package xmpp_test

import (
	"context"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/blobstore"
	"github.com/linchange/linchange/internal/cluster"
	"github.com/linchange/linchange/internal/testdb"
	"github.com/linchange/linchange/internal/xmpp"
	"log/slog"
)

func testServer(t *testing.T, db *sqlx.DB) *xmpp.Server {
	t.Helper()
	blobs, err := blobstore.Open(blobstore.Options{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("opening the blob store: %v", err)
	}
	srv, err := xmpp.New(xmpp.Options{
		DB:       db,
		Log:      slog.Default(),
		Domain:   "example.com",
		Verifier: mailauth.NewWithOptions(db, slog.Default(), nil, mailauth.Options{}),
		Blobs:    blobs,
	})
	if err != nil {
		t.Fatalf("building the xmpp server: %v", err)
	}
	return srv
}

func TestWebCredentialMintResolveRevoke(t *testing.T) {
	db := testdb.Migrated(t)
	srv := testServer(t, db)
	ctx := context.Background()

	// The credential only opens the door for an enabled account.
	_, err := db.ExecContext(ctx,
		`INSERT INTO users (address, source, address_local) VALUES ($1, 'local', 'alice')`,
		"alice@example.com")
	if err != nil {
		t.Fatalf("creating the user: %v", err)
	}

	token, err := srv.MintCredential(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("minting: %v", err)
	}
	if token == "" {
		t.Fatal("an empty credential was minted")
	}
	// The credential resolves to its address...
	if err := db.QueryRowContext(ctx,
		`SELECT address FROM xmpp_web_credentials WHERE address = $1`,
		"alice@example.com").Scan(new(string)); err != nil {
		t.Fatalf("the credential was not stored: %v", err)
	}
	// ...and the server accepts it at sign-in.
	if _, err := srv.Authenticate(ctx, "alice@example.com", token); err != nil {
		t.Fatalf("signing in with the web credential: %v", err)
	}
	// A wrong credential is refused.
	if _, err := srv.Authenticate(ctx, "alice@example.com", "not-the-credential"); err == nil {
		t.Fatal("a wrong credential was accepted")
	}
	// Revocation drops it.
	if err := srv.RevokeCredential(ctx, "alice@example.com"); err != nil {
		t.Fatalf("revoking: %v", err)
	}
	if _, err := srv.Authenticate(ctx, "alice@example.com", token); err == nil {
		t.Fatal("a revoked credential was still accepted")
	}
}

func TestRoomCreateAndOrgDefault(t *testing.T) {
	db := testdb.Migrated(t)
	srv := testServer(t, db)
	ctx := context.Background()

	room, err := srv.Rooms().Create(ctx, "example.com", "Team Chat", "alice@example.com")
	if err != nil {
		t.Fatalf("creating the room: %v", err)
	}
	if room.JID != "team-chat@conference.example.com" {
		t.Fatalf("the room jid is %q", room.JID)
	}
	aff, err := srv.Rooms().Membership(ctx, room.ID, "alice@example.com")
	if err != nil {
		t.Fatalf("loading the membership: %v", err)
	}
	if aff != xmpp.AffiliationOwner {
		t.Fatalf("the creator is %q, want owner", aff)
	}
	// The organization-wide room exists for every member of the domain.
	org, err := srv.Rooms().EnsureOrgDefaultRoom(ctx, "example.com", "alice@example.com")
	if err != nil {
		t.Fatalf("ensuring the organization room: %v", err)
	}
	if !org.OrgDefault {
		t.Fatal("the organization room is not marked org_default")
	}
	// A second call returns the same room.
	org2, err := srv.Rooms().EnsureOrgDefaultRoom(ctx, "example.com", "bob@example.com")
	if err != nil {
		t.Fatalf("ensuring the organization room again: %v", err)
	}
	if org.ID != org2.ID {
		t.Fatal("the organization room was created twice")
	}
	// Alice sees both rooms; an outsider of the domain sees the deployment's
	// default room, which every member belongs to, but none of the private
	// rooms.
	rooms, err := srv.Rooms().ListForAddress(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("listing rooms: %v", err)
	}
	if len(rooms) != 2 {
		t.Fatalf("alice sees %d rooms, want 2", len(rooms))
	}
	rooms, err = srv.Rooms().ListForAddress(ctx, "carol@other.org")
	if err != nil {
		t.Fatalf("listing rooms: %v", err)
	}
	if len(rooms) != 1 || !rooms[0].OrgDefault {
		t.Fatalf("carol sees %d rooms, want only the default one", len(rooms))
	}
	// Members can be added.
	if err := srv.Rooms().AddMember(ctx, room.ID, "bob@example.com", xmpp.AffiliationMember); err != nil {
		t.Fatalf("adding a member: %v", err)
	}
	members, err := srv.Rooms().Members(ctx, room.ID)
	if err != nil {
		t.Fatalf("listing members: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("the room has %d members, want 2", len(members))
	}
}

func TestMAMArchiveQuery(t *testing.T) {
	db := testdb.Migrated(t)
	srv := testServer(t, db)
	ctx := context.Background()

	stanza := `<message to='bob@example.com' type='chat'><body>hello</body></message>`
	if err := srv.Archive().Put(ctx, "alice@example.com", "bob@example.com", stanza); err != nil {
		t.Fatalf("archiving: %v", err)
	}
	if err := srv.Archive().Put(ctx, "alice@example.com", "bob@example.com", stanza); err != nil {
		t.Fatalf("archiving: %v", err)
	}
	messages, err := srv.Archive().Query(ctx, "alice@example.com", "bob@example.com", nil, nil, 50)
	if err != nil {
		t.Fatalf("querying: %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("the archive holds %d messages, want 2", len(messages))
	}
	// The counterpart separates conversations.
	messages, err = srv.Archive().Query(ctx, "alice@example.com", "carol@example.com", nil, nil, 50)
	if err != nil {
		t.Fatalf("querying: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("the wrong counterpart holds %d messages", len(messages))
	}
	// Time bounds page the archive.
	future := time.Now().Add(time.Hour)
	messages, err = srv.Archive().Query(ctx, "alice@example.com", "bob@example.com", &future, nil, 50)
	if err != nil {
		t.Fatalf("querying: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("a future bound returned %d messages", len(messages))
	}
}

// TestClusterPropagation checks the inter-instance framework the XMPP server
// rides on: two instances over one database, one publishing, the other picking
// the event up through the polling path (the direct notification path needs a
// reachable member URL, which this test does not stand up).
func TestClusterPropagation(t *testing.T) {
	db := testdb.Migrated(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const secret = "test-cluster-secret-key-0123456789"
	busA, err := cluster.New(db, cluster.Node{
		ID:      "a",
		Token:   secret,
		Members: []cluster.Member{{ID: "b", URL: "http://127.0.0.1:1"}},
	}, slog.Default())
	if err != nil {
		t.Fatalf("building bus a: %v", err)
	}
	busB, err := cluster.New(db, cluster.Node{
		ID:      "b",
		Token:   secret,
		Members: []cluster.Member{{ID: "a", URL: "http://127.0.0.1:1"}},
	}, slog.Default())
	if err != nil {
		t.Fatalf("building bus b: %v", err)
	}

	received := make(chan cluster.Event, 4)
	busB.Subscribe("xmpp.message", func(_ context.Context, ev cluster.Event) {
		received <- ev
	})
	go busA.Start(ctx)
	go busB.Start(ctx)
	// Give both polling loops time to read the event head before anything is
	// published: an instance starts from the newest row at boot, so a row
	// published before its head-read would be skipped by design.
	time.Sleep(500 * time.Millisecond)

	if err := busA.Publish(ctx, "xmpp.message", map[string]string{"stanza": "hello"}); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	select {
	case ev := <-received:
		if ev.Instance != "a" {
			t.Fatalf("the event came from %q, want a", ev.Instance)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second instance never received the event")
	}
	// The publishing instance dispatches to its own subscribers exactly once:
	// at publish time, and not a second time through the polling path.
	self := make(chan cluster.Event, 4)
	busA.Subscribe("xmpp.message", func(_ context.Context, ev cluster.Event) { self <- ev })
	if err := busA.Publish(ctx, "xmpp.message", map[string]string{"stanza": "again"}); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	select {
	case <-self:
	case <-time.After(time.Second):
		t.Fatal("the publisher's own subscriber never saw the event")
	}
	select {
	case <-self:
		t.Fatal("the publisher received its own event twice")
	case <-time.After(700 * time.Millisecond):
	}
}

// TestSingleNodeIsInert is the compatibility guarantee: a deployment that
// configures no members never touches the event table and never polls.
func TestSingleNodeIsInert(t *testing.T) {
	db := testdb.Migrated(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	bus, err := cluster.New(db, cluster.Node{ID: "solo"}, slog.Default())
	if err != nil {
		t.Fatalf("building the bus: %v", err)
	}
	got := make(chan cluster.Event, 4)
	bus.Subscribe("xmpp.message", func(_ context.Context, ev cluster.Event) { got <- ev })
	go bus.Start(ctx)

	if err := bus.Publish(ctx, "xmpp.message", map[string]string{"stanza": "local"}); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("the local subscriber never saw the event")
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cluster_events`).Scan(&n); err != nil {
		t.Fatalf("counting events: %v", err)
	}
	if n != 0 {
		t.Fatalf("a single-node deployment wrote %d event rows", n)
	}
}
