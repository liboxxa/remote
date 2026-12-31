package main

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestDirectProbeHasNoRelayAllocation(t *testing.T) {
	servers := []webrtc.ICEServer{
		{URLs: []string{"turn:DISCOVERY.invalid:3478?transport=udp", "stun:discovery.invalid"}, Username: "test", Credential: "test"},
		{URLs: []string{"turns:relay.invalid:443?transport=tcp"}},
	}
	filtered := directServers(servers)
	if len(filtered) != 1 || !slices.Equal(filtered[0].URLs, []string{"stun:discovery.invalid"}) ||
		filtered[0].Username != "" || filtered[0].Credential != nil || len(servers[0].URLs) != 2 {
		t.Fatalf("direct check changed the original configuration or retained relay credentials")
	}
}

func TestDirectProbeRetainsDistinctMappingServices(t *testing.T) {
	servers := []webrtc.ICEServer{
		{URLs: []string{"turn:relay.invalid:4000", "turn:relay.invalid:3478?transport=udp",
			"turn:RELAY.invalid", "turns:other.invalid:443?transport=tcp"}, Username: "test", Credential: "test"},
		{URLs: []string{"stun:discovery.invalid", "stun:relay.invalid:4000", "stuns:secure.invalid"}},
	}
	got := directServers(servers)
	if len(got) != 2 || !slices.Equal(got[0].URLs, servers[1].URLs) ||
		!slices.Equal(got[1].URLs, []string{"stun:relay.invalid:3478"}) ||
		got[1].Username != "" || got[1].Credential != nil {
		t.Fatal("a distinct UDP discovery service was lost, duplicated or received relay credentials")
	}
}

func TestDirectProbeUsesOnlyPlainUDPDiscovery(t *testing.T) {
	servers := []webrtc.ICEServer{
		{URLs: []string{"turn:relay.invalid", "turn:RELAY.invalid:3478?transport=udp",
			"turn:[2001:db8::1]:4000?transport=udp", "turn:other.invalid:3478?transport=tcp",
			"turns:tls.invalid:5349", "turns:secure.invalid:5349?transport=udp"},
			Username: "private", Credential: "private"},
		{URLs: []string{"turn:relay.invalid:0", "turn:relay.invalid:65536", "turn:private@relay.invalid",
			"turn:relay.invalid?transport=udp&transport=tcp", "turn://relay.invalid"}},
	}
	probe := directServers(servers)
	want := []string{"stun:relay.invalid:3478", "stun:[2001:db8::1]:4000"}
	if len(probe) != 1 || !slices.Equal(probe[0].URLs, want) || probe[0].Username != "" || probe[0].Credential != nil ||
		len(servers[0].URLs) != 6 {
		t.Fatal("expected unique plain UDP endpoints, without credentials or original configuration changes")
	}
}

func TestHandoffAttributeMustBeUniqueAndSessionScoped(t *testing.T) {
	prefix := "v=0\r\na=x-romate-handoff:1\r\n"
	if handoffAttribute(prefix+"m=video 9 UDP/TLS/RTP/SAVPF 102\r\n", "handoff") != "1" {
		t.Fatal("no handoff proposal")
	}
	for _, sdp := range []string{"", prefix + prefix, "m=video 9 UDP/TLS/RTP/SAVPF 102\r\n" + prefix, "a=x-romate-handoff:1/2\r\n"} {
		if handoffAttribute(sdp, "handoff") == "1" {
			t.Fatal("bad handoff capability", sdp)
		}
	}
}

type testPath struct {
	control, input, pulse    *webrtc.DataChannel
	messages, grants, probes chan string
}

func receivePath(t *testing.T, ctx context.Context, queue <-chan string, prefix string) string {
	t.Helper()
	for {
		select {
		case value := <-queue:
			if strings.HasPrefix(value, prefix) {
				return value
			}
		case <-ctx.Done():
			t.Fatal("missing data channel message", prefix)
		}
	}
}

func connectPath(t *testing.T, ctx context.Context, host *sessionPeer) *testPath {
	t.Helper()
	guest, err := newLANPeer(net.IPv4(127, 0, 0, 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guest.Close() })
	path := &testPath{messages: make(chan string, 32), grants: make(chan string, 32), probes: make(chan string, 32)}
	ordered := false
	none := uint16(0)
	create := func(label string, options *webrtc.DataChannelInit, out chan<- string) *webrtc.DataChannel {
		channel, err := guest.CreateDataChannel(label, options)
		if err != nil {
			t.Fatal(err)
		}
		channel.OnMessage(func(m webrtc.DataChannelMessage) {
			select {
			case out <- string(m.Data):
			case <-ctx.Done():
			}
		})
		return channel
	}
	path.control = create(sessionChannel, nil, path.messages)
	path.input = create(inputChannel, nil, path.grants)
	path.pulse = create(healthChannel, &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &none}, path.probes)
	offer, err := guest.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := webrtc.GatheringCompletePromise(guest)
	if err = guest.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	answer, err := host.answer(ctx, guest.LocalDescription().SDP)
	if err != nil {
		t.Fatal(err)
	}
	if err = guest.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	return path
}

// Real ordered and unreliable SCTP channels on loopback. Simulate the frame
// confirmation only; the Windows and Android tests exercise the decoder.
func TestOnlyCommittedRouteCanControl(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { verifyCommittedRoute(t, false) })
	t.Run("parallel-input", func(t *testing.T) { verifyCommittedRoute(t, true) })
}

func verifyCommittedRoute(t *testing.T, parallel bool) {
	ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
	defer stop()
	create := func() *sessionPeer {
		peer := &sessionPeer{}
		pc, err := newLANPeer(net.IPv4(127, 0, 0, 1), nil)
		if err != nil {
			t.Fatal(err)
		}
		peer.PeerConnection = pc
		return peer
	}
	first := create()
	s := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx), restart: make(chan restartRequest, 1), connected: true}
	device := &testInput{keyDown: make(chan struct{}, 8)}
	s.input.start(device)
	defer s.input.close()
	s.routes = newSessionRoutes(first, s, &videoTrack{}, "a=x-romate-handoff:1\r\n")
	defer s.routes.close()
	controls := make(chan *routeStream, 1)
	ready := make(chan *routeStream, 1)
	bindSessionChannels(first.PeerConnection, stop, ready, controls, s, true, true)
	old := connectPath(t, ctx, first)
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case c := <-controls:
		s.grant(c)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	send := func(c *webrtc.DataChannel, text string) {
		t.Helper()
		if err := c.SendText(text); err != nil {
			t.Fatal(err)
		}
	}
	press := func(c *webrtc.DataChannel, key byte) {
		t.Helper()
		if err := c.Send([]byte{inputKey, key, 1}); err != nil {
			t.Fatal(err)
		}
	}
	waitKey := func() {
		t.Helper()
		select {
		case <-device.keyDown:
		case <-ctx.Done():
			t.Fatal("no key press")
		}
	}
	receivePath(t, ctx, old.grants, "enabled")
	send(old.control, recoveryHello)
	send(old.control, "handoff/1")
	receivePath(t, ctx, old.messages, "handoff/1")
	press(old.input, 'A')
	waitKey()
	stage := func(token string) (*pendingRoute, *testPath) {
		p := &pendingRoute{peer: create(), streams: make(map[string]*webrtc.DataChannel), token: token, parallelInput: parallel}
		if !s.routes.stage(ctx, p) {
			t.Fatal("no standby")
		}
		s.routes.bindStandby(p)
		alt := connectPath(t, ctx, p.peer)
		receivePath(t, ctx, alt.messages, "path/test/"+p.token)
		return p, alt
	}
	// The live route may recover before the other end has installed its
	// answer. Only that live, authenticated peer can drop this exact round.
	unanswered := &pendingRoute{peer: create(), round: "18"}
	if !s.routes.stage(ctx, unanswered) {
		t.Fatal("could not stage an unanswered preflight")
	}
	s.routes.protocol(unanswered.peer, "path/drop/18")
	s.routes.protocol(first, "path/drop/17")
	s.routes.protocol(first, "path/drop/018")
	staged := func(p *pendingRoute) bool {
		s.routes.gate.RLock()
		defer s.routes.gate.RUnlock()
		return s.routes.pending == p
	}
	if !staged(unanswered) {
		t.Fatal("wrong peer or wrong round cancelled the pending route")
	}
	send(old.control, "path/drop/18")
	until := time.Now().Add(time.Second)
	for staged(unanswered) && time.Now().Before(until) {
		time.Sleep(5 * time.Millisecond)
	}
	if !staged(nil) || s.routes.live.Load() != first || s.inRecovery() {
		t.Fatal("standby retained after recovery of the active peer")
	}
	failed, bad := stage("aborted")
	press(bad.input, 'B')
	send(bad.control, "path/commit/aborted")
	send(bad.control, "path/test/aborted")
	receivePath(t, ctx, bad.messages, "path/ready/aborted")
	first.colorBound.Store(true)
	send(bad.control, "path/commit/aborted")
	receivePath(t, ctx, bad.messages, "path/declined/aborted")
	first.colorBound.Store(false)
	// The reason for declining cleared, but delayed commits are invalid.
	s.routes.protocol(failed.peer, "path/commit/aborted")
	s.routes.abandon(failed)
	if s.routes.live.Load() != first || s.inRecovery() {
		t.Fatal("failed preflight interrupted active controller")
	}
	p, next := stage("second")
	press(next.input, 'C')
	send(next.control, "path/test/second")
	receivePath(t, ctx, next.messages, "path/ready/second")
	send(next.control, "path/commit/aborted")
	send(next.control, "path/commit/second")
	active := receivePath(t, ctx, next.messages, "path/active/second")
	early := receivePath(t, ctx, next.messages, "probe/")
	if s.routes.live.Load() != p.peer || !s.inRecovery() {
		t.Fatal("wrong active owner or early input grant")
	}
	press(old.input, 'D')
	press(next.input, 'E')
	if parallel {
		id, ok := strings.CutPrefix(active, "path/active/second/")
		if !ok || len(id) != 8 {
			t.Fatal("missing handoff input challenge")
		}
		send(next.input, "sync/"+id)
		// Send the fresh input receipt before acknowledging ownership.
		// The ordered callback alone must never enable an input device.
		accepted := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.handoffEcho
		}
		until := time.Now().Add(time.Second)
		for !accepted() && time.Now().Before(until) {
			time.Sleep(time.Millisecond)
		}
		if !accepted() || !s.inRecovery() || s.input.enabled {
			t.Fatal("early receipt missing or enabled input before ACK")
		}
	} else if active != "path/active/second" {
		t.Fatal("unexpected extension on an older peer")
	}
	send(next.control, "path/ack/second")
	// Echo the fresh ordered challenge, without waiting another RTT
	// for the backup unreliable heartbeat.
	send(next.control, early)
	if !parallel {
		sync := receivePath(t, ctx, next.grants, "sync/")
		send(next.input, sync)
	}
	receivePath(t, ctx, next.grants, "enabled")
	press(next.input, 'F')
	waitKey()
	s.input.mu.Lock()
	defer s.input.mu.Unlock()
	if !slices.Equal(device.seen, []string{"key 65 true", "key 65 false", "key 70 true"}) {
		t.Fatal("stale key or missing release", device.seen)
	}
}

func TestHandoffEchoCannotReplaceAck(t *testing.T) {
	now := time.Now()
	s := &sessionRecovery{supported: true, connected: true, restarting: true, suspended: now}
	early := s.nextProbe(now)
	s.probes[0] = early
	s.pulseReply(early.value, now.Add(time.Millisecond))
	if s.suspended.IsZero() || !s.restarting {
		t.Fatal("resumed before path/ack")
	}
	s.restarting = false
	s.pulseReply(early.value, now.Add(2*time.Millisecond))
	if s.suspended.IsZero() {
		t.Fatal("consumed the same echo twice")
	}
	backup := s.nextProbe(now.Add(3 * time.Millisecond))
	s.probes[1] = backup
	s.pulseReply(backup.value, now.Add(4*time.Millisecond))
	if !s.suspended.IsZero() {
		t.Fatal("backup challenge failed")
	}
}
