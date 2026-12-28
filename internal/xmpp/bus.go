package xmpp

import (
	"context"
	"encoding/json"

	"github.com/linchange/linchange/internal/cluster"
)

// topicMessage is the cluster event a routed message is published on. Every
// member's server delivers it to the streams it holds; the cluster framework
// guarantees the fan-out (direct member notifications for speed, the event
// table for durability).
const topicMessage = "xmpp.message"

// MessageEvent is one routed message as the cluster sees it.
type MessageEvent struct {
	From   string   `json:"from"`
	To     []string `json:"to,omitempty"`
	Room   string   `json:"room,omitempty"`
	Stanza string   `json:"stanza"`
	Sender string   `json:"sender"`
	Except string   `json:"except,omitempty"`
}

// publishMessage appends one routed message to the cluster event stream. A
// deployment without a cluster bus (a single instance) passes no bus and this
// is a no-op: local delivery already happened at route time.
func (s *Server) publishMessage(ctx context.Context, ev MessageEvent) {
	if s.cluster == nil {
		return
	}
	_ = s.cluster.Publish(ctx, topicMessage, ev)
}

// handleClusterMessage fans one cluster event out to the streams this instance
// holds. The cluster framework has already deduplicated it against the
// published copy and the polling path.
func (s *Server) handleClusterMessage(ctx context.Context, ev cluster.Event) {
	var msg MessageEvent
	if err := json.Unmarshal(ev.Payload, &msg); err != nil {
		s.log.Warn("xmpp: unreadable cluster message", "error", err)
		return
	}
	if msg.Room != "" {
		for _, occupant := range s.roomOccupants(msg.Room) {
			if occupant.addr == msg.Sender && occupant.resource == msg.Except {
				continue
			}
			s.sendStanza(occupant, msg.Stanza)
		}
		return
	}
	for _, address := range msg.To {
		for _, target := range s.localTargets(address, msg.Except) {
			if target.addr == msg.Sender {
				continue
			}
			s.sendStanza(target, msg.Stanza)
		}
	}
}

// sendStanza writes a routed stanza to one stream from outside its handler.
func (s *Server) sendStanza(c *client, stanzaXML string) {
	if stanzaXML == "" {
		return
	}
	c.sendTo(c.session, stanzaXML)
}
