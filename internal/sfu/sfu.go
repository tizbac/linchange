// Package sfu is the server-side media router for meetings.
//
// Every participant opens one PeerConnection to this server, sends its
// microphone and camera once, and receives only what it asked to see. That is
// what turns a mesh of n(n-1) connections into n connections and makes a
// hundred-person room possible in one process.
package sfu

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"github.com/linchange/linchange/config"
	"github.com/linchange/linchange/internal/cluster"
)

// MaxSubscriptions is the number of video streams a participant may receive:
// cameras and screen shares together. Audio is not counted here; it follows
// speaking, not viewing.
const MaxSubscriptions = 10

// MaxSpeakers is the number of simultaneous non-silent audio streams a room
// forwards. The eleventh is dropped until one of the ten stops speaking.
const MaxSpeakers = 10

const midExtensionURI = "urn:ietf:params:rtp-hdrext:sdes:mid"

// Signal is one message the media server needs to send to a browser. The chat
// hub puts it on the same socket as the peer-to-peer signalling.
type Signal struct {
	Type      string          `json:"type"`
	SDP       json.RawMessage `json:"sdp,omitempty"`
	Candidate json.RawMessage `json:"candidate,omitempty"`
	Streams   []string        `json:"streams,omitempty"`
	Allowed   bool            `json:"allowed,omitempty"`
	Member    string          `json:"member,omitempty"`
}

// Options configures the media server.
type Options struct {
	PublicIP string
	// ICEServers are the STUN/TURN servers the browser is also given. The
	// media server uses the same ones so a call works across a NAT even when
	// neither side has a reachable host candidate.
	ICEServers []config.ICEServer
	Logger     *slog.Logger
	// Bus and Tunnel wire the multi-instance cluster integration: a call whose
	// participants sit on different linchange instances moves its stream data
	// between them over the tunnel. Both nil (the single-instance case) leaves
	// the media server exactly as it was.
	Bus    *cluster.Bus
	Tunnel *cluster.Tunnel
}

// Manager owns the rooms and their PeerConnections.
type Manager struct {
	api        *webrtc.API
	iceServers []webrtc.ICEServer
	log        *slog.Logger

	// cluster is nil on a single-instance deployment.
	cluster *clusterState

	mu    sync.Mutex
	rooms map[string]*room
}

type room struct {
	uid          string
	participants map[string]*participant // member -> connection
	sources      map[string]*source      // "member" (camera), "member:screen", "member:audio"
	allowed      map[string]bool         // members whose audio is among the ten
}

type participant struct {
	room   *room
	member string
	pc     *webrtc.PeerConnection
	send   func(Signal)

	mu         sync.Mutex
	streams    map[string]bool
	videos     int // first video is the camera, second is the screen
	videoSinks map[string]*sink
	closed     bool

	// Renegotiation is serialised per participant: only one local offer may
	// be outstanding at a time. Track changes that arrive while waiting for
	// the answer set offerPending, and the answer sends one fresh offer that
	// includes everything accumulated in the meantime.
	offerMu      sync.Mutex
	negotiating  bool
	offerPending bool
}

type sink struct {
	track       *webrtc.TrackLocalStaticRTP
	sender      *webrtc.RTPSender
	transceiver *webrtc.RTPTransceiver
	midID       uint8
	midChecked  bool
}

type source struct {
	key    string
	member string
	screen bool
	audio  bool
	track  *webrtc.TrackRemote
	codec  webrtc.RTPCodecCapability
	// pc is the publisher's connection. A new subscriber needs a keyframe
	// now, not whenever the camera happens to produce the next one.
	pc *webrtc.PeerConnection

	mu      sync.Mutex
	manager *Manager
	room    *room
	// sinks is keyed by subscriber member. Each subscriber gets its own local
	// track because two senders cannot share one TrackLocal safely.
	sinks map[string]*sink
	// relayTargets names the cluster instances a relayed copy of this stream
	// travels to, in a multi-instance call. Empty on a single-instance
	// deployment and for streams nobody across the cluster watches.
	relayTargets map[string]bool
}

// New builds a media server. A public IP is used as the host candidate when
// the process is behind NAT; without one, LAN and same-host deployments use
// the interface addresses Pion discovers.
func New(opts Options) *Manager {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	settings := webrtc.SettingEngine{}
	if ip := strings.TrimSpace(opts.PublicIP); ip != "" {
		settings.SetNAT1To1IPs([]string{ip}, webrtc.ICECandidateTypeHost)
	}
	ice := make([]webrtc.ICEServer, 0, len(opts.ICEServers))
	for _, server := range opts.ICEServers {
		ice = append(ice, webrtc.ICEServer{
			URLs:       append([]string(nil), server.URLs...),
			Username:   server.Username,
			Credential: server.Credential,
		})
	}
	mgr := &Manager{
		api:        webrtc.NewAPI(webrtc.WithSettingEngine(settings)),
		iceServers: ice,
		log:        log,
		rooms:      make(map[string]*room),
	}
	if opts.Bus != nil {
		mgr.initCluster(opts.Bus, opts.Tunnel)
	}
	return mgr
}

func (m *Manager) room(uid string) *room {
	r := m.rooms[uid]
	if r == nil {
		r = &room{
			uid:          uid,
			participants: make(map[string]*participant),
			sources:      make(map[string]*source),
			allowed:      make(map[string]bool),
		}
		m.rooms[uid] = r
	}
	return r
}

// Join adds a browser to a room, creates its PeerConnection and sends the
// first offer. The answer and later ICE candidates arrive through Answer and
// AddCandidate.
func (m *Manager) Join(uid, member string, send func(Signal)) error {
	m.mu.Lock()
	r := m.room(uid)
	if old := r.participants[member]; old != nil {
		old.close()
		delete(r.participants, member)
	}
	m.mu.Unlock()

	pc, err := m.api.NewPeerConnection(webrtc.Configuration{ICEServers: m.iceServers})
	if err != nil {
		return fmt.Errorf("sfu: creating peer connection: %w", err)
	}
	p := &participant{
		room:       r,
		member:     member,
		pc:         pc,
		send:       send,
		streams:    make(map[string]bool),
		videoSinks: make(map[string]*sink),
	}

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		raw, err := json.Marshal(c.ToJSON())
		if err == nil {
			send(Signal{Type: "sfu-ice", Candidate: raw})
		}
	})
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		m.onTrack(r, p, track)
	})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			m.Leave(uid, member)
		}
	})

	// Three receive lines: microphone, camera and screen share. The client
	// answers with its local tracks on these.
	for _, kind := range []webrtc.RTPCodecType{
		webrtc.RTPCodecTypeAudio,
		webrtc.RTPCodecTypeVideo,
		webrtc.RTPCodecTypeVideo,
	} {
		if _, err := pc.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{
			Direction: webrtc.RTPTransceiverDirectionRecvonly,
		}); err != nil {
			pc.Close()
			return fmt.Errorf("sfu: adding receive line: %w", err)
		}
	}

	m.mu.Lock()
	r.participants[member] = p
	// Audio sources are attached when they appear, not reconciled through the
	// video subscription list, so a participant joining after somebody has
	// started speaking would otherwise never receive their audio. Collect the
	// existing audio sources and attach them before the initial offer so the
	// joiner hears everybody already in the room.
	existingAudio := make([]*source, 0, len(r.sources))
	for _, src := range r.sources {
		if src.audio && src.member != member {
			existingAudio = append(existingAudio, src)
		}
	}
	m.mu.Unlock()
	for _, src := range existingAudio {
		m.addSourceToParticipant(src, p)
	}
	if err := m.offer(p); err != nil {
		m.Leave(uid, member)
		return err
	}
	// A joiner needs the streams that already exist, not only the ones that
	// appear after it arrived.
	m.broadcastSources(r)
	return nil
}

// Answer applies the browser's answer to the current offer.
func (m *Manager) Answer(uid, member string, raw json.RawMessage) error {
	m.mu.Lock()
	r := m.rooms[uid]
	m.mu.Unlock()
	if r == nil {
		return fmt.Errorf("sfu: no such room")
	}
	m.mu.Lock()
	p := r.participants[member]
	m.mu.Unlock()
	if p == nil {
		return fmt.Errorf("sfu: no such participant")
	}
	var desc webrtc.SessionDescription
	if err := json.Unmarshal(raw, &desc); err != nil {
		return fmt.Errorf("sfu: decoding answer: %w", err)
	}
	p.offerMu.Lock()
	defer p.offerMu.Unlock()
	if err := p.pc.SetRemoteDescription(desc); err != nil {
		return err
	}
	p.negotiating = false
	if p.offerPending {
		p.offerPending = false
		if err := m.sendOfferLocked(p); err != nil {
			m.log.Warn("sfu: follow-up offer failed", "member", p.member, "error", err)
		}
	}
	return nil
}

// AddCandidate applies one ICE candidate from the browser.
func (m *Manager) AddCandidate(uid, member string, raw json.RawMessage) error {
	m.mu.Lock()
	r := m.rooms[uid]
	m.mu.Unlock()
	if r == nil {
		return fmt.Errorf("sfu: no such room")
	}
	m.mu.Lock()
	p := r.participants[member]
	m.mu.Unlock()
	if p == nil {
		return nil
	}
	var candidate webrtc.ICECandidateInit
	if err := json.Unmarshal(raw, &candidate); err != nil {
		return fmt.Errorf("sfu: decoding candidate: %w", err)
	}
	return p.pc.AddICECandidate(candidate)
}

// Subscribe selects the video streams this participant wants to receive.
// Audio is not part of the list: it follows speaking.
func (m *Manager) Subscribe(uid, member string, streams []string) {
	m.mu.Lock()
	r := m.rooms[uid]
	m.mu.Unlock()
	if r == nil {
		return
	}
	m.mu.Lock()
	p := r.participants[member]
	m.mu.Unlock()
	if p == nil {
		return
	}

	m.mu.Lock()
	wanted := make(map[string]bool, MaxSubscriptions)
	for _, key := range streams {
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" || len(wanted) >= MaxSubscriptions {
			continue
		}
		if src := r.sources[key]; src != nil && !src.audio {
			wanted[key] = true
			continue
		}
		// A stream another instance publishes: the local stand-in makes the
		// subscription work against it exactly as a local one, and the relay
		// below pulls the real media in.
		if m.cluster != nil {
			if _, remote := m.remoteSourceInfo(r.uid, key); remote {
				if src := m.ensureVirtualSource(r.uid, key); src != nil {
					wanted[key] = true
				}
			}
		}
	}
	m.mu.Unlock()
	p.mu.Lock()
	p.streams = wanted
	p.mu.Unlock()
	m.reconcileVideo(r, p)
	m.reconcileAudio(r, p)
	// Whatever the reconciliation left watched decides whether a relay for a
	// remote stream is still needed.
	m.syncRelay(r.uid)
}

// Speaking marks a member as non-silent or silent. Only ten may be marked at
// once; the eleventh is refused, and its browser is told to stop sending.
func (m *Manager) Speaking(uid, member string, speaking bool) {
	m.mu.Lock()
	r := m.rooms[uid]
	m.mu.Unlock()
	if r == nil {
		return
	}
	m.mu.Lock()
	p := r.participants[member]
	if p == nil {
		m.mu.Unlock()
		return
	}
	allowed := r.allowed[member]
	if speaking && !allowed {
		if len(r.allowed) >= MaxSpeakers {
			m.mu.Unlock()
			p.send(Signal{Type: "sfu-audio", Allowed: false})
			// The cap refused the microphone: the other instances must not
			// admit a relayed copy of it either.
			blocked := false
			m.publishMedia(MediaEvent{Action: "speaking", Room: uid, Member: member, Speaking: &blocked})
			return
		}
		r.allowed[member] = true
		allowed = true
	}
	if !speaking && allowed {
		delete(r.allowed, member)
	}
	m.mu.Unlock()
	// The other instances gate a relayed microphone by this state, so they
	// hear about the change too.
	state := speaking
	m.publishMedia(MediaEvent{Action: "speaking", Room: uid, Member: member, Speaking: &state})
	p.send(Signal{Type: "sfu-audio", Allowed: speaking})
}

// Leave removes a participant and its published tracks.
func (m *Manager) Leave(uid, member string) {
	m.mu.Lock()
	r := m.rooms[uid]
	if r == nil {
		m.mu.Unlock()
		return
	}
	p := r.participants[member]
	delete(r.participants, member)
	delete(r.allowed, member)
	var gone []string
	for key, src := range r.sources {
		if src.member == member {
			src.close()
			delete(r.sources, key)
			gone = append(gone, key)
		}
	}
	if len(r.participants) == 0 {
		delete(m.rooms, uid)
	}
	m.mu.Unlock()
	// The streams this member published are gone: the other instances drop
	// them from their listings and stop any relay they were running.
	for _, key := range gone {
		m.retractSource(uid, key)
	}
	m.syncRelay(uid)
	if p != nil {
		p.close()
	}
}

// Participants returns the live members of a room, sorted.
func (m *Manager) Participants(uid string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rooms[uid]
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.participants))
	for member := range r.participants {
		out = append(out, member)
	}
	sort.Strings(out)
	return out
}

// SourceKeys returns the currently published video sources ("member" for a
// camera, "member:screen" for a share), including the streams other instances
// of the cluster are publishing. It is sent to the room so each client can
// subscribe by name rather than by guessing what exists.
func (m *Manager) SourceKeys(uid string) []string {
	m.mu.Lock()
	r := m.rooms[uid]
	if r == nil {
		m.mu.Unlock()
		return nil
	}
	out := make([]string, 0, len(r.sources))
	for key, src := range r.sources {
		if !src.audio {
			out = append(out, key)
		}
	}
	m.mu.Unlock()
	// The remote streams are listed too, so a client on this instance can
	// subscribe to a stream published on another one.
	seen := make(map[string]bool, len(out))
	for _, key := range out {
		seen[key] = true
	}
	for _, key := range m.remoteKeys(uid) {
		if !seen[key] {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

func (m *Manager) offer(p *participant) error {
	p.offerMu.Lock()
	defer p.offerMu.Unlock()
	if p.negotiating {
		// A local offer is still waiting for its answer; the next answer will
		// send one offer with every track change accumulated in the meantime.
		p.offerPending = true
		return nil
	}
	return m.sendOfferLocked(p)
}

func (m *Manager) sendOfferLocked(p *participant) error {
	offer, err := p.pc.CreateOffer(nil)
	if err != nil {
		return fmt.Errorf("sfu: creating offer: %w", err)
	}
	if err := p.pc.SetLocalDescription(offer); err != nil {
		return fmt.Errorf("sfu: setting local description: %w", err)
	}
	raw, err := json.Marshal(offer)
	if err != nil {
		return err
	}
	p.negotiating = true
	p.send(Signal{Type: "sfu-offer", SDP: raw})
	return nil
}

func (m *Manager) onTrack(r *room, p *participant, track *webrtc.TrackRemote) {
	if track == nil || track.Kind() == webrtc.RTPCodecTypeUnknown {
		return
	}
	audio := track.Kind() == webrtc.RTPCodecTypeAudio
	key := p.member
	screen := false
	if audio {
		key = p.member + ":audio"
	} else {
		p.mu.Lock()
		if p.videos > 0 {
			screen = true
			key = p.member + ":screen"
		}
		p.videos++
		p.mu.Unlock()
	}
	if !audio && !screen {
		key = p.member
	}

	codec := track.Codec()
	capability := webrtc.RTPCodecCapability{
		MimeType:     codec.MimeType,
		ClockRate:    codec.ClockRate,
		Channels:     codec.Channels,
		SDPFmtpLine:  codec.SDPFmtpLine,
		RTCPFeedback: nil,
	}
	src := &source{
		key:     key,
		member:  p.member,
		screen:  screen,
		audio:   audio,
		track:   track,
		codec:   capability,
		pc:      p.pc,
		manager: m,
		room:    r,
		sinks:   make(map[string]*sink),
	}

	m.mu.Lock()
	if old := r.sources[key]; old != nil {
		old.close()
	}
	r.sources[key] = src
	participants := make([]*participant, 0, len(r.participants))
	for _, sub := range r.participants {
		participants = append(participants, sub)
	}
	m.mu.Unlock()

	go src.readLoop()
	// A multi-instance call: the other instances list this stream to their
	// clients so their watchers can subscribe to it.
	m.announceSource(r.uid, src)
	if !audio {
		for _, sub := range participants {
			m.reconcileVideo(r, sub)
		}
	} else {
		for _, sub := range participants {
			if sub.member == src.member {
				continue
			}
			if m.addSourceToParticipant(src, sub) {
				if err := m.offer(sub); err != nil {
					m.log.Warn("sfu: offer after audio track failed", "member", sub.member, "error", err)
				}
			}
		}
	}
	m.broadcastSources(r)
}

func (m *Manager) reconcileVideo(r *room, p *participant) {
	m.mu.Lock()
	sources := make([]*source, 0, len(r.sources))
	for _, src := range r.sources {
		sources = append(sources, src)
	}
	m.mu.Unlock()

	p.mu.Lock()
	wanted := make(map[string]bool, len(p.streams))
	for key := range p.streams {
		wanted[key] = true
	}
	p.mu.Unlock()

	changed := false
	for _, src := range sources {
		if src.audio || src.member == p.member {
			continue
		}
		if wanted[src.key] {
			changed = m.addSourceToParticipant(src, p) || changed
		} else {
			changed = m.removeSourceFromParticipant(src, p) || changed
		}
	}
	if changed {
		if err := m.offer(p); err != nil {
			m.log.Warn("sfu: offer after subscription failed", "member", p.member, "error", err)
		}
	}
}

// reconcileAudio attaches the audio sources a participant asked to watch.
// Video reconciliation skips audio: a local microphone is attached when its
// track arrives and never appears in a subscription list, while a remote one
// exists only because the participant subscribed to it — this is where that
// subscription turns into a track, and the sinks it creates are what make the
// instance publish a relay for the stream.
func (m *Manager) reconcileAudio(r *room, p *participant) {
	m.mu.Lock()
	sources := make([]*source, 0, len(r.sources))
	for _, src := range r.sources {
		if src.audio {
			sources = append(sources, src)
		}
	}
	m.mu.Unlock()

	p.mu.Lock()
	wanted := make(map[string]bool, len(p.streams))
	for key := range p.streams {
		wanted[key] = true
	}
	p.mu.Unlock()

	changed := false
	for _, src := range sources {
		if src.member == p.member || !wanted[src.key] {
			continue
		}
		changed = m.addSourceToParticipant(src, p) || changed
	}
	if changed {
		if err := m.offer(p); err != nil {
			m.log.Warn("sfu: offer after audio subscription failed", "member", p.member, "error", err)
		}
	}
}

func (m *Manager) addSourceToParticipant(src *source, p *participant) bool {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return false
	}
	if _, exists := p.videoSinks[src.key]; exists {
		p.mu.Unlock()
		return false
	}
	p.mu.Unlock()

	streamID := src.member
	if src.screen {
		streamID = src.member + ":screen"
	}
	track, err := webrtc.NewTrackLocalStaticRTP(src.codec, src.key, streamID)
	if err != nil {
		m.log.Warn("sfu: creating local track failed", "key", src.key, "error", err)
		return false
	}
	transceiver, err := p.pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionSendonly,
	})
	if err != nil {
		m.log.Warn("sfu: adding track failed", "member", p.member, "key", src.key, "error", err)
		return false
	}
	sender := transceiver.Sender()
	// Drain RTCP so Pion's interceptors keep sender reports flowing.
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()

	out := &sink{track: track, sender: sender, transceiver: transceiver}
	p.mu.Lock()
	p.videoSinks[src.key] = out
	p.mu.Unlock()
	src.mu.Lock()
	src.sinks[p.member] = out
	src.mu.Unlock()
	if !src.audio {
		// A subscriber joins mid-stream and cannot decode until the camera
		// produces a keyframe. Ask more than once: the first request can race
		// the sender's encoder setup, and fake or mobile encoders sometimes
		// ignore a request that arrives too early. A virtual source (a stream
		// relayed from another instance) has no connection of its own to ask
		// through: when its relay starts, the watching instance asks the
		// publishing one for a keyframe over the cluster.
		if src.pc == nil {
			return true
		}
		go func() {
			for attempt := 0; attempt < 10; attempt++ {
				if err := src.pc.WriteRTCP([]rtcp.Packet{
					&rtcp.PictureLossIndication{MediaSSRC: uint32(src.track.SSRC())},
				}); err != nil {
					m.log.Warn("sfu: requesting keyframe failed", "source", src.key, "error", err)
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
		}()
	}
	return true
}

func (m *Manager) removeSourceFromParticipant(src *source, p *participant) bool {
	p.mu.Lock()
	sink := p.videoSinks[src.key]
	delete(p.videoSinks, src.key)
	p.mu.Unlock()
	if sink != nil {
		_ = p.pc.RemoveTrack(sink.sender)
	}
	src.mu.Lock()
	delete(src.sinks, p.member)
	src.mu.Unlock()
	return sink != nil
}

func (m *Manager) broadcastSources(r *room) {
	m.mu.Lock()
	keys := make([]string, 0, len(r.sources))
	for key, src := range r.sources {
		if !src.audio {
			keys = append(keys, key)
		}
	}
	members := make([]*participant, 0, len(r.participants))
	for _, p := range r.participants {
		members = append(members, p)
	}
	m.mu.Unlock()

	// The streams another instance publishes for this room belong to the list
	// too: a client here subscribes to them by name exactly as it does to a
	// local one, and the relay pulls the media in. Audio keys are included —
	// a remote microphone needs the subscription, a local one is attached at
	// join instead.
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		seen[key] = true
	}
	for _, key := range m.remoteKeys(r.uid) {
		if !seen[key] {
			keys = append(keys, key)
		}
	}

	sort.Strings(keys)
	for _, p := range members {
		p.send(Signal{Type: "sfu-sources", Streams: keys})
	}
}

func (s *source) readLoop() {
	for {
		packet, _, err := s.track.ReadRTP()
		if err != nil {
			break
		}
		if s.audio {
			s.manager.mu.Lock()
			allowed := s.room.allowed[s.member]
			s.manager.mu.Unlock()
			if !allowed {
				continue
			}
		}
		s.feedPackets(packet)
		// A multi-instance call: the instances watching this stream across the
		// cluster get their copy over the media tunnel.
		s.relayPacket(packet)
	}
}

// feedPackets writes one packet to every local sink of the source: the MID the
// subscriber's m-line expects is set, and the track rewrites SSRC and payload
// type on the way out.
func (s *source) feedPackets(packet *rtp.Packet) {
	s.mu.Lock()
	sinks := make([]*sink, 0, len(s.sinks))
	for _, sink := range s.sinks {
		sinks = append(sinks, sink)
	}
	s.mu.Unlock()
	for _, sink := range sinks {
		// The publisher's MID names its own m-line. The subscriber's
		// m-line has a different MID, and with BUNDLE the browser routes
		// RTP by that extension. SSRC and payload type are rewritten by
		// TrackLocalStaticRTP; the MID has to be rewritten here.
		if !sink.midChecked {
			sink.midChecked = true
			for _, ext := range sink.sender.GetParameters().HeaderExtensions {
				if ext.URI == midExtensionURI {
					sink.midID = uint8(ext.ID)
					break
				}
			}
		}
		forward := *packet
		forward.Header = packet.Header.Clone()
		forward.Header.ClearExtensions()
		if sink.midID != 0 {
			if mid := sink.transceiver.Mid(); mid != "" {
				_ = forward.Header.SetExtension(sink.midID, []byte(mid))
			}
		}
		if err := sink.track.WriteRTP(&forward); err != nil {
			s.manager.log.Warn("sfu: write rtp failed", "source", s.key, "error", err)
		}
	}
}

// relayPacket sends one packet to the cluster instances watching this stream
// across the member links. A stream nobody across the cluster watches has no
// targets and costs nothing here.
func (s *source) relayPacket(packet *rtp.Packet) {
	s.mu.Lock()
	targets := make([]string, 0, len(s.relayTargets))
	for target := range s.relayTargets {
		targets = append(targets, target)
	}
	tunnel := s.manager.clusterTunnel()
	s.mu.Unlock()
	if len(targets) == 0 || tunnel == nil {
		return
	}
	raw, err := packet.Marshal()
	if err != nil {
		return
	}
	for _, target := range targets {
		if err := tunnel.SendRTP(target, s.room.uid, s.key, raw); err != nil {
			s.manager.log.Debug("sfu: relay send failed", "source", s.key, "target", target, "error", err)
		}
	}
}

// clusterTunnel returns the media tunnel, or nil on a single-instance
// deployment.
func (m *Manager) clusterTunnel() *cluster.Tunnel {
	if m.cluster == nil {
		return nil
	}
	return m.cluster.tunnel
}

func (s *source) close() {
	s.mu.Lock()
	s.sinks = make(map[string]*sink)
	s.mu.Unlock()
}

func (p *participant) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	_ = p.pc.Close()
}

// Close stops every room.
func (m *Manager) Close() {
	m.mu.Lock()
	rooms := make([]*room, 0, len(m.rooms))
	for _, r := range m.rooms {
		rooms = append(rooms, r)
	}
	m.rooms = make(map[string]*room)
	m.mu.Unlock()
	for _, r := range rooms {
		for _, p := range r.participants {
			p.close()
		}
	}
}
