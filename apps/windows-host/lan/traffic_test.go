package main

import (
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestHostLegDisclosesOnlySelectedTransport(t *testing.T) {
	for _, test := range []struct {
		kind           webrtc.ICECandidateType
		protocol, want string
	}{
		{webrtc.ICECandidateTypeSrflx, "udp", "direct"},
		{webrtc.ICECandidateTypePrflx, "", "direct"},
		{webrtc.ICECandidateTypeRelay, "udp", "udp"},
		{webrtc.ICECandidateTypeRelay, "tcp", "tcp"},
		{webrtc.ICECandidateTypeRelay, "tls", "tls"},
		{webrtc.ICECandidateTypeRelay, "unexpected/private", "relay"},
		{webrtc.ICECandidateTypeUnknown, "udp", ""},
	} {
		local := webrtc.ICECandidateStats{CandidateType: test.kind, RelayProtocol: test.protocol,
			IP: "192.0.2.1", Port: 1234, URL: "turn:private.invalid"}
		if got := hostLeg(local); got != test.want {
			t.Fatalf("wrong route label: %q", got)
		}
	}
}

func TestSessionTrafficAccumulatesDirectAndRelayPaths(t *testing.T) {
	traffic := sessionTraffic{pairs: make(map[trafficPair]trafficCounters)}
	local := webrtc.ICECandidateStats{CandidateType: webrtc.ICECandidateTypeHost, IP: "192.0.2.1", Port: 8000, Protocol: "udp"}
	remote := webrtc.ICECandidateStats{CandidateType: webrtc.ICECandidateTypePrflx, IP: "192.0.2.2", Port: 8000, Protocol: "udp"}
	turn := webrtc.ICECandidateStats{CandidateType: webrtc.ICECandidateTypeRelay, IP: "192.0.2.3", Port: 50000, Protocol: "udp"}
	direct := webrtc.ICECandidatePairStats{ID: "direct", LocalCandidateID: "local", RemoteCandidateID: "remote", BytesSent: 900, BytesReceived: 100}
	stats := webrtc.StatsReport{"local": local, "remote": remote, "direct": direct}
	check := func(wantTotal, wantRelay uint64) {
		t.Helper()
		if traffic.total != wantTotal || traffic.relayed != wantRelay {
			t.Fatalf("traffic = (%d, %d), want (%d, %d)", traffic.total, traffic.relayed, wantTotal, wantRelay)
		}
	}
	traffic.sample(stats)
	if traffic.sample(stats) {
		t.Fatal("sampling the same counters reported new traffic")
	}
	check(1000, 0)

	remote.CandidateType = webrtc.ICECandidateTypeHost
	direct.ID, direct.RemoteCandidateID, direct.BytesSent = "new-direct", "signaled", 950
	delete(stats, "direct")
	delete(stats, "remote")
	stats["new-direct"], stats["signaled"] = direct, remote
	traffic.sample(stats)
	check(1050, 0)

	stats["turn"] = turn
	relay := webrtc.ICECandidatePairStats{ID: "relay", LocalCandidateID: "local", RemoteCandidateID: "turn", BytesSent: 150, BytesReceived: 50}
	stats["relay"] = relay
	traffic.sample(stats)
	check(1250, 400)

	relay.BytesSent, relay.BytesReceived = 15, 5
	stats["relay"] = relay
	traffic.sample(stats)
	check(1270, 440)
}

func TestSessionTrafficRejectsOutOfRangeRelayHint(t *testing.T) {
	var recovery sessionRecovery
	recovery.message(nil, "traffic/relay/3200", time.Now())
	recovery.message(nil, "traffic/relay/9007199254740992", time.Now())
	recovery.message(nil, "traffic/relay/-1", time.Now())
	if got := recovery.peerRelay.Load(); got != 3200 {
		t.Fatalf("peer relay estimate = %d, want 3200", got)
	}
}
