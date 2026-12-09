package signaling

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	"github.com/pion/logging"
	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

func TestTemporaryTURNCredentialsRelayWebRTC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	secret := token(t)
	logs := logging.NewDefaultLoggerFactory()
	server, err := turn.NewServer(turn.ServerConfig{
		Realm:         "romate-test",
		LoggerFactory: logs,
		AuthHandler:   turn.LongTermTURNRESTAuthHandler(secret, logs.NewLogger("test")),
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn: socket,
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
				RelayAddress: net.IPv4(127, 0, 0, 1),
				Address:      "127.0.0.1",
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ice, err := NewICE("", fmt.Sprintf("turn:%s?transport=udp", socket.LocalAddr()), secret)
	if err != nil {
		t.Fatal(err)
	}
	enrollment := token(t)
	handler, err := New(enrollment, ice, nil)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewTLSServer(handler)
	defer httpServer.Close()
	svc := rendezvous.Client{Origin: httpServer.URL, HTTP: httpServer.Client()}
	room, err := rendezvous.NewInvitation()
	if err != nil {
		t.Fatal(err)
	}
	host := token(t)
	guest, err := room.GuestToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Register(ctx, room.ID, enrollment, rendezvous.Registration{Host: host, Guest: guest}); err != nil {
		t.Fatal(err)
	}

	setup := func(token string) *webrtc.PeerConnection {
		t.Helper()
		config, err := svc.Candidates(ctx, room.ID, token)
		if err != nil || len(config.Servers) != 1 {
			t.Fatalf("room ICE config: %v", err)
		}
		cfg := config.Servers[0]
		relayURL, err := url.Parse(cfg.URLs[0])
		if err != nil || relayURL.Scheme != "turn" {
			t.Fatal("expected TURN server URL")
		}
		settings := webrtc.SettingEngine{}
		settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		settings.SetIncludeLoopbackCandidate(true)
		api := webrtc.NewAPI(webrtc.WithSettingEngine(settings))
		peer, err := api.NewPeerConnection(webrtc.Configuration{
			ICETransportPolicy: webrtc.ICETransportPolicyRelay,
			ICEServers:         []webrtc.ICEServer{{URLs: cfg.URLs, Username: cfg.Username, Credential: cfg.Credential}},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		return peer
	}

	caller, callee := setup(guest), setup(host)
	received := make(chan string, 1)
	callee.OnDataChannel(func(channel *webrtc.DataChannel) {
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if message.IsString {
				received <- string(message.Data)
			}
		})
	})
	channel, err := caller.CreateDataChannel("romate-relay-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	channel.OnOpen(func() { sent <- channel.SendText("TURN data channel") })

	gather := func(peer *webrtc.PeerConnection, description webrtc.SessionDescription) webrtc.SessionDescription {
		t.Helper()
		done := webrtc.GatheringCompletePromise(peer)
		if err := peer.SetLocalDescription(description); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		local := peer.LocalDescription()
		if local == nil || !strings.Contains(local.SDP, " typ relay") || strings.Contains(local.SDP, " typ host") {
			t.Fatal("expected only relay ICE candidates")
		}
		return *local
	}
	offer, err := caller.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := callee.SetRemoteDescription(gather(caller, offer)); err != nil {
		t.Fatal(err)
	}
	answer, err := callee.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := caller.SetRemoteDescription(gather(callee, answer)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("TURN data channel did not open")
	}
	select {
	case got := <-received:
		if got != "TURN data channel" {
			t.Fatalf("unexpected relayed data: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("TURN data channel did not carry the message")
	}
}
