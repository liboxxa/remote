package signaling

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	"github.com/pion/logging"
	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestTemporaryTURNCredentialsRelayWebRTC(t *testing.T) {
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
	verifyTURNRelayWebRTC(t, fmt.Sprintf("turn:%s?transport=udp", socket.LocalAddr()), secret)
}

func TestExternalTURNRelayWebRTC(t *testing.T) {
	urls := strings.Fields(os.Getenv("ROMATE_TEST_TURN_URLS"))
	if len(urls) == 0 {
		t.Skip("set ROMATE_TEST_TURN_URLS to run against a dedicated TURN server")
	}
	secret := os.Getenv("ROMATE_TEST_TURN_SECRET")
	for _, relayURL := range urls {
		t.Run(relayURL, func(t *testing.T) {
			verifyTURNRelayWebRTC(t, relayURL, secret)
		})
	}
}

func verifyTURNRelayWebRTC(t *testing.T, relayURL, secret string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ice, err := NewICE("", relayURL, secret)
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
		if len(cfg.URLs) != 1 || cfg.URLs[0] != relayURL {
			t.Fatal("the signaling service did not provide the specified TURN transport")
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
	video, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "screen", "romate-test",
	)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := caller.AddTrack(video)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			if _, _, err := sender.ReadRTCP(); err != nil {
				return
			}
		}
	}()
	relayedVideo := make(chan []byte, 1)
	callee.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if packet, _, err := track.ReadRTP(); err == nil {
			relayedVideo <- packet.Payload
		}
	})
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
	expected := []byte{0x65, 0x88, 0x84, 0x21}
	if err := video.WriteSample(media.Sample{Data: append([]byte{0, 0, 0, 1}, expected...),
		Duration: time.Second / 30}); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-relayedVideo:
		if !bytes.Equal(data, expected) {
			t.Fatal("TURN did not relay the H.264 payload intact")
		}
	case <-ctx.Done():
		t.Fatal("TURN did not relay the video RTP packet")
	}
}
