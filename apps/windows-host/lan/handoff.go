package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	"remote/internal/icegather"

	"github.com/pion/webrtc/v4"
)

const unavailableRoute = "handoff-unavailable/1"

// Keep each UDP mapping service used by Pion on the first connection.
// An explicit STUN endpoint may become unreachable on the new network.
// A direct check never allocates another relay or copies TURN credentials.
func directServers(servers []webrtc.ICEServer) []webrtc.ICEServer {
	var result []webrtc.ICEServer
	var fallback []string
	explicit := make(map[string]bool)
	for _, server := range servers {
		var urls []string
		for _, url := range server.URLs {
			scheme, _, _ := strings.Cut(url, ":")
			if strings.EqualFold(scheme, "stun") || strings.EqualFold(scheme, "stuns") {
				urls = append(urls, url)
				explicit[icegather.UDPBindingURL(url)] = true
			} else if mapped := icegather.UDPBindingURL(url); mapped != "" && !slices.Contains(fallback, mapped) {
				fallback = append(fallback, mapped)
			}
		}
		if len(urls) != 0 {
			result = append(result, webrtc.ICEServer{URLs: urls})
		}
	}
	fallback = slices.DeleteFunc(fallback, func(url string) bool { return explicit[url] })
	if len(fallback) > 0 {
		result = append(result, webrtc.ICEServer{URLs: fallback})
	}
	return result
}

// These attributes only select an extension of the authenticated restart
// protocol. No certificate or data-channel capability comes from an attribute.
func handoffAttribute(sdp, name string) string {
	prefix := "a=x-romate-" + name + ":"
	value := ""
	for line := range strings.SplitSeq(sdp, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "m=") {
			break
		}
		if attr, ok := strings.CutPrefix(line, prefix); ok {
			if value != "" || len(attr) > 10 || attr == "" {
				return "invalid"
			}
			value = attr
		}
	}
	return value
}

// The peer on the old path owns the session until a new DTLS association
// carrying the same pinned fingerprints has proved bidirectional delivery
// and the receiver confirms a decoded picture. A standby gets the existing
// media tracks only. It cannot create another capture or input device.
func (r *sessionRoutes) prepare(ctx context.Context, current *sessionPeer, offer string, cfg webrtc.Configuration) (string, error) {
	if !r.negotiated.Load() || len(cfg.Certificates) != 1 {
		return "", errors.New("route handoff unavailable")
	}
	peer := &sessionPeer{standby: true}
	if handoffAttribute(offer, "direct-probe") == "1" {
		cfg.ICEServers = directServers(cfg.ICEServers)
		cfg.ICETransportPolicy = webrtc.ICETransportPolicyAll
	}
	if current.turnProxy != nil {
		peer.turnProxy = newTurnProxy(current.turnProxy.server, cfg.ICEServers)
	}
	conn, err := newMediaPeer(peer.wanSettings(), cfg, &peer.delivery)
	if err != nil {
		return "", err
	}
	peer.PeerConnection = conn
	var nonce [12]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		_ = conn.Close()
		return "", err
	}
	p := &pendingRoute{
		peer: peer, streams: make(map[string]*webrtc.DataChannel), token: hex.EncodeToString(nonce[:]),
		round: handoffAttribute(offer, "standby"), parallelInput: handoffAttribute(offer, "path-sync") == "1",
	}
	if !r.stage(ctx, p) {
		_ = conn.Close()
		return "", errors.New("handoff already in progress")
	}
	success := false
	defer func() {
		if !success {
			r.abandon(p)
		}
	}()
	r.bindStandby(p)
	var request func(time.Time)
	if r.recovery.quality != nil {
		request = r.recovery.quality.requestKeyframe
	}
	if err = r.addSessionTrack(peer, r.video, request); err != nil {
		return "", err
	}
	if r.audio != nil {
		if err = r.addSessionTrack(peer, r.audio, nil); err != nil {
			return "", err
		}
	}
	answer, err := peer.answer(ctx, offer)
	if err != nil {
		return "", err
	}
	local := current.CurrentLocalDescription()
	if local == nil || checkRestartDescription(local.SDP, answer) != nil {
		return "", errors.New("standby changed host identity or media")
	}
	success = true
	return answer, nil
}

func (r *sessionRoutes) challenge(peer *sessionPeer) {
	r.gate.Lock()
	defer r.gate.Unlock()
	p := r.pending
	if r.closed || p == nil || p.peer != peer || p.challenged || peer.ConnectionState() != webrtc.PeerConnectionStateConnected {
		return
	}
	for label := range r.streams {
		if raw := p.streams[label]; raw == nil || raw.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
	}
	if p.streams[sessionChannel].SendText("path/test/"+p.token) == nil {
		p.challenged = true
		if q := r.recovery.quality; q != nil {
			q.requestKeyframe(time.Now())
		}
	}
}

// Only the standby session channel accepts this tiny, round-local protocol.
// Ordinary input, clipboard, file and quality handlers never see it.
func (r *sessionRoutes) protocol(peer *sessionPeer, message string) bool {
	if !strings.HasPrefix(message, "path/") {
		return false
	}
	r.gate.Lock()
	defer r.gate.Unlock()
	if r.closed {
		return true
	}
	if r.live.Load() == peer && r.awaiting != "" && message == "path/ack/"+r.awaiting {
		r.awaiting = ""
		r.confirm.Stop()
		if old := r.retiring; old != nil {
			r.retiring = nil
			go old.Close()
		}
		s := r.recovery
		s.mu.Lock()
		s.restarting = false
		s.challenge(time.Now())
		s.mu.Unlock()
		return true
	}
	p := r.pending
	// A recovered incumbent can free the reservation even when the
	// standby never got far enough to deliver its challenge. A late
	// cancellation cannot touch a promoted peer or a subsequent round.
	if p != nil && r.live.Load() == peer && p.round != "" && message == "path/drop/"+p.round {
		r.pending = nil
		p.timer.Stop()
		go p.peer.Close()
		return true
	}
	if p == nil || peer != p.peer || !p.challenged {
		return true
	}
	c := p.streams[sessionChannel]
	if p.declined {
		if message == "path/cancel/"+p.token {
			go r.abandon(p)
		}
		return true
	}
	switch message {
	case "path/test/" + p.token:
		if !p.replied && c.SendText("path/ready/"+p.token) == nil {
			p.replied = true
		}
	case "path/commit/" + p.token:
		if p.replied {
			r.promote(p)
		}
	case "path/cancel/" + p.token:
		go r.abandon(p)
	}
	return true
}

func (r *sessionRoutes) promote(p *pendingRoute) {
	// Called only under the exclusive dispatch gate. All callbacks on the
	// previous path have returned before we revoke its input epoch.
	s := r.recovery
	s.mu.Lock()
	defer s.mu.Unlock()
	decline := func() {
		// SendText enqueues; closing SCTP right away can lose the decline.
		// Allow one cancellation round trip but never accept another commit.
		p.declined = true
		if p.streams[sessionChannel].SendText("path/declined/"+p.token) != nil {
			go r.abandon(p)
		} else if p.timer.Stop() {
			p.timer.Reset(1800 * time.Millisecond)
		}
	}
	if s.ctx.Err() != nil || !s.supported || !s.pickerUntil.IsZero() || s.restarting ||
		p.peer.ConnectionState() != webrtc.PeerConnectionStateConnected ||
		(s.display != nil && !s.display.started.IsZero()) {
		decline()
		return
	}
	for label := range r.streams {
		if c := p.streams[label]; c == nil || c.ReadyState() != webrtc.DataChannelStateOpen {
			decline()
			return
		}
	}
	previous := r.live.Load()
	// The next picture can change format even if this one is baseline.
	if previous.colorBound.Load() && !p.peer.colorBound.Load() || previous.av1Bound.Load() > p.peer.av1Bound.Load() ||
		previous.hevcBound.Load() > p.peer.hevcBound.Load() {
		decline()
		return
	}
	s.pause(time.Now(), "route-handoff")
	if s.ctx.Err() != nil {
		return
	}
	s.restarting = true
	s.probes = [3]heartbeatProbe{}
	s.pendingSync = ""
	s.handoffEcho = false
	s.connected = true
	s.videoBlocked.Store(false)
	if s.display != nil {
		s.display.clearScale()
	}
	for label, c := range r.streams {
		c.current.Store(p.streams[label])
	}
	r.live.Store(p.peer)
	r.video.nextRoute.Store(&p.peer.delivery)
	if q := s.quality; q != nil {
		q.mu.Lock()
		q.delivery = &p.peer.delivery
		q.resetFeedback()
		q.mu.Unlock()
	}
	p.timer.Stop()
	r.pending = nil
	r.awaiting = p.token
	r.confirm = time.AfterFunc(4*time.Second, func() {
		r.gate.RLock()
		defer r.gate.RUnlock()
		if !r.closed && r.live.Load() == p.peer && r.awaiting != "" {
			s.stop()
		}
	})
	// The old peer's OnClose cannot terminate or unpause its replacement.
	// An ambiguous commit is never allowed to leave two input owners.
	r.retiring = previous
	log.Printf("Route handoff %s committed for the approved session.", p.round)
	active := "path/active/" + p.token
	// The reply must come back on the new, ordered input channel. Only
	// an already approved controller can opt in. ACK and the subsequent
	// fresh heartbeat are independently required by resume.
	if p.parallelInput && s.controls != nil && p.streams[inputChannel] != nil {
		if !s.prepareInputSync() {
			return
		}
		active += "/" + strings.TrimPrefix(s.pendingSync, "sync/")
	}
	if p.streams[sessionChannel].SendText(active) != nil {
		s.stop()
		return
	}
	s.challengeHandoff(time.Now())
}
