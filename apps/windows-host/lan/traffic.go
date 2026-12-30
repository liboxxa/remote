package main

import (
	"time"

	"github.com/pion/webrtc/v4"
)

type trafficCounters struct {
	sent, received uint64
}

type trafficPair struct {
	localID string
	remote  trafficEndpoint
}

type trafficEndpoint struct {
	address, protocol string
	port              int32
}

type sessionTraffic struct {
	pairs          map[trafficPair]trafficCounters
	total, relayed uint64
}

func (traffic *sessionTraffic) sample(stats webrtc.StatsReport) bool {
	before := traffic.total
	for _, entry := range stats {
		pair, ok := entry.(webrtc.ICECandidatePairStats)
		if !ok || (pair.BytesSent == 0 && pair.BytesReceived == 0) {
			continue
		}
		local, localOK := stats[pair.LocalCandidateID].(webrtc.ICECandidateStats)
		remote, remoteOK := stats[pair.RemoteCandidateID].(webrtc.ICECandidateStats)
		if !localOK || !remoteOK || local.CandidateType == webrtc.ICECandidateTypeUnknown || remote.CandidateType == webrtc.ICECandidateTypeUnknown {
			continue
		}
		// Pion 保留同一远端地址从 peer-reflexive 升级后的计数，但会更换远端候选 ID。
		endpoint := trafficEndpoint{address: remote.IP, protocol: remote.Protocol, port: remote.Port}
		key := trafficPair{localID: pair.LocalCandidateID, remote: endpoint}
		previous := traffic.pairs[key]
		delta := trafficDelta(pair.BytesSent, previous.sent) + trafficDelta(pair.BytesReceived, previous.received)
		traffic.pairs[key] = trafficCounters{sent: pair.BytesSent, received: pair.BytesReceived}
		traffic.total += delta
		// 每次 TURN 转发经过服务器一次入站和一次出站。
		if local.CandidateType == webrtc.ICECandidateTypeRelay {
			traffic.relayed += 2 * delta
		}
		if remote.CandidateType == webrtc.ICECandidateTypeRelay {
			traffic.relayed += 2 * delta
		}
	}
	return traffic.total != before
}

func trafficDelta(current, previous uint64) uint64 {
	if current < previous {
		return current
	}
	return current - previous
}

func hostLeg(local webrtc.ICECandidateStats) string {
	switch local.CandidateType {
	case webrtc.ICECandidateTypeHost, webrtc.ICECandidateTypeSrflx, webrtc.ICECandidateTypePrflx:
		return "direct"
	case webrtc.ICECandidateTypeRelay:
		switch local.RelayProtocol {
		case "udp", "tcp", "tls":
			return local.RelayProtocol
		}
		return "relay"
	}
	return ""
}

// A TURN allocation can be learned as peer-reflexive before its SDP
// candidate is installed. Only the host can reliably identify this leg.
// Bind the observation to the connection that produced the stats.
func (r *sessionRoutes) reportHostLeg(route *sessionPeer, leg string) bool {
	r.gate.RLock()
	defer r.gate.RUnlock()
	if r.closed || !r.negotiated.Load() || r.live.Load() != route {
		return false
	}
	c := r.streams[sessionChannel]
	return c != nil && c.ReadyState() == webrtc.DataChannelStateOpen &&
		c.BufferedAmount() < 1024 && c.SendText("ice/host/"+leg) == nil
}

func startTrafficReport(peer *webrtc.PeerConnection, recovery *sessionRecovery) func() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		traffic := sessionTraffic{pairs: make(map[trafficPair]trafficCounters)}
		var publishedRelay uint64
		var reportingRelay bool
		emit := func() {
			active := peer
			var route *sessionPeer
			if recovery.routes != nil {
				route = recovery.routes.live.Load()
				active = route.PeerConnection
			}
			stats := active.GetStats()
			if route != nil && recovery.quality != nil {
				if s := active.SCTP(); s != nil && s.Transport() != nil && s.Transport().ICETransport() != nil {
					if selected, ok := s.Transport().ICETransport().GetSelectedCandidatePairStats(); ok {
						if local, ok := stats[selected.LocalCandidateID].(webrtc.ICECandidateStats); ok {
							route.delivery.observeRelay(local, time.Now())
							leg := hostLeg(local)
							if leg != "" && (reportingRelay || leg != "direct") && recovery.routes.reportHostLeg(route, leg) {
								reportingRelay = leg != "direct"
							}
						}
					}
				}
			}
			changed := traffic.sample(stats)
			// NAT 后 Pion 可能只看到对端的 peer-reflexive 地址。取较大的中继估算，避免双端重复记账。
			relay := traffic.relayed
			if remote := recovery.peerRelay.Load(); remote <= 4*traffic.total {
				relay = max(relay, remote)
			}
			if changed || relay > publishedRelay {
				publishedRelay = max(publishedRelay, relay)
				recovery.report.send(hostEvent{Type: "traffic", Bytes: traffic.total, RelayBytes: publishedRelay})
			}
		}
		for {
			select {
			case <-ticker.C:
				emit()
			case <-stop:
				emit()
				return
			}
		}
	}()
	return func() { close(stop); <-done }
}
