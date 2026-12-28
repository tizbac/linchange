package cluster_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"log/slog"

	"github.com/linchange/linchange/internal/cluster"
	"github.com/linchange/linchange/internal/testdb"
)

// TestTunnelRelaysRTP stands two members up over real WebSocket links and
// checks that stream data published by one arrives at the other, framed and
// authenticated the way the SFU's relays send it.
func TestTunnelRelaysRTP(t *testing.T) {
	db := testdb.Migrated(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.Default()

	const secret = "test-cluster-media-secret-0123456789"

	newBus := func(id, otherID, otherURL string) *cluster.Bus {
		bus, err := cluster.New(db, cluster.Node{
			ID:      id,
			Token:   secret,
			Members: []cluster.Member{{ID: otherID, URL: otherURL}},
		}, log)
		if err != nil {
			t.Fatalf("building bus %s: %v", id, err)
		}
		return bus
	}

	// The server placeholder URL is rewritten once the test server is up; the
	// bus only reads member URLs when it dials, so build b's bus after.
	mux := http.NewServeMux()
	srv := httptest.NewUnstartedServer(mux)
	t.Cleanup(srv.Close)

	busB := newBus("b", "a", "http://unused")
	tunnelB := cluster.NewTunnel(busB, log)
	received := make(chan struct {
		room, member string
		pkt          []byte
	}, 8)
	tunnelB.OnRTP(func(room, member string, pkt []byte) {
		received <- struct {
			room, member string
			pkt          []byte
		}{room, member, pkt}
	})
	// b only serves: its link endpoint is the test server, and it never dials.
	mux.Handle(cluster.MediaPath, tunnelB.Handler())
	srv.Start()
	// The URL only exists once the server is listening.
	serverURL := srv.URL

	busA := newBus("a", "b", serverURL)
	tunnelA := cluster.NewTunnel(busA, log)
	go tunnelA.Start(ctx)
	_ = busB // b's bus is only its identity here; b serves, a dials.

	// Wait for the link, then send one framed RTP packet.
	pkt := []byte{0x80, 0x60, 0x00, 0x01, 0xde, 0xad, 0xbe, 0xef}
	deadline := time.Now().Add(5 * time.Second)
	var err error
	for time.Now().Before(deadline) {
		err = tunnelA.SendRTP("b", "room-1", "alice", pkt)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("sending the relayed packet: %v", err)
	}
	select {
	case got := <-received:
		if got.room != "room-1" || got.member != "alice" {
			t.Fatalf("the packet arrived for %q/%q, want room-1/alice", got.room, got.member)
		}
		if len(got.pkt) != len(pkt) {
			t.Fatalf("the packet arrived with %d bytes, want %d", len(got.pkt), len(pkt))
		}
		for i := range pkt {
			if got.pkt[i] != pkt[i] {
				t.Fatal("the packet arrived altered")
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relayed packet never arrived")
	}
}

// TestTunnelRefusesUnsigned checks that a link without the cluster secret's
// signature is refused: the media tunnel is node-to-node and authenticated.
func TestTunnelRefusesUnsigned(t *testing.T) {
	db := testdb.Migrated(t)
	log := slog.Default()
	bus, err := cluster.New(db, cluster.Node{
		ID:      "solo",
		Token:   "test-cluster-media-secret-0123456789",
		Members: []cluster.Member{{ID: "other", URL: "http://unused"}},
	}, log)
	if err != nil {
		t.Fatalf("building the bus: %v", err)
	}
	tunnel := cluster.NewTunnel(bus, log)
	srv := httptest.NewServer(tunnel.Handler())
	t.Cleanup(srv.Close)

	resp, err := http.Post(srv.URL+cluster.MediaPath, "application/octet-stream", nil)
	if err != nil {
		t.Fatalf("posting: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("an unsigned link was answered with %d, want 403", resp.StatusCode)
	}
}
