// Package icegather bounds non-trickle answer generation for both senders.
package icegather

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
)

var udpService = regexp.MustCompile(`(?i)^(turn|stun):([a-z0-9.-]+|\[[0-9a-f:.]+\])(:[0-9]{1,5})?(\?transport=udp)?$`)

// UDPBindingURL normalizes the issuer's UDP endpoint for a STUN-only check.
// Pion also gathers a server-reflexive candidate from these URLs during
// normal ICE. Do not downgrade TURN/TCP, TLS or DTLS to a plaintext probe.
func UDPBindingURL(raw string) string {
	if !udpService.MatchString(raw) {
		return ""
	}
	uri, err := stun.ParseURI(strings.ToLower(raw))
	if err != nil || uri.Proto != stun.ProtoTypeUDP || uri.Port < 1 || uri.Port > 65535 {
		return ""
	}
	uri.Scheme = stun.SchemeTypeSTUN
	return uri.String()
}

// Pion binds a STUN socket per eligible local address. A mapping from one
// network says nothing about whether a second address can reach the peer.
// Count actual IPv4 sources, not components or duplicate STUN responses.
// Inspect only Pion's own local description. Do not guess from an obscured
// related address or expect NAT on a separate IPv6 path.
func missingIPv4Mapping(local string) bool {
	hosts := make(map[netip.Addr]bool)
	mapped := make(map[netip.Addr]bool)
	for line := range strings.SplitSeq(local, "\n") {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "1" || !strings.EqualFold(f[2], "udp") || f[6] != "typ" {
			continue
		}
		switch f[7] {
		case "host":
			if addr, err := netip.ParseAddr(f[4]); err == nil && addr.Is4() && addr.IsGlobalUnicast() {
				hosts[addr] = true
			}
		case "srflx":
			if len(f) >= 10 && f[8] == "raddr" {
				if addr, err := netip.ParseAddr(f[9]); err == nil && addr.Is4() {
					mapped[addr] = true
				}
			}
		}
	}
	var present, missing bool
	for addr := range hosts {
		present = present || mapped[addr]
		missing = missing || !mapped[addr]
	}
	return present && missing
}

// Answer starts one offer/answer exchange. The caller owns the peer and
// its candidate handler for the duration of this call. With no usable
// candidate yet, maximum and ctx still bound the wait.
func Answer(ctx context.Context, peer *webrtc.PeerConnection, offerSDP string, restarting bool, maximum time.Duration) (string, error) {
	// An ICE restart can begin gathering when applying the remote offer.
	changed := make(chan struct{}, 1)
	peer.OnICECandidate(func(*webrtc.ICECandidate) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	defer peer.OnICECandidate(nil)
	if err := peer.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer, SDP: offerSDP,
	}); err != nil {
		return "", err
	}
	answer, err := peer.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(answer); err != nil {
		return "", err
	}
	return gatherAnswer(ctx, peer, gathered, changed, restarting, maximum)
}

func gatherAnswer(ctx context.Context, peer *webrtc.PeerConnection, gathered, changed <-chan struct{}, restarting bool, maximum time.Duration) (string, error) {
	var wantSTUN, wantTURN, udpTURN bool
	cfg := peer.GetConfiguration()
	for _, server := range cfg.ICEServers {
		for _, url := range server.URLs {
			scheme, _, _ := strings.Cut(url, ":")
			switch strings.ToLower(scheme) {
			case "stun", "stuns":
				wantSTUN = true
			case "turn", "turns":
				wantTURN = true
				// A quick allocation can beat a lost Binding request's
				// first retransmission. Allow the normal mapping window.
				udpTURN = udpTURN || UDPBindingURL(url) != ""
				wantSTUN = wantSTUN || udpTURN
			}
		}
	}
	if cfg.ICETransportPolicy == webrtc.ICETransportPolicyRelay {
		wantSTUN = false
	}
	start := time.Now()
	until := start.Add(maximum)
	var mappingRetry time.Time
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	for {
		complete := false
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-gathered:
			complete = true
		case <-timer.C:
			complete = true
		case <-changed:
		}
		local := peer.LocalDescription()
		if local == nil || !strings.Contains(local.SDP, "\na=candidate:") {
			if complete {
				return "", errors.New("ICE gathered no usable local candidates")
			}
			continue
		}
		if complete {
			return local.SDP, ctx.Err()
		}
		// Match the receiver's non-trickle offer policy. Leave time for other
		// interfaces and TURN transports, including when one endpoint is down.
		mapped := strings.Contains(local.SDP, " typ srflx")
		relay := strings.Contains(local.SDP, " typ relay")
		now := time.Now()
		if mapped && wantSTUN && !restarting && mappingRetry.IsZero() {
			// A lost first Binding costs 500 ms plus the trip to STUN
			// and back. Estimate that trip once, before any slow relay.
			// Leave 50 ms for jitter, bounded to 700–1000 ms overall.
			wait := now.Sub(start) + 550*time.Millisecond
			mappingRetry = start.Add(max(700*time.Millisecond, min(time.Second, wait)))
		}
		// A restarted peer still needs time for nomination and, on failure,
		// a second relay attempt inside the original recovery deadline.
		hostWait, partialWait, relayWait, settle := 3500*time.Millisecond, 2500*time.Millisecond, 1600*time.Millisecond, 300*time.Millisecond
		if restarting {
			hostWait, partialWait, relayWait, settle = 1900*time.Millisecond, 1400*time.Millisecond, 950*time.Millisecond, 180*time.Millisecond
		}
		next := start.Add(hostWait)
		if (mapped || !wantSTUN) && (relay || !wantTURN) {
			next = now.Add(settle)
			if next.Before(mappingRetry) && missingIPv4Mapping(local.SDP) {
				next = mappingRetry
			}
		} else if relay {
			// With losses at 0 and 500 ms Pion sends Binding again at
			// 1500 ms. On a long path 100 ms may not cover the reply.
			// Use the observed time to the first relay as a bounded
			// allowance. Later events cannot extend an earlier deadline.
			if udpTURN && !restarting {
				relayWait = 1500*time.Millisecond + max(100*time.Millisecond, min(400*time.Millisecond, time.Since(start)))
			}
			next = start.Add(relayWait)
		} else if mapped {
			next = start.Add(partialWait)
		}
		if next.Before(until) {
			until = next
			timer.Reset(time.Until(until))
		}
	}
}
