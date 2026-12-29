package sfu

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"github.com/linchange/linchange/internal/cluster"
)

// The cluster integration lets a call's participants sit on different
// linchange instances. Each instance runs its own SFU for the browsers it
// holds; the instances learn about each other's streams over the cluster event
// bus and move the stream data itself over the member-to-member media tunnel.
//
// The flow for a stream published by M on instance X and watched by N on
// instance Y:
//
//  1. X announces the stream on the bus ("source": room, key, member, codec).
//  2. Y records it as a remote source and lists it to its clients, so N can
//     subscribe to it by name.
//  3. When N subscribes, Y creates a virtual source for the stream and asks
//     X for a relay ("relay-start", naming Y).
//  4. X adds Y to the stream's relay targets; every packet the stream's read
//     loop forwards is also written to Y over the media tunnel.
//  5. Y's tunnel handler feeds each packet into the virtual source's sinks,
//     which is the same path a local stream takes: MID rewrite, then the
//     subscriber's track.
//  6. When the last watcher leaves (or M's stream ends), Y stops the relay and
//     X drops Y from the targets.
//
// A single-instance deployment configures no bus and none of this runs: the
// SFU behaves exactly as it did before.

// topicSfu is the cluster topic the media router publishes on.
const topicSfu = "sfu"

// MediaEvent is one stream or relay change as the cluster sees it.
type MediaEvent struct {
	// Action is "source", "gone", "relay-start", "relay-stop", "speaking" or
	// "keyframe".
	Action string `json:"action"`
	Room   string `json:"room"`
	// Key names the stream: the member for a camera, "member:screen" for a
	// share, "member:audio" for the microphone.
	Key       string `json:"key"`
	Member    string `json:"member"`
	Codec     string `json:"codec,omitempty"`
	ClockRate int    `json:"clockRate,omitempty"`
	// Target is the instance a relay-start or relay-stop names: the one whose
	// watchers need the stream (or no longer do).
	Target string `json:"target,omitempty"`
	// Speaking is the member's talk state on a "speaking" event: a watcher
	// instance gates a relayed microphone by it, exactly as it gates its own.
	Speaking *bool `json:"speaking,omitempty"`
}

// remoteSource is a stream another instance is publishing.
type remoteSource struct {
	member    string
	instance  string
	codec     string
	clockRate int
	screen    bool
	audio     bool
}

// clusterState is the part of the Manager the cluster integration owns. It is
// nil on a single-instance deployment.
type clusterState struct {
	bus    *cluster.Bus
	tunnel *cluster.Tunnel
	node   string

	mu sync.Mutex
	// remote maps room -> key -> the stream another instance publishes.
	remote map[string]map[string]remoteSource
	// relayStarted maps "room\x00key" to true while a relay for that stream is
	// running, so start and stop are published once per change.
	relayStarted map[string]bool
}

func relayKey(room, key string) string { return room + "\x00" + key }

// initCluster wires the bus subscriptions and the tunnel callback. It is called
// from New when a bus is configured.
func (m *Manager) initCluster(bus *cluster.Bus, tunnel *cluster.Tunnel) {
	cs := &clusterState{
		bus:          bus,
		tunnel:       tunnel,
		node:         bus.NodeID(),
		remote:       map[string]map[string]remoteSource{},
		relayStarted: map[string]bool{},
	}
	m.cluster = cs
	if tunnel != nil {
		tunnel.OnRTP(func(room, key string, pkt []byte) {
			m.handleRelayRTP(room, key, pkt)
		})
	}
	bus.Subscribe(topicSfu, m.handleMediaEvent)
}

// handleMediaEvent routes one cluster event about streams.
func (m *Manager) handleMediaEvent(ctx context.Context, ev cluster.Event) {
	var me MediaEvent
	if err := json.Unmarshal(ev.Payload, &me); err != nil {
		m.log.Warn("sfu: unreadable media event", "error", err)
		return
	}
	switch me.Action {
	case "source":
		m.noteRemoteSource(ev.Instance, me)
	case "gone":
		m.dropRemoteSource(me.Room, me.Key)
	case "relay-start":
		m.handleRelayStart(me)
	case "relay-stop":
		m.handleRelayStop(me)
	case "speaking":
		m.noteRemoteSpeaking(ev.Instance, me)
	case "keyframe":
		m.handleKeyframeRequest(me)
	}
}

// handleKeyframeRequest asks a local stream for a fresh keyframe: a watcher on
// another instance just started a relay for the stream, and it can only decode
// from a keyframe onward — the relay began after the last one was produced.
func (m *Manager) handleKeyframeRequest(me MediaEvent) {
	if me.Target != m.cluster.node {
		return
	}
	m.mu.Lock()
	r := m.rooms[me.Room]
	var src *source
	if r != nil {
		src = r.sources[me.Key]
	}
	m.mu.Unlock()
	if src == nil || src.pc == nil || src.track == nil {
		return
	}
	// The publisher's encoder can race the request, as it does for a local
	// subscriber: ask more than once, as addSourceToParticipant does.
	pc, ssrc := src.pc, uint32(src.track.SSRC())
	go func() {
		for attempt := 0; attempt < 10; attempt++ {
			if err := pc.WriteRTCP([]rtcp.Packet{
				&rtcp.PictureLossIndication{MediaSSRC: ssrc},
			}); err != nil {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
}

// noteRemoteSpeaking records another instance's speaker in the local room's
// talk list: a relayed microphone is gated by it exactly as a local one is,
// and the ten-speaker cap counts everybody, wherever they sit.
func (m *Manager) noteRemoteSpeaking(instance string, me MediaEvent) {
	if instance == m.cluster.node || me.Speaking == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rooms[me.Room]
	if r == nil {
		return
	}
	if *me.Speaking {
		r.allowed[me.Member] = true
	} else {
		delete(r.allowed, me.Member)
	}
}

// noteRemoteSource records a stream another instance is publishing. The
// publishing instance sees its own event too and ignores it: the stream is
// local there.
func (m *Manager) noteRemoteSource(instance string, me MediaEvent) {
	if instance == m.cluster.node {
		return
	}
	m.mu.Lock()
	r := m.rooms[me.Room]
	local := r != nil && r.sources[me.Key] != nil
	m.mu.Unlock()
	if local {
		return
	}
	m.cluster.mu.Lock()
	byRoom := m.cluster.remote[me.Room]
	if byRoom == nil {
		byRoom = map[string]remoteSource{}
		m.cluster.remote[me.Room] = byRoom
	}
	byRoom[me.Key] = remoteSource{
		member:    me.Member,
		instance:  instance,
		codec:     me.Codec,
		clockRate: me.ClockRate,
		screen:    strings.HasSuffix(me.Key, ":screen"),
		audio:     strings.HasSuffix(me.Key, ":audio"),
	}
	m.cluster.mu.Unlock()

	// The clients of this instance learn of the stream from the list this
	// sends them. The room may not exist here yet — nobody on this instance
	// has joined — in which case there is nobody to tell, and a joiner's own
	// list carries the stream from then on.
	m.mu.Lock()
	r = m.rooms[me.Room]
	m.mu.Unlock()
	if r != nil {
		m.broadcastSources(r)
	}
}

// dropRemoteSource removes a stream that ended on another instance, along with
// any virtual source and relay it had here.
func (m *Manager) dropRemoteSource(room, key string) {
	m.cluster.mu.Lock()
	if byRoom := m.cluster.remote[room]; byRoom != nil {
		delete(byRoom, key)
	}
	started := m.cluster.relayStarted[relayKey(room, key)]
	delete(m.cluster.relayStarted, relayKey(room, key))
	m.cluster.mu.Unlock()

	m.mu.Lock()
	r := m.rooms[room]
	if r != nil {
		if src := r.sources[key]; src != nil && src.track == nil {
			src.close()
			delete(r.sources, key)
		}
	}
	m.mu.Unlock()
	if started {
		m.publishMedia(MediaEvent{Action: "relay-stop", Room: room, Key: key, Target: m.cluster.node})
	}
	// Watchers of the removed stream are reconciled onto what is left.
	m.mu.Lock()
	if r != nil {
		for _, p := range r.participants {
			m.reconcileVideo(r, p)
		}
	}
	m.mu.Unlock()
	// The clients' lists lose the stream with it, so they stop expecting it
	// and drop any tile it gave them.
	if r != nil {
		m.broadcastSources(r)
	}
}

// remoteSourceInfo returns the stream another instance publishes under key, if
// any.
func (m *Manager) remoteSourceInfo(room, key string) (remoteSource, bool) {
	m.cluster.mu.Lock()
	defer m.cluster.mu.Unlock()
	rs, ok := m.cluster.remote[room][key]
	return rs, ok
}

// ensureVirtualSource creates the local stand-in for a remote stream so
// subscriptions and sinks work against it exactly as they do a local one. It
// has no track and no read loop: the media tunnel feeds its sinks. The caller
// holds the manager's lock.
func (m *Manager) ensureVirtualSource(room, key string) *source {
	rs, ok := m.remoteSourceInfo(room, key)
	if !ok {
		return nil
	}
	r := m.rooms[room]
	if r == nil {
		return nil
	}
	if src := r.sources[key]; src != nil {
		return src
	}
	capability := webrtc.RTPCodecCapability{
		MimeType:  rs.codec,
		ClockRate: uint32(rs.clockRate),
	}
	if capability.MimeType == "" {
		capability.MimeType = "video/VP8"
	}
	if capability.ClockRate == 0 {
		capability.ClockRate = 90000
	}
	src := &source{
		key:     key,
		member:  rs.member,
		screen:  rs.screen,
		audio:   rs.audio,
		codec:   capability,
		manager: m,
		room:    r,
		sinks:   make(map[string]*sink),
	}
	r.sources[key] = src
	return src
}

// handleRelayStart adds the requesting instance to a local stream's relay
// targets: from then on, every packet the stream forwards also travels to that
// instance over the media tunnel. The event names the watcher, so an event
// naming this instance is its own: its sinks are already fed directly.
func (m *Manager) handleRelayStart(me MediaEvent) {
	if me.Target == m.cluster.node {
		return
	}
	m.mu.Lock()
	r := m.rooms[me.Room]
	var src *source
	if r != nil {
		src = r.sources[me.Key]
	}
	if src != nil {
		src.mu.Lock()
		if src.relayTargets == nil {
			src.relayTargets = map[string]bool{}
		}
		src.relayTargets[me.Target] = true
		src.mu.Unlock()
	}
	m.mu.Unlock()
}

// handleRelayStop drops the requesting instance from a local stream's relay
// targets. As with the start, the event names the watcher: one naming this
// instance is its own and has nothing to drop here.
func (m *Manager) handleRelayStop(me MediaEvent) {
	if me.Target == m.cluster.node {
		return
	}
	m.mu.Lock()
	r := m.rooms[me.Room]
	var src *source
	if r != nil {
		src = r.sources[me.Key]
	}
	if src != nil {
		src.mu.Lock()
		delete(src.relayTargets, me.Target)
		src.mu.Unlock()
	}
	m.mu.Unlock()
}

// handleRelayRTP feeds one packet of a relayed stream into the virtual source's
// sinks: the receiving half of the tunnel.
func (m *Manager) handleRelayRTP(room, key string, pkt []byte) {
	m.mu.Lock()
	r := m.rooms[room]
	var src *source
	if r != nil {
		src = r.sources[key]
	}
	m.mu.Unlock()
	if src == nil || src.track != nil {
		// Not a virtual source: either unknown or local, and a local stream
		// never arrives over the tunnel.
		return
	}
	if src.audio {
		m.mu.Lock()
		allowed := r.allowed[src.member]
		m.mu.Unlock()
		if !allowed {
			return
		}
	}
	var packet rtp.Packet
	if err := packet.Unmarshal(pkt); err != nil {
		return
	}
	src.feedPackets(&packet)
}

// syncRelay publishes the relay start or stop a stream's watcher count implies.
// It runs outside the manager's lock: the bus dispatches synchronously to local
// subscribers, which may call back into the manager.
func (m *Manager) syncRelay(room string) {
	if m.cluster == nil {
		return
	}
	m.mu.Lock()
	r := m.rooms[room]
	type pending struct {
		key   string
		start bool
	}
	var todo []pending
	if r != nil {
		for key, src := range r.sources {
			if src.track != nil {
				continue // local
			}
			src.mu.Lock()
			sinks := len(src.sinks)
			src.mu.Unlock()
			rk := relayKey(room, key)
			m.cluster.mu.Lock()
			started := m.cluster.relayStarted[rk]
			m.cluster.mu.Unlock()
			if sinks > 0 && !started {
				todo = append(todo, pending{key, true})
			} else if sinks == 0 && started {
				todo = append(todo, pending{key, false})
			}
		}
	}
	m.mu.Unlock()
	for _, p := range todo {
		action := "relay-start"
		if !p.start {
			action = "relay-stop"
		}
		m.cluster.mu.Lock()
		if p.start {
			m.cluster.relayStarted[relayKey(room, p.key)] = true
		} else {
			delete(m.cluster.relayStarted, relayKey(room, p.key))
		}
		m.cluster.mu.Unlock()
		m.publishMedia(MediaEvent{Action: action, Room: room, Key: p.key, Target: m.cluster.node})
		if p.start {
			// The relay forwards packets from now on, and the publisher's
			// last keyframe is already in the past: without a fresh one the
			// watcher decodes nothing. Ask the publishing instance for one.
			if rs, ok := m.remoteSourceInfo(room, p.key); ok {
				m.publishMedia(MediaEvent{Action: "keyframe", Room: room, Key: p.key, Target: rs.instance})
			}
		}
	}
}

// announceSource publishes a stream this instance is publishing, so the other
// instances can list it to their clients.
func (m *Manager) announceSource(room string, src *source) {
	if m.cluster == nil {
		return
	}
	m.publishMedia(MediaEvent{
		Action:    "source",
		Room:      room,
		Key:       src.key,
		Member:    src.member,
		Codec:     src.codec.MimeType,
		ClockRate: int(src.codec.ClockRate),
	})
}

// retractSource publishes the end of a stream this instance was publishing.
func (m *Manager) retractSource(room, key string) {
	if m.cluster == nil {
		return
	}
	m.publishMedia(MediaEvent{Action: "gone", Room: room, Key: key})
}

// publishMedia appends one stream event to the cluster bus.
func (m *Manager) publishMedia(ev MediaEvent) {
	if m.cluster == nil {
		return
	}
	_ = m.cluster.bus.Publish(context.Background(), topicSfu, ev)
}

// remoteKeys returns the streams other instances are publishing in a room, for
// the client's subscription list.
func (m *Manager) remoteKeys(room string) []string {
	if m.cluster == nil {
		return nil
	}
	m.cluster.mu.Lock()
	defer m.cluster.mu.Unlock()
	byRoom := m.cluster.remote[room]
	out := make([]string, 0, len(byRoom))
	for key := range byRoom {
		out = append(out, key)
	}
	return out
}
