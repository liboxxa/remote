package main

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

// A live interface and a silent TURN endpoint must not consume the entire
// restart budget before the answer can even be published.
func TestAnswerPeerWithSilentTURN(t *testing.T) {
	testPartialGather(t, false, false)
}

func TestAnswerPeerWithSilentSTUN(t *testing.T) {
	testPartialGather(t, true, false)
}

func TestGatherProxiedRelayWithSilentSTUN(t *testing.T) {
	testPartialGather(t, true, true)
}

func testPartialGather(t *testing.T, haveRelay, proxy bool) {
	var connections atomic.Int32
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
	servers := []webrtc.ICEServer{{URLs: []string{"turn:" + socket.LocalAddr().String()}, Username: "fixture", Credential: "secret"}}
	if haveRelay {
		// A UDP TURN server can also supply a valid STUN mapping. Use
		// TCP only so the missing UDP mapping is genuine.
		relay, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer relay.Close()
		server, err := turn.NewServer(turn.ServerConfig{Realm: "local-ice-test",
			AuthHandler: func(attr *turn.RequestAttributes) (string, []byte, bool) {
				return attr.Username, turn.GenerateAuthKey(attr.Username, attr.Realm, "secret"), attr.Username == "fixture"
			},
			ListenerConfigs: []turn.ListenerConfig{{Listener: relay, RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
				RelayAddress: net.IPv4(127, 0, 0, 1), Address: "127.0.0.1",
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		servers[0].URLs = []string{"turn:" + relay.Addr().String() + "?transport=tcp"}
		servers = append(servers, webrtc.ICEServer{URLs: []string{"stun:" + socket.LocalAddr().String()}})
		if proxy {
			via := localConnectionFixture(t, relay.Addr().String(), &connections)
			defer via.Close()
			serverURL, err := parseNetworkProxy(via.URL)
			if err != nil {
				t.Fatal(err)
			}
			engine.SetICEProxyDialer(newTurnProxy(serverURL, servers))
		}
	}
	host, err := newMediaPeer(engine, webrtc.Configuration{ICEServers: servers}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	answer, err := answerPeer(ctx, host, guest.LocalDescription().SDP)
	t.Logf("partial gather, TURN available=%t ready in %v", haveRelay, time.Since(start))
	if elapsed := time.Since(start); elapsed > 4300*time.Millisecond || haveRelay && elapsed > 2500*time.Millisecond {
		t.Fatal("partial gather was not bounded")
	}
	if strings.Contains(answer, " typ srflx") {
		t.Fatal("unexpected mapping bypassed the unresponsive server")
	}
	if haveRelay && !strings.Contains(answer, " typ relay") {
		t.Fatal("missed working TURN")
	}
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
	// A restart has only the remainder of the 20 s recovery budget, and
	// must leave time for a second attempt on a different transport.
	offer, err = guest.CreateOffer(&webrtc.OfferOptions{ICERestart: true})
	if err != nil {
		t.Fatal(err)
	}
	gathered = webrtc.GatheringCompletePromise(guest)
	if err = guest.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(3 * time.Second):
		t.Fatal("guest restart gathering timed out")
	}
	start = time.Now()
	restart, err := answerPeer(t.Context(), host, guest.LocalDescription().SDP)
	t.Logf("restart partial gather, TURN available=%t ready in %v", haveRelay, time.Since(start))
	if haveRelay && !strings.Contains(restart, " typ relay") {
		t.Fatal("restart lost working TURN")
	}
	if proxy && connections.Load() < 2 {
		t.Fatal("gather or restart did not use the selected proxy")
	}
	if err != nil || !strings.Contains(restart, " typ host") || time.Since(start) > 3*time.Second {
		t.Fatalf("restart exhausted the retry budget: %v", err)
	}
	if err = checkRestartDescription(answer, restart); err != nil {
		t.Fatal(err)
	}
	if err = guest.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: restart}); err != nil {
		t.Fatal(err)
	}
}
