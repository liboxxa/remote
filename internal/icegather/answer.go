// Package icegather bounds non-trickle answer generation for both senders.
package icegather

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
)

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
	var wantSTUN, wantTURN bool
	for _, server := range peer.GetConfiguration().ICEServers {
		for _, url := range server.URLs {
			scheme, _, _ := strings.Cut(url, ":")
			switch strings.ToLower(scheme) {
			case "stun", "stuns":
				wantSTUN = true
			case "turn", "turns":
				wantTURN = true
			}
		}
	}
	start := time.Now()
	until := start.Add(maximum)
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
		// A restarted peer still needs time for nomination and, on failure,
		// a second relay attempt inside the original recovery deadline.
		hostWait, partialWait, relayWait, settle := 3500*time.Millisecond, 2500*time.Millisecond, 1600*time.Millisecond, 300*time.Millisecond
		if restarting {
			hostWait, partialWait, relayWait, settle = 1900*time.Millisecond, 1400*time.Millisecond, 950*time.Millisecond, 180*time.Millisecond
		}
		next := start.Add(hostWait)
		if (mapped || !wantSTUN && strings.Contains(local.SDP, " typ host")) && (relay || !wantTURN) {
			next = time.Now().Add(settle)
		} else if relay {
			// A TCP/TLS TURN allocation can succeed while all UDP STUN
			// requests time out. Give direct discovery several retries but
			// do not make both endpoints pay the full host-only wait.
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
