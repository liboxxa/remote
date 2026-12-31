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
	"github.com/pion/stun/v4"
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
	t.Run("mapped pair opens after the first relay window", func(t *testing.T) {
		runNATPunch(t, 1850*time.Millisecond, 100*time.Millisecond, true, false, restricted, restricted)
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
	t.Helper()
	runNATTrial(t, natTrial{outage: outage, answerDelay: answerDelay, offerRelay: offerRelay,
		wantRelay: wantRelay, hostNAT: hostNAT, controllerNAT: controllerNAT})
}

type natTrial struct {
	outage, answerDelay                     time.Duration
	offerRelay, hostRelay, wantRelay, probe bool
	turnOnly                                bool
	silentDiscovery                         bool
	dualAddress                             bool
	dropBindings                            int32
	pathDelay                               time.Duration
	hostNAT, controllerNAT                  vnet.NATType
}

func TestDirectProbeWithOnlyUDPTURN(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	runNATTrial(t, natTrial{hostNAT: restricted, controllerNAT: restricted, hostRelay: true, offerRelay: true,
		outage: time.Minute, answerDelay: 100 * time.Millisecond, wantRelay: true, probe: true, turnOnly: true})
}

func TestDirectProbeWhenSTUNServiceStopsResponding(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	runNATTrial(t, natTrial{hostNAT: restricted, controllerNAT: restricted, hostRelay: true, offerRelay: true,
		outage: time.Minute, answerDelay: 100 * time.Millisecond, wantRelay: true, probe: true, silentDiscovery: true})
}

func TestOnlyUDPTURNRecoversLostBinding(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	runNATTrial(t, natTrial{hostNAT: restricted, controllerNAT: restricted, hostRelay: true, offerRelay: true,
		outage: 100 * time.Millisecond, turnOnly: true, dropBindings: 1})
}

func TestDistantUDPTURNRecoversBurstLoss(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	runNATTrial(t, natTrial{hostNAT: restricted, controllerNAT: restricted, hostRelay: true, offerRelay: true,
		outage: 450 * time.Millisecond, turnOnly: true, dropBindings: 2, pathDelay: 90 * time.Millisecond})
}

func TestSecondAddressNATPunch(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	for _, name := range []string{"only STUN", "with TURN"} {
		t.Run(name, func(t *testing.T) {
			relay := name == "with TURN"
			runNATTrial(t, natTrial{hostNAT: restricted, controllerNAT: restricted, hostRelay: relay, offerRelay: relay,
				outage: 100 * time.Millisecond, turnOnly: relay, dropBindings: 1, dualAddress: true, pathDelay: 12 * time.Millisecond})
		})
	}
}

func TestDistantSecondAddressNATPunch(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	runNATTrial(t, natTrial{hostNAT: restricted, controllerNAT: restricted,
		outage: 350 * time.Millisecond, dropBindings: 1, dualAddress: true, pathDelay: 140 * time.Millisecond})
}

func TestBothEndpointsGatherTURN(t *testing.T) {
	restricted := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	t.Run("late direct check", func(t *testing.T) {
		runNATTrial(t, natTrial{hostNAT: restricted, controllerNAT: restricted, hostRelay: true, offerRelay: true,
			outage: 1850 * time.Millisecond, answerDelay: 100 * time.Millisecond})
	})
	t.Run("relay remains active during direct probe", func(t *testing.T) {
		addressFilter := vnet.NATType{FilteringBehavior: vnet.EndpointAddrDependent}
		runNATTrial(t, natTrial{hostNAT: addressFilter, controllerNAT: addressFilter, hostRelay: true, offerRelay: true,
			outage: time.Minute, answerDelay: 100 * time.Millisecond, wantRelay: true, probe: true})
	})
}

func runNATTrial(t *testing.T, trial natTrial) {
	hostNAT, controllerNAT := trial.hostNAT, trial.controllerNAT
	outage, answerDelay := trial.outage, trial.answerDelay
	offerRelay, wantRelay := trial.offerRelay, trial.wantRelay
	const stunIP = "192.0.2.10"
	logs := logging.NewDefaultLoggerFactory()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	config := &vnet.RouterConfig{CIDR: "0.0.0.0/0", LoggerFactory: logs}
	if trial.pathDelay > 0 {
		config.MinDelay, config.MaxJitter = trial.pathDelay, 3*time.Millisecond
	} else if hostNAT.MappingBehavior != vnet.EndpointIndependent || controllerNAT.MappingBehavior != vnet.EndpointIndependent {
		config.MinDelay, config.MaxJitter = 28*time.Millisecond, 5*time.Millisecond
	} else if offerRelay && answerDelay > 0 {
		config.MinDelay, config.MaxJitter = 45*time.Millisecond, 3*time.Millisecond
	}
	wan, err := vnet.NewRouter(config)
	check(err)
	endpoint := func(router *vnet.Router, ip string) *vnet.Net {
		ips := []string{ip}
		if trial.dualAddress && ip == "10.0.0.2" {
			ips = append(ips, "10.0.0.3")
		}
		node, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: ips})
		check(err)
		check(router.AddNet(node))
		return node
	}
	var blockedUntil atomic.Int64
	var dropped atomic.Int32
	var lostBindings atomic.Int32
	behindNAT := func(network, inside, outside string, nat vnet.NATType) *vnet.Net {
		nat.MappingLifeTime = time.Minute
		router, err := vnet.NewRouter(&vnet.RouterConfig{
			CIDR: network, StaticIPs: []string{outside}, LoggerFactory: logs, NATType: &nat,
		})
		check(err)
		lossSource := "10.0.0.2"
		if trial.dualAddress {
			lossSource = "10.0.0.3"
		}
		// Drop before translation. A packet that left a disconnected
		// interface cannot create a pinhole in its upstream router.
		router.AddChunkFilter(func(c vnet.Chunk) bool {
			// The first local address can contact the issuer, but cannot
			// reach the other peer. Only the second address loses Binding.
			source := c.SourceAddr().(*net.UDPAddr).IP.String()
			dest := c.DestinationAddr().(*net.UDPAddr).IP.String()
			if trial.dualAddress && inside == "10.0.0.2" && source == inside && dest != stunIP {
				dropped.Add(1)
				return false
			}
			if lostBindings.Load() < trial.dropBindings && source == lossSource && dest == stunIP {
				// Drop early unauthenticated mapping requests. Allow
				// TURN allocation and peer connectivity checks to proceed.
				var msg stun.Message
				if stun.Decode(c.UserData(), &msg) == nil && msg.Type == stun.BindingRequest &&
					!msg.Contains(stun.AttrUsername) && lostBindings.Add(1) <= trial.dropBindings {
					return false
				}
			}
			if source == stunIP || dest == stunIP {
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
	makePeer := func(node *vnet.Net, settings webrtc.SettingEngine, probe bool) *webrtc.PeerConnection {
		settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
		settings.SetNet(node)
		servers := []webrtc.ICEServer{{URLs: []string{"stun:" + stunIP + ":3478"}}}
		if probe && trial.silentDiscovery {
			// The preferred discovery endpoint is silent. Only the UDP
			// relay's Binding service still responds after the network change.
			servers[0].URLs[0] = "stun:" + stunIP + ":3479"
			settings.SetSTUNGatherTimeout(850 * time.Millisecond)
		}
		if trial.turnOnly {
			servers = nil
		}
		if node == phone && offerRelay || node == desktop && trial.hostRelay {
			// Deliberately nominate the first available path, including TURN.
			if node == phone {
				settings.SetRelayAcceptanceMinWait(0)
				settings.SetSrflxAcceptanceMinWait(0)
			}
			servers = append(servers, webrtc.ICEServer{URLs: []string{"turn:" + stunIP + ":3478?transport=udp"},
				Username: "phone", Credential: "fixture"})
		}
		if probe {
			servers = directServers(servers)
		}
		peer, err := newMediaPeer(settings, webrtc.Configuration{ICEServers: servers}, nil)
		check(err)
		return peer
	}
	var peers []*webrtc.PeerConnection
	defer func() {
		for _, peer := range peers {
			_ = peer.Close()
		}
	}()
	connect := func(probe bool) *webrtc.DataChannel {
		host := &sessionPeer{standby: probe}
		host.PeerConnection = makePeer(desktop, host.wanSettings(), probe)
		host.OnDataChannel(func(incoming *webrtc.DataChannel) {
			incoming.OnMessage(func(msg webrtc.DataChannelMessage) {
				if incoming.Label() == sessionChannel && msg.IsString && string(msg.Data) == "check" {
					_ = incoming.SendText("echo")
				}
			})
		})
		peers = append(peers, host.PeerConnection)
		controller := makePeer(phone, webrtc.SettingEngine{}, probe)
		peers = append(peers, controller)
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
		if !probe {
			blockedUntil.Store(start.Add(outage).UnixNano())
		}
		answer, err := host.answer(ctx, controller.LocalDescription().SDP)
		check(err)
		if trial.dualAddress {
			t.Logf("answer after %v", time.Since(start))
			if !strings.Contains(answer, " typ srflx raddr 10.0.0.2 ") ||
				!strings.Contains(answer, " typ srflx raddr 10.0.0.3 ") {
				t.Fatal("missing one of the two virtual mappings")
			}
		}
		if lostBindings.Load() != trial.dropBindings {
			t.Fatal("the fixture did not lose the requested number of mapping requests")
		}
		if !strings.Contains(answer, " typ srflx") || !strings.Contains(controller.LocalDescription().SDP, " typ srflx") {
			t.Fatal("missing virtual STUN mappings")
		}
		if (offerRelay && !probe) != strings.Contains(controller.LocalDescription().SDP, " typ relay") ||
			(trial.hostRelay && !probe) != strings.Contains(answer, " typ relay") {
			t.Fatal("unexpected virtual TURN availability")
		}
		// The controller cannot punch until signaling has delivered the answer.
		time.Sleep(time.Until(start.Add(answerDelay)))
		// Mirror the WebView's delay only when both STUN mappings exist.
		initial, withheld := directOffer(answer)
		check(controller.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: initial}))
		if withheld != nil {
			timer := time.AfterFunc(2400*time.Millisecond, func() {
				for _, candidate := range withheld.candidates {
					_ = controller.AddICECandidate(candidate)
				}
			})
			defer timer.Stop()
		}
		select {
		case <-opened:
			transport := host.SCTP().Transport().ICETransport()
			pair, err := transport.GetSelectedCandidatePair()
			check(err)
			if pair == nil || dropped.Load() == 0 {
				t.Fatal("missing pair or initial outage")
			}
			if trial.dualAddress {
				side, err := controller.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
				check(err)
				if side == nil || side.Local.Typ == webrtc.ICECandidateTypeRelay || side.Remote.Typ == webrtc.ICECandidateTypeRelay ||
					side.Remote.Address != "198.51.100.10" {
					t.Fatal("controller did not select the reachable direct path")
				}
			}
			// A relay may appear as prflx while its advertised address is pending.
			relay := pair.Local.Typ == webrtc.ICECandidateTypeRelay || pair.Remote.Typ == webrtc.ICECandidateTypeRelay ||
				pair.Remote.Address == stunIP
			if relay != (wantRelay && !probe) || (!relay && pair.Remote.Address != "203.0.113.15") {
				t.Fatalf("unexpected relay=%t probe=%t (%d suppressed checks)", relay, probe, dropped.Load())
			}
			selected, ok := transport.GetSelectedCandidatePairStats()
			local, found := host.GetStats()[selected.LocalCandidateID].(webrtc.ICECandidateStats)
			if !ok || !found || local.CandidateType != pair.Local.Typ || hostLeg(local) == "" ||
				(pair.Local.Typ == webrtc.ICECandidateTypeRelay && hostLeg(local) != "udp") {
				t.Fatal("the selected host leg could not be confirmed from ICE statistics")
			}
			t.Logf("data channel ready after %v, relay=%t, host=%s, dropped %d initial checks", time.Since(start), relay, hostLeg(local), dropped.Load())
		case <-ctx.Done():
			t.Fatalf("failed to punch after initial outage, dropped %d checks", dropped.Load())
		}
		return channel
	}
	paths := []*webrtc.DataChannel{connect(false)}
	if trial.probe {
		blockedUntil.Store(0)
		paths = append(paths, connect(true))
	}
	for _, path := range paths {
		echo := make(chan struct{}, 1)
		path.OnMessage(func(msg webrtc.DataChannelMessage) {
			if msg.IsString && string(msg.Data) == "echo" {
				echo <- struct{}{}
			}
		})
		check(path.SendText("check"))
		select {
		case <-echo:
		case <-time.After(2 * time.Second):
			t.Fatal("each selected path must deliver data in both directions")
		}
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
