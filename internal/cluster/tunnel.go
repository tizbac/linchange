package cluster

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// The media tunnel carries SFU stream data between cluster instances: when a
// call's participants sit on different members, the publisher's RTP travels
// member-to-member over these links and the receiving member's SFU injects it
// for its own subscribers.
//
// The links are node-to-node in the spirit of the IRC server links the cluster
// framework follows: authenticated with the deployment's static cluster secret
// (an HMAC over the instance name and a timestamp, never the secret itself on
// the wire) and kept as persistent connections, because media is a stream, not
// a request. A member that is down is simply not connected; the SFU's own
// reconciliation retries when it comes back.
const (
	// MediaPath is the WebSocket endpoint members carry media on.
	MediaPath = "/api/cluster/media"
	// mediaHeaderInstance and mediaHeaderSig authenticate a link.
	mediaHeaderInstance = "X-Linchange-Cluster-Instance"
	mediaHeaderSig      = "X-Linchange-Cluster-Sig"
	mediaHeaderTime     = "X-Linchange-Cluster-Time"
	// mediaDialTimeout bounds one link dial.
	mediaDialTimeout = 5 * time.Second
	// mediaReconnectMin/Max bound the link reconnect backoff.
	mediaReconnectMin = time.Second
	mediaReconnectMax = 15 * time.Second
)

// RTPDeliver receives one RTP packet of a relayed stream.
type RTPDeliver func(room, member string, pkt []byte)

// Tunnel is the member-to-member media link layer.
type Tunnel struct {
	bus   *Bus
	log   *slog.Logger
	onRTP RTPDeliver

	mu    sync.Mutex
	conns map[string]*mediaConn // member id -> live link
}

// mediaConn is one live link to a member.
type mediaConn struct {
	member string
	conn   *websocket.Conn

	sendMu sync.Mutex
	closed bool
}

// NewTunnel opens the media link layer for a cluster. A single-node deployment
// (no members) gets a tunnel that never dials and never serves.
func NewTunnel(bus *Bus, log *slog.Logger) *Tunnel {
	if log == nil {
		log = slog.Default()
	}
	return &Tunnel{
		bus:   bus,
		log:   log,
		conns: map[string]*mediaConn{},
	}
}

// OnRTP registers the callback that receives relayed stream data.
func (t *Tunnel) OnRTP(fn RTPDeliver) { t.onRTP = fn }

// Handler serves the media links other members dial. The link is authenticated
// with the cluster secret before a single media byte is accepted.
func (t *Tunnel) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !t.authenticate(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		instance := r.Header.Get(mediaHeaderInstance)
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OriginPatterns: []string{"*"},
		})
		if err != nil {
			t.log.Warn("cluster: media accept failed", "error", err)
			return
		}
		t.log.Info("cluster: media link accepted", "member", instance)
		t.serveLink(r.Context(), instance, conn)
	})
}

// authenticate checks the link's HMAC against the cluster secret.
func (t *Tunnel) authenticate(r *http.Request) bool {
	secret := t.bus.Secret()
	if secret == "" {
		return false
	}
	instance := r.Header.Get(mediaHeaderInstance)
	sig := r.Header.Get(mediaHeaderSig)
	timeHeader := r.Header.Get(mediaHeaderTime)
	if instance == "" || sig == "" || timeHeader == "" {
		return false
	}
	ts, err := time.Parse(time.RFC3339, timeHeader)
	if err != nil {
		return false
	}
	if d := time.Since(ts); d > notifyDrift || d < -notifyDrift {
		return false
	}
	want := string(mediaSignature(secret, instance, ts))
	if subtle.ConstantTimeCompare([]byte(want), []byte(sig)) != 1 {
		return false
	}
	return true
}

// mediaSignature is the HMAC a link presents: the secret never travels.
func mediaSignature(secret, instance string, ts time.Time) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s\x00%d", instance, ts.Unix())
	sum := mac.Sum(nil)
	out := make([]byte, hex.EncodedLen(len(sum)))
	hex.Encode(out, sum)
	return out
}

// serveLink reads one member's media link until it closes.
func (t *Tunnel) serveLink(ctx context.Context, member string, conn *websocket.Conn) {
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil && websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.log.Debug("cluster: media link closed", "member", member, "error", err)
			}
			return
		}
		if typ != websocket.MessageBinary || t.onRTP == nil || len(data) < 4 {
			continue
		}
		// Every media message is [u16 room length][u16 member length][RTP].
		roomLen := int(binary.BigEndian.Uint16(data[:2]))
		memberLen := int(binary.BigEndian.Uint16(data[2:4]))
		if len(data) < 4+roomLen+memberLen {
			continue
		}
		room := string(data[4 : 4+roomLen])
		peer := string(data[4+roomLen : 4+roomLen+memberLen])
		pkt := make([]byte, len(data)-4-roomLen-memberLen)
		copy(pkt, data[4+roomLen+memberLen:])
		t.onRTP(room, peer, pkt)
	}
}

// Start dials every member and keeps the links up until ctx is done.
func (t *Tunnel) Start(ctx context.Context) {
	members := t.bus.Members()
	if len(members) == 0 {
		return
	}
	for _, m := range members {
		if m.ID == t.bus.NodeID() || m.URL == "" {
			continue
		}
		go t.keepLink(ctx, m)
	}
}

// keepLink dials one member and reconnects with a bounded backoff.
func (t *Tunnel) keepLink(ctx context.Context, m Member) {
	backoff := mediaReconnectMin
	for {
		if ctx.Err() != nil {
			return
		}
		err := t.dialOnce(ctx, m)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			t.log.Debug("cluster: media link failed", "member", m.ID, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > mediaReconnectMax {
			backoff = mediaReconnectMax
		}
	}
}

func (t *Tunnel) dialOnce(ctx context.Context, m Member) error {
	url := strings.TrimSuffix(m.URL, "/") + MediaPath
	// Member URLs are the members' HTTP addresses; the media link is a
	// WebSocket, so the scheme follows the URL's.
	url = strings.Replace(url, "https://", "wss://", 1)
	url = strings.Replace(url, "http://", "ws://", 1)
	dialCtx, cancel := context.WithTimeout(ctx, mediaDialTimeout)
	defer cancel()
	secret := t.bus.Secret()
	now := time.Now()
	header := http.Header{}
	header.Set(mediaHeaderInstance, t.bus.NodeID())
	header.Set(mediaHeaderTime, now.UTC().Format(time.RFC3339))
	header.Set(mediaHeaderSig, string(mediaSignature(secret, t.bus.NodeID(), now)))
	conn, _, err := websocket.Dial(dialCtx, url, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		return err
	}
	mc := &mediaConn{member: m.ID, conn: conn}
	t.mu.Lock()
	t.conns[m.ID] = mc
	t.mu.Unlock()
	t.log.Info("cluster: media link up", "member", m.ID)
	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		t.mu.Lock()
		if t.conns[m.ID] == mc {
			delete(t.conns, m.ID)
		}
		t.mu.Unlock()
	}()
	// The inbound direction: this member relaying to us.
	return t.readLoop(ctx, mc)
}

func (t *Tunnel) readLoop(ctx context.Context, mc *mediaConn) error {
	for {
		typ, data, err := mc.conn.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageBinary || t.onRTP == nil || len(data) < 4 {
			continue
		}
		roomLen := int(binary.BigEndian.Uint16(data[:2]))
		memberLen := int(binary.BigEndian.Uint16(data[2:4]))
		if len(data) < 4+roomLen+memberLen {
			continue
		}
		room := string(data[4 : 4+roomLen])
		peer := string(data[4+roomLen : 4+roomLen+memberLen])
		pkt := make([]byte, len(data)-4-roomLen-memberLen)
		copy(pkt, data[4+roomLen+memberLen:])
		t.onRTP(room, peer, pkt)
	}
}

// SendRTP writes one RTP packet of a relayed stream to a member. A member with
// no live link drops it: the SFU's reconciliation restarts the relay when the
// link returns.
func (t *Tunnel) SendRTP(member, room, peer string, pkt []byte) error {
	t.mu.Lock()
	mc := t.conns[member]
	t.mu.Unlock()
	if mc == nil {
		return errors.New("cluster: no media link to that member")
	}
	frame := make([]byte, 4+len(room)+len(peer)+len(pkt))
	binary.BigEndian.PutUint16(frame[:2], uint16(len(room)))
	binary.BigEndian.PutUint16(frame[2:4], uint16(len(peer)))
	copy(frame[4:], room)
	copy(frame[4+len(room):], peer)
	copy(frame[4+len(room)+len(peer):], pkt)
	mc.sendMu.Lock()
	defer mc.sendMu.Unlock()
	if mc.closed {
		return errors.New("cluster: the media link is closed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), mediaDialTimeout)
	defer cancel()
	return mc.conn.Write(ctx, websocket.MessageBinary, frame)
}

// Close drops every link.
func (t *Tunnel) Close() {
	t.mu.Lock()
	conns := t.conns
	t.conns = map[string]*mediaConn{}
	t.mu.Unlock()
	for _, mc := range conns {
		mc.sendMu.Lock()
		mc.closed = true
		mc.sendMu.Unlock()
		_ = mc.conn.Close(websocket.StatusNormalClosure, "")
	}
}
