package main

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

// Run both peers behind separate port-restricted NATs. No packets leave
// the virtual routers. A short initial outage affects the peer path only,
// so STUN reports usable addresses even as connectivity checks are lost.
func TestDelayedNATPunch(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	t.Run("late answer", func(t *testing.T) {
		runNATPunch(t, 2300*time.Millisecond, 2300*time.Millisecond, false, false, restricted, restricted)
	})
	t.Run("fast relay and delayed direct", func(t *testing.T) {
		runNATPunch(t, 550*time.Millisecond, 0, true, false, restricted, restricted)
	})
	t.Run("direct unavailable", func(t *testing.T) {
		runNATPunch(t, time.Minute, 0, true, true, restricted, restricted)
	})
}

func TestMixedNATPunch(t *testing.T) {
	symmetric := vnet.NATType{MappingBehavior: vnet.EndpointAddrPortDependent, FilteringBehavior: vnet.EndpointAddrPortDependent}
	addressFilter := vnet.NATType{FilteringBehavior: vnet.EndpointAddrDependent}
	t.Run("controller symmetric", func(t *testing.T) {
		runNATPunch(t, 120*time.Millisecond, 0, true, false, addressFilter, symmetric)
	})
	t.Run("host symmetric", func(t *testing.T) {
		runNATPunch(t, 120*time.Millisecond, 0, true, false, symmetric, addressFilter)
	})
	t.Run("both symmetric", func(t *testing.T) {
		runNATPunch(t, 120*time.Millisecond, 0, true, true, symmetric, symmetric)
	})
}

func runNATPunch(t *testing.T, outage, answerDelay time.Duration, offerRelay, wantRelay bool, hostNAT, controllerNAT vnet.NATType) {
	const stunIP = "192.0.2.10"
	logs := logging.NewDefaultLoggerFactory()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	config := &vnet.RouterConfig{CIDR: "0.0.0.0/0", LoggerFactory: logs}
	if hostNAT.MappingBehavior != vnet.EndpointIndependent || controllerNAT.MappingBehavior != vnet.EndpointIndependent {
		config.MinDelay, config.MaxJitter = 28*time.Millisecond, 5*time.Millisecond
	}
	wan, err := vnet.NewRouter(config)
	check(err)
	endpoint := func(router *vnet.Router, ip string) *vnet.Net {
		node, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{ip}})
		check(err)
		check(router.AddNet(node))
		return node
	}
	var blockedUntil atomic.Int64
	var dropped atomic.Int32
	behindNAT := func(network, inside, outside string, nat vnet.NATType) *vnet.Net {
		nat.MappingLifeTime = time.Minute
		router, err := vnet.NewRouter(&vnet.RouterConfig{
			CIDR: network, StaticIPs: []string{outside}, LoggerFactory: logs, NATType: &nat,
		})
		check(err)
		// Drop before translation. A packet that left a disconnected
		// interface cannot create a pinhole in its upstream router.
		router.AddChunkFilter(func(c vnet.Chunk) bool {
			if c.SourceAddr().(*net.UDPAddr).IP.String() == stunIP || c.DestinationAddr().(*net.UDPAddr).IP.String() == stunIP {
				return true
			}
			if time.Now().UnixNano() < blockedUntil.Load() {
				dropped.Add(1)
				return false
			}
			return true
		})
		node := endpoint(router, inside)
		check(wan.AddRouter(router))
		return node
	}
	service := endpoint(wan, stunIP)
	desktop := behindNAT("10.0.0.0/24", "10.0.0.2", "198.51.100.10", hostNAT)
	phone := behindNAT("192.168.1.0/24", "192.168.1.5", "203.0.113.15", controllerNAT)
	check(wan.Start())
	defer wan.Stop()
	socket, err := service.ListenPacket("udp4", stunIP+":3478")
	check(err)
	server, err := turn.NewServer(turn.ServerConfig{LoggerFactory: logs, Realm: "virtual",
		AuthHandler: func(attr *turn.RequestAttributes) (string, []byte, bool) {
			return attr.Username, turn.GenerateAuthKey(attr.Username, attr.Realm, "fixture"), attr.Username == "phone"
		},
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: socket, RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
			RelayAddress: net.ParseIP(stunIP), Address: stunIP, Net: service,
		}}},
	})
	check(err)
	defer server.Close()
	makePeer := func(node *vnet.Net, settings webrtc.SettingEngine) *webrtc.PeerConnection {
		settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
		settings.SetNet(node)
		servers := []webrtc.ICEServer{{URLs: []string{"stun:" + stunIP + ":3478"}}}
		if offerRelay && node == phone {
			// Deliberately nominate the first available path, including TURN.
			settings.SetRelayAcceptanceMinWait(0)
			settings.SetSrflxAcceptanceMinWait(0)
			servers = append(servers, webrtc.ICEServer{URLs: []string{"turn:" + stunIP + ":3478?transport=udp"},
				Username: "phone", Credential: "fixture"})
		}
		peer, err := newMediaPeer(settings, webrtc.Configuration{ICEServers: servers}, nil)
		check(err)
		return peer
	}
	host := &sessionPeer{}
	host.PeerConnection = makePeer(desktop, host.wanSettings())
	defer host.Close()
	controller := makePeer(phone, webrtc.SettingEngine{})
	defer controller.Close()
	channel, err := controller.CreateDataChannel(sessionChannel, nil)
	check(err)
	opened := make(chan struct{})
	channel.OnOpen(func() { close(opened) })
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	offer, err := controller.CreateOffer(nil)
	check(err)
	complete := webrtc.GatheringCompletePromise(controller)
	check(controller.SetLocalDescription(offer))
	select {
	case <-complete:
	case <-ctx.Done():
		t.Fatal("controller failed to gather")
	}
	start := time.Now()
	blockedUntil.Store(start.Add(outage).UnixNano())
	answer, err := host.answer(ctx, controller.LocalDescription().SDP)
	check(err)
	if !strings.Contains(answer, " typ srflx") || !strings.Contains(controller.LocalDescription().SDP, " typ srflx") {
		t.Fatal("missing virtual STUN mappings")
	}
	if offerRelay != strings.Contains(controller.LocalDescription().SDP, " typ relay") {
		t.Fatal("unexpected virtual TURN availability")
	}
	// The controller cannot punch until signaling has delivered the answer.
	time.Sleep(time.Until(start.Add(answerDelay)))
	check(controller.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}))
	select {
	case <-opened:
		pair, err := host.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
		check(err)
		if dropped.Load() == 0 || pair == nil || pair.Local.Typ == webrtc.ICECandidateTypeRelay ||
			(pair.Remote.Typ == webrtc.ICECandidateTypeRelay) != wantRelay ||
			(!wantRelay && pair.Remote.Address != "203.0.113.15") {
			t.Fatalf("wanted relay=%t, got %v (%d suppressed checks)", wantRelay, pair, dropped.Load())
		}
		t.Logf("data channel ready after %v, relay=%t, dropped %d initial checks", time.Since(start), wantRelay, dropped.Load())
	case <-ctx.Done():
		t.Fatalf("failed to punch after initial outage, dropped %d checks", dropped.Load())
	}
}

func TestDirectOfferGuards(t *testing.T) {
	const header = "m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=ice-ufrag:abc123\r\n"
	const direct = "a=candidate:1 1 udp 100 192.0.2.1 5277 typ srflx raddr 10.0.0.1 rport 4321\r\n"
	const relay = "a=candidate:2 1 udp 10 192.0.2.3 5280 typ relay raddr 0.0.0.0 rport 0 ufrag abc123\r\n"
	const end = "a=end-of-candidates\r\n"
	for _, offer := range []string{header + relay + end, header + direct + end, header + direct + strings.Repeat(relay, 33)} {
		if early, later := directOffer(offer); early != offer || later != nil {
			t.Fatal("relay-only, direct-only and oversized sets must use the original offer")
		}
	}
	early, later := directOffer(header + direct + relay + end)
	if early != header+direct || later == nil || len(later.candidates) != 2 || later.candidates[0].Candidate != strings.TrimSpace(relay[2:]) || later.candidates[1].Candidate != "" {
		t.Fatalf("unexpected split: %q, %v", early, later)
	}
	peer := &sessionPeer{}
	peer.pending.Store(later)
	if peer.allowRemote(net.ParseIP("192.0.2.3")) || !peer.allowRemote(net.ParseIP("192.0.2.1")) ||
		!peer.allowRemote(net.ParseIP("2001:db8::1")) || peer.allowRemote(net.ParseIP("127.0.0.1")) {
		t.Fatal("filter must apply only to pending relay IPs and retain the WAN address policy")
	}
	_, next := directOffer(header + relay + strings.Replace(direct, "192.0.2.1", "192.0.2.3", 1) + end)
	peer.pending.Store(next)
	if next == nil || peer.pending.CompareAndSwap(later, nil) || !peer.allowRemote(net.ParseIP("192.0.2.3")) {
		t.Fatal("a stale answer must not affect a newer offer or mask a direct IP shared with TURN")
	}
	peer.pending.Store(nil)
	if !peer.allowRemote(net.ParseIP("192.0.2.3")) || peer.allowRemote(net.ParseIP("169.254.1.2")) {
		t.Fatal("WAN address policy did not resume")
	}
}
