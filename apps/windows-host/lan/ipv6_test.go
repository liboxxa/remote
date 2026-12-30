package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/webrtc/v4"
)

// Exercise the WAN filters and Pion nomination using IPv6-only addresses.
// Test traffic stays on a private in-memory switch, including the restart.
func TestIPv6DirectAndRestart(t *testing.T) {
	const desktop, phone = "2001:db8:2::10", "2001:db8:2::20"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	router, err := vnet.NewRouter(&vnet.RouterConfig{
		CIDR: "2001:db8:2::/64", MinDelay: 12 * time.Millisecond, LoggerFactory: logging.NewDefaultLoggerFactory(),
	})
	check(err)
	host := &sessionPeer{}
	endpoint := func(session *sessionPeer, ip string) *webrtc.PeerConnection {
		node, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{ip}})
		check(err)
		check(router.AddNet(node))
		settings := session.wanSettings()
		settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
		settings.SetNet(node)
		peer, err := newMediaPeer(settings, webrtc.Configuration{}, nil)
		check(err)
		return peer
	}
	host.PeerConnection = endpoint(host, desktop)
	guest := endpoint(&sessionPeer{}, phone)
	check(router.Start())
	defer router.Stop()
	defer host.Close()
	defer guest.Close()
	got := make(chan string, 4)
	host.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() == sessionChannel {
			dc.OnMessage(func(m webrtc.DataChannelMessage) {
				if m.IsString && (string(m.Data) == "before" || string(m.Data) == "after") {
					_ = dc.SendText(string(m.Data))
				}
			})
		}
	})
	channel, err := guest.CreateDataChannel(sessionChannel, nil)
	check(err)
	opened := make(chan struct{})
	channel.OnOpen(func() { close(opened) })
	channel.OnMessage(func(m webrtc.DataChannelMessage) {
		select {
		case got <- string(m.Data):
		default:
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	var generation string
	for round, ping := range []string{"before", "after"} {
		offer, err := guest.CreateOffer(&webrtc.OfferOptions{ICERestart: round > 0})
		check(err)
		done := webrtc.GatheringCompletePromise(guest)
		check(guest.SetLocalDescription(offer))
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("IPv6 candidate gathering stalled")
		}
		start := time.Now()
		answer, err := host.answer(ctx, guest.LocalDescription().SDP)
		check(err)
		if !strings.Contains(answer, " "+desktop+" ") || !strings.Contains(guest.LocalDescription().SDP, " "+phone+" ") {
			t.Fatal("missing IPv6 host candidates")
		}
		_, ice, _ := strings.Cut(answer, "a=ice-ufrag:")
		current, _, _ := strings.Cut(ice, "\r\n")
		if current == "" || current == generation {
			t.Fatal("answer did not establish a fresh ICE generation")
		}
		generation = current
		check(guest.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}))
		select {
		case <-opened:
		case <-ctx.Done():
			t.Fatal("IPv6 session channel never opened")
		}
		check(channel.SendText(ping))
		select {
		case echo := <-got:
			if echo != ping {
				t.Fatal("stale echo across restart")
			}
		case <-ctx.Done():
			t.Fatal("IPv6 echo timed out", ping)
		}
		pair, err := host.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
		check(err)
		if pair == nil || pair.Local.Address != desktop || pair.Remote.Address != phone ||
			pair.Local.Typ != webrtc.ICECandidateTypeHost || pair.Remote.Typ != webrtc.ICECandidateTypeHost ||
			pair.Local.Protocol != webrtc.ICEProtocolUDP || pair.Remote.Protocol != webrtc.ICEProtocolUDP {
			t.Fatalf("unexpected nominated pair: %v", pair)
		}
		t.Logf("IPv6 %s restart, answer through data echo in %v", ping, time.Since(start))
	}
}

func TestIPv6DeferredRelayAndSharedAddress(t *testing.T) {
	const header = "m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=ice-ufrag:fixture1\r\n"
	const direct = "a=candidate:1 1 udp 100 2001:db8:2::10 5277 typ host\r\n"
	const relay = "a=candidate:2 1 udp 10 2001:db8:2::20 5280 typ relay raddr :: rport 0\r\n"
	peer := &sessionPeer{}
	early, pending := directOffer(header + direct + relay)
	if pending == nil || early != header+direct {
		t.Fatal("missing IPv6 deferred relay")
	}
	peer.pending.Store(pending)
	if peer.allowRemote(net.ParseIP("2001:db8:2::20")) || !peer.allowRemote(net.ParseIP("2001:db8:2::10")) ||
		peer.allowRemote(net.ParseIP("fe80::1234")) || peer.allowRemote(net.ParseIP("ff02::1")) {
		t.Fatal("unexpected address scope during IPv6 nomination")
	}
	_, next := directOffer(header + strings.Replace(direct, "2001:db8:2::10", "2001:0db8:2:0:0:0:0:20", 1) + relay)
	peer.pending.Store(next)
	if next == nil || !peer.allowRemote(net.ParseIP("2001:db8:2::20")) {
		t.Fatal("two forms of one IPv6 address must not block an advertised direct route")
	}
}
