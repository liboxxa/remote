package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
)

type controlStream interface {
	SendText(string) error
	BufferedAmount() uint64
	ReadyState() webrtc.DataChannelState
}

// One logical stream per approved channel. Callbacks are fixed at the first
// connection. Only the active peer may dispatch to them. A migration takes
// the exclusive gate before releasing held input and swapping transports.
type routeStream struct {
	label    string
	ordered  bool
	current  atomic.Pointer[webrtc.DataChannel]
	opened   func()
	closed   func()
	incoming func(webrtc.DataChannelMessage)
}

func (c *routeStream) OnOpen(fn func())                             { c.opened = fn }
func (c *routeStream) OnClose(fn func())                            { c.closed = fn }
func (c *routeStream) OnMessage(fn func(webrtc.DataChannelMessage)) { c.incoming = fn }
func (c *routeStream) ReadyState() webrtc.DataChannelState          { return c.current.Load().ReadyState() }
func (c *routeStream) BufferedAmount() uint64                       { return c.current.Load().BufferedAmount() }
func (c *routeStream) SendText(value string) error                  { return c.current.Load().SendText(value) }
func (c *routeStream) Send(value []byte) error                      { return c.current.Load().Send(value) }

type sessionRoutes struct {
	recovery   *sessionRecovery
	video      *videoTrack
	audio      *webrtc.TrackLocalStaticRTP
	available  bool
	negotiated atomic.Bool
	live       atomic.Pointer[sessionPeer]

	gate     sync.RWMutex
	closed   bool
	streams  map[string]*routeStream
	pending  *pendingRoute
	retiring *sessionPeer
	awaiting string
	confirm  *time.Timer
}

type pendingRoute struct {
	peer                *sessionPeer
	round               string
	streams             map[string]*webrtc.DataChannel
	token               string
	parallelInput       bool
	challenged, replied bool
	declined            bool
	timer               *time.Timer
}

func newSessionRoutes(first *sessionPeer, s *sessionRecovery, video *videoTrack, offer string) *sessionRoutes {
	r := &sessionRoutes{recovery: s, video: video, streams: make(map[string]*routeStream),
		available: s.restart != nil && handoffAttribute(offer, "handoff") == "1"}
	r.live.Store(first)
	return r
}

func streamReliability(c *webrtc.DataChannel) (reliable, unreliable bool) {
	retries := c.MaxRetransmits()
	reliable = c.Ordered() && retries == nil && c.MaxPacketLifeTime() == nil
	unreliable = !c.Ordered() && retries != nil && *retries == 0 && c.MaxPacketLifeTime() == nil
	return
}

func (r *sessionRoutes) bind(peer *webrtc.PeerConnection, accept func(*routeStream, bool, bool) bool) {
	first := r.live.Load()
	peer.OnDataChannel(func(raw *webrtc.DataChannel) {
		reliable, unreliable := streamReliability(raw)
		c := &routeStream{label: raw.Label(), ordered: reliable}
		c.current.Store(raw)
		r.gate.Lock()
		if r.closed || r.live.Load() != first || r.streams[c.label] != nil || !accept(c, reliable, unreliable) {
			r.gate.Unlock()
			_ = raw.Close()
			return
		}
		r.streams[c.label] = c
		r.gate.Unlock()
		r.attach(first, c, raw, true)
	})
}

func (r *sessionRoutes) attach(peer *sessionPeer, c *routeStream, raw *webrtc.DataChannel, initial bool) {
	raw.OnOpen(func() {
		if !initial {
			r.challenge(peer)
			return
		}
		r.gate.RLock()
		defer r.gate.RUnlock()
		if !r.closed && r.live.Load() == peer && c.opened != nil {
			c.opened()
		}
	})
	raw.OnClose(func() {
		r.gate.RLock()
		defer r.gate.RUnlock()
		if !r.closed && r.live.Load() == peer && c.closed != nil {
			c.closed()
		}
	})
	raw.OnMessage(func(m webrtc.DataChannelMessage) {
		if c.label == sessionChannel && m.IsString && len(m.Data) <= 48 && r.protocol(peer, string(m.Data)) {
			return
		}
		r.gate.RLock()
		defer r.gate.RUnlock()
		if !r.closed && r.live.Load() == peer && c.incoming != nil {
			c.incoming(m)
		}
	})
}

// Re-opening an unapproved channel on the standby cannot expand the
// permission set. A channel also cannot change its delivery guarantees.
func (r *sessionRoutes) bindStandby(p *pendingRoute) {
	p.peer.OnDataChannel(func(raw *webrtc.DataChannel) {
		reliable, unreliable := streamReliability(raw)
		r.gate.Lock()
		c := r.streams[raw.Label()]
		if r.closed || r.pending != p || c == nil || p.streams[raw.Label()] != nil ||
			(c.ordered && !reliable || !c.ordered && !unreliable) {
			r.gate.Unlock()
			_ = raw.Close()
			return
		}
		p.streams[c.label] = raw
		r.gate.Unlock()
		r.attach(p.peer, c, raw, false)
	})
	p.peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) { r.state(p.peer, state) })
	if transport := p.peer.SCTP(); transport != nil && transport.Transport() != nil && transport.Transport().ICETransport() != nil {
		transport.Transport().ICETransport().OnSelectedCandidatePairChange(func(*webrtc.ICECandidatePair) { r.changedPair(p.peer) })
	}
}

func (r *sessionRoutes) state(peer *sessionPeer, state webrtc.PeerConnectionState) {
	r.gate.RLock()
	if !r.closed && r.live.Load() == peer {
		r.recovery.state(state)
		r.gate.RUnlock()
		return
	}
	r.gate.RUnlock()
	if state == webrtc.PeerConnectionStateConnected {
		r.challenge(peer)
	}
}

func (r *sessionRoutes) changedPair(peer *sessionPeer) {
	r.gate.RLock()
	defer r.gate.RUnlock()
	if !r.closed && r.live.Load() == peer && r.recovery.quality != nil {
		r.recovery.quality.resetPathFeedback()
	}
}

func (r *sessionRoutes) close() {
	r.gate.Lock()
	r.closed = true
	p := r.pending
	old := r.retiring
	r.pending = nil
	if r.confirm != nil {
		r.confirm.Stop()
	}
	if p != nil {
		p.timer.Stop()
	}
	r.gate.Unlock()
	// Never wait for Pion callbacks while holding the dispatch gate.
	if p != nil {
		_ = p.peer.Close()
	}
	if old != nil {
		_ = old.Close()
	}
	_ = r.live.Load().Close()
}

func (r *sessionRoutes) abandon(p *pendingRoute) {
	r.gate.Lock()
	if r.pending != p {
		r.gate.Unlock()
		return
	}
	r.pending = nil
	p.timer.Stop()
	r.gate.Unlock()
	_ = p.peer.Close()
}

func (r *sessionRoutes) stage(ctx context.Context, p *pendingRoute) bool {
	r.gate.Lock()
	defer r.gate.Unlock()
	if r.closed || ctx.Err() != nil || r.recovery.ctx.Err() != nil || !r.negotiated.Load() ||
		r.pending != nil || r.awaiting != "" || r.streams[sessionChannel] == nil || r.streams[healthChannel] == nil {
		return false
	}
	r.pending = p
	p.timer = time.AfterFunc(11*time.Second, func() { r.abandon(p) })
	return true
}
