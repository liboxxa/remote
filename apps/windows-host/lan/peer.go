package main

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/pion/webrtc/v4"
)

var h264Codec = webrtc.RTPCodecCapability{
	MimeType:     webrtc.MimeTypeH264,
	ClockRate:    90000,
	SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}},
}

func newLANPeer(ip net.IP) (*webrtc.PeerConnection, error) {
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIncludeLoopbackCandidate(ip.IsLoopback())
	settings.SetIPFilter(func(candidate net.IP) bool { return candidate.Equal(ip) })
	settings.SetRemoteIPFilter(func(candidate net.IP) bool {
		return candidate.To4() != nil && (candidate.IsPrivate() || (ip.IsLoopback() && candidate.IsLoopback()))
	})
	settings.SetSCTPMaxMessageSize(1024)
	settings.SetICETimeouts(4*time.Second, 22*time.Second, time.Second)

	return newMediaPeer(settings, webrtc.Configuration{})
}

func newMediaPeer(settings webrtc.SettingEngine, config webrtc.Configuration) (*webrtc.PeerConnection, error) {
	codecs := &webrtc.MediaEngine{}
	if err := codecs.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: h264Codec,
		PayloadType:        102,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if err := codecs.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: opusCodec,
		PayloadType:        111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(codecs))
	return api.NewPeerConnection(config)
}

func answerPeer(ctx context.Context, peer *webrtc.PeerConnection, offerSDP string) (string, error) {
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
	timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	select {
	case <-timeout.Done():
		return "", timeout.Err()
	case <-gathered:
	}
	local := peer.LocalDescription()
	if local == nil {
		return "", errors.New("ICE contained no local description")
	}
	return local.SDP, nil
}

func newConfiguredWANPeer(iceServers []webrtc.ICEServer) (*webrtc.PeerConnection, error) {
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	settings.SetIPFilter(func(candidate net.IP) bool {
		return candidate.IsGlobalUnicast()
	})
	settings.SetRemoteIPFilter(func(candidate net.IP) bool {
		return candidate.IsGlobalUnicast()
	})
	settings.SetRelayAcceptanceMinWait(1500 * time.Millisecond)
	settings.SetSCTPMaxMessageSize(1024)
	settings.SetICETimeouts(4*time.Second, 22*time.Second, time.Second)
	return newMediaPeer(settings, webrtc.Configuration{ICEServers: iceServers})
}
