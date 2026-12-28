// Package cluster is linchange's inter-instance sync framework.
//
// A deployment can run several linchange instances over one database (the
// members the cluster config names). Features that live in one process and
// must be seen by the others - routed XMPP messages today, SFU stream
// placement tomorrow - publish events here.
//
// Two paths carry an event, and neither trusts the other:
//
//   - connectivity: every member is notified directly over HTTP as soon as an
//     event is published, so a running cluster sees events immediately;
//   - database: the event is also appended to cluster_events, and every
//     instance polls that table for rows it has not dispatched yet. A member
//     that was down, unreachable or added mid-flight catches up from the
//     table instead of missing history.
//
// The database path is plain SQL on purpose. PostgreSQL LISTEN/NOTIFY was
// considered and rejected: notifications stay on the server that processed
// them, so a cluster whose pooler, replica or primary differs from the
// listener never sees them, and a pooled deployment cannot listen at all.
//
// Delivery is exactly-once per instance in the common case: the dispatch
// cursor and a bounded seen-set make a pushed event and its polled row the
// same event once. An instance never dispatches its own events; whoever
// published an event delivers locally at publish time.
package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"
)

const (
	// pollInterval is how often an instance looks for events it missed.
	pollInterval = 300 * time.Millisecond
	// pollBatch bounds one poll.
	pollBatch = 200
	// notifyTimeout bounds one direct member notification.
	notifyTimeout = 2 * time.Second
	// seenLimit bounds the dispatch dedup set.
	seenLimit = 10_000
	// retainAge is how long dispatched events stay in the table for a member
	// that was down and catches up later.
	retainAge = time.Hour
	// pruneEvery bounds how often the table is cleaned.
	pruneEvery = time.Minute
)

// Member is one other instance of the cluster.
type Member struct {
	ID  string `yaml:"id" json:"id"`
	URL string `yaml:"url" json:"url"`
}

// Node names this instance in the cluster.
type Node struct {
	ID      string   `yaml:"node" json:"node"`
	Members []Member `yaml:"members" json:"members"`
	// Token is the shared secret members present to each other's notify
	// endpoint. Empty means the member URLs are private and unauthenticated;
	// a deployment that exposes them sets one.
	Token string `yaml:"token" json:"-"`
}

// Event is one published message.
type Event struct {
	ID       int64           `json:"id,omitempty" db:"id"`
	Instance string          `json:"instance" db:"instance"`
	Topic    string          `json:"topic" db:"topic"`
	Payload  json.RawMessage `json:"payload" db:"payload"`
	Created  time.Time       `json:"created_at" db:"created_at"`
}

// Handler consumes one event of a topic.
type Handler func(ctx context.Context, ev Event)

// Bus publishes and subscribes cluster events.
type Bus struct {
	db     *sqlx.DB
	log    *slog.Logger
	node   Node
	client *http.Client

	mu         sync.Mutex
	handlers   map[string][]Handler
	lastID     int64
	seen       map[int64]struct{}
	seenOrder  []int64
	pruneAt    time.Time
	dispatched chan Event
}

// New opens the bus. node.ID names this instance; members are the other
// instances to notify directly. A deployment that names members must also set
// the shared cluster secret: the link is authenticated and encrypted with it.
func New(db *sqlx.DB, node Node, log *slog.Logger) (*Bus, error) {
	if node.ID == "" {
		node.ID = defaultNodeID()
	}
	if len(node.Members) > 0 && node.Token == "" {
		return nil, fmt.Errorf("cluster: members are configured but no cluster secret is set")
	}
	if node.Token != "" && len(node.Token) < 16 {
		return nil, fmt.Errorf("cluster: the cluster secret is too short")
	}
	return &Bus{
		db:       db,
		log:      log,
		node:     node,
		client:   &http.Client{Timeout: notifyTimeout},
		handlers: map[string][]Handler{},
		seen:     map[int64]struct{}{},
	}, nil
}

func defaultNodeID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "linchange"
	}
	return host
}

// Subscribe registers a topic handler. Handlers run on the dispatch goroutine,
// one event at a time: keep them short or hand the work to a worker.
func (b *Bus) Subscribe(topic string, h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[topic] = append(b.handlers[topic], h)
}

// NodeID is this instance's name in the cluster.
func (b *Bus) NodeID() string { return b.node.ID }

// Members are the other instances of the cluster.
func (b *Bus) Members() []Member { return append([]Member(nil), b.node.Members...) }

// Secret is the cluster's shared link key, empty on a single-node deployment.
func (b *Bus) Secret() string { return b.node.Token }

// Publish appends one event and notifies the other members directly.
//
// A deployment without members (the single-node case) never touches the event
// table: the event is dispatched to this process's subscribers and that is
// the whole of it. The table only exists to carry events between instances,
// so a one-instance deployment pays nothing for it.
func (b *Bus) Publish(ctx context.Context, topic string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("cluster: encoding %s: %w", topic, err)
	}
	if len(b.node.Members) == 0 {
		b.dispatch(ctx, Event{Instance: b.node.ID, Topic: topic, Payload: raw})
		return nil
	}
	var id int64
	err = b.db.QueryRowxContext(ctx, `
		INSERT INTO cluster_events (instance, topic, payload)
		VALUES ($1, $2, $3::jsonb) RETURNING id`, b.node.ID, topic, string(raw)).Scan(&id)
	if err != nil {
		return fmt.Errorf("cluster: appending the event: %w", err)
	}
	ev := Event{ID: id, Instance: b.node.ID, Topic: topic, Payload: raw}
	// The publishing instance dispatches its own subscribers without waiting
	// for the notify round trip; the members get the push below.
	b.dispatch(ctx, ev)
	go b.notifyMembers(ev)
	return nil
}

// notifyMembers pushes one sealed event to every other member. A member that
// does not answer is not an error: the polling path delivers to it later.
func (b *Bus) notifyMembers(ev Event) {
	body, err := sealEvent(b.node.Token, ev)
	if err != nil {
		b.log.Warn("cluster: an event could not be sealed", "error", err)
		return
	}
	for _, member := range b.node.Members {
		if member.ID == b.node.ID || member.URL == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			member.URL+NotifyPath, bytes.NewReader(body))
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := b.client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode >= 300 {
				b.log.Warn("cluster: member rejected a notification", "member", member.ID, "status", resp.StatusCode)
			}
		} else {
			b.log.Debug("cluster: member not notified", "member", member.ID, "error", err)
		}
		cancel()
	}
}

// NotifyPath is the endpoint members push sealed notifications to.
const NotifyPath = "/api/cluster/events"

// Handler serves the direct member notifications: the envelope is verified and
// decrypted before anything is dispatched.
func (b *Bus) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "the event could not be read", http.StatusBadRequest)
			return
		}
		ev, err := openEvent(b.node.Token, body)
		if err != nil {
			b.log.Warn("cluster: a notification was refused", "error", err)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if ev.Instance == b.node.ID {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		b.dispatch(r.Context(), ev)
		w.WriteHeader(http.StatusAccepted)
	})
}

// Start runs the polling path and the retention prune until ctx is done.
// A deployment without members has nothing to catch up on and nothing to
// prune: single-node stays exactly as quiet as it was before the cluster
// existed.
func (b *Bus) Start(ctx context.Context) {
	if len(b.node.Members) == 0 {
		return
	}
	if err := b.db.QueryRowxContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM cluster_events`).Scan(&b.lastID); err != nil {
		b.log.Error("cluster: reading the event head", "error", err)
	}
	go b.prune(ctx)
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := b.pollOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			b.log.Warn("cluster: event poll failed", "error", err)
		}
	}
}

func (b *Bus) pollOnce(ctx context.Context) error {
	rows, err := b.db.QueryxContext(ctx, `
		SELECT id, instance, topic, payload::text, created_at FROM cluster_events
		WHERE id > $1 ORDER BY id LIMIT $2`, b.lastID, pollBatch)
	if err != nil {
		return fmt.Errorf("cluster: polling events: %w", err)
	}
	defer rows.Close()
	var last int64
	for rows.Next() {
		var (
			ev  Event
			raw string
		)
		if err := rows.Scan(&ev.ID, &ev.Instance, &ev.Topic, &raw, &ev.Created); err != nil {
			return fmt.Errorf("cluster: scanning an event: %w", err)
		}
		if last < ev.ID {
			last = ev.ID
		}
		if ev.Instance == b.node.ID {
			continue
		}
		ev.Payload = json.RawMessage(raw)
		b.dispatch(ctx, ev)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("cluster: polling events: %w", err)
	}
	if last > b.lastID {
		b.lastID = last
	}
	return nil
}

// dispatch hands one event to its topic's handlers, once per instance.
func (b *Bus) dispatch(ctx context.Context, ev Event) {
	b.mu.Lock()
	if _, dup := b.seen[ev.ID]; dup {
		b.mu.Unlock()
		return
	}
	b.seen[ev.ID] = struct{}{}
	b.seenOrder = append(b.seenOrder, ev.ID)
	if len(b.seenOrder) > seenLimit {
		drop := b.seenOrder[:len(b.seenOrder)-seenLimit]
		b.seenOrder = b.seenOrder[len(b.seenOrder)-seenLimit:]
		for _, id := range drop {
			delete(b.seen, id)
		}
	}
	if ev.ID > b.lastID {
		b.lastID = ev.ID
	}
	handlers := append([]Handler(nil), b.handlers[ev.Topic]...)
	b.mu.Unlock()
	for _, h := range handlers {
		h(ctx, ev)
	}
}

// prune keeps the event table bounded: dispatched events live for a hour so
// a member that was down can catch up, and then go.
func (b *Bus) prune(ctx context.Context) {
	ticker := time.NewTicker(pruneEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if _, err := b.db.ExecContext(ctx, `
			DELETE FROM cluster_events WHERE created_at < now() - ($1 || ' seconds')::interval`,
			fmt.Sprintf("%d", int(retainAge.Seconds()))); err != nil {
			b.log.Warn("cluster: pruning events failed", "error", err)
		}
	}
}
