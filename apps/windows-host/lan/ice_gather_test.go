package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// A live interface and a silent TURN endpoint must not consume the entire
// restart budget before the answer can even be published.
func TestAnswerPeerWithSilentTURN(t *testing.T) {
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	guest, err := newLANPeer(net.IPv4(127, 0, 0, 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	if _, err := guest.CreateDataChannel(sessionChannel, nil); err != nil {
		t.Fatal(err)
	}
	offer, err := guest.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(guest)
	if err := guest.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(3 * time.Second):
		t.Fatal("guest gathering timed out")
	}
	engine := webrtc.SettingEngine{}
	engine.SetIncludeLoopbackCandidate(true)
	engine.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	engine.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	host, err := newMediaPeer(engine, webrtc.Configuration{ICEServers: []webrtc.ICEServer{{
		URLs: []string{"turn:" + socket.LocalAddr().String()}, Username: "fixture", Credential: "secret",
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	answer, err := answerPeer(ctx, host, guest.LocalDescription().SDP)
	t.Logf("host candidate with silent TURN ready in %v", time.Since(start))
	if err != nil || !strings.Contains(answer, " typ host") {
		t.Fatalf("lost the working local path: %v", err)
	}
	if err := guest.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	for guest.ConnectionState() != webrtc.PeerConnectionStateConnected {
		select {
		case <-ctx.Done():
			t.Fatal("direct connection failed with TURN unavailable")
		case <-time.After(20 * time.Millisecond):
		}
	}
}
