package main

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

var h264Codec = webrtc.RTPCodecCapability{
	MimeType:     webrtc.MimeTypeH264,
	ClockRate:    90000,
	SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}},
}

func receiverVideoModes(offer string) videoModes {
	var description sdp.SessionDescription
	if err := description.UnmarshalString(offer); err != nil {
		return 0
	}
	version, _ := description.Attribute("x-romate-quality")
	tuning, _ := description.Attribute("x-romate-video-settings")
	ultraHD, _ := description.Attribute("x-romate-uhd")
	ultraHD60, _ := description.Attribute("x-romate-uhd60")
	ultraHD120, _ := description.Attribute("x-romate-uhd120")
	quadHD, _ := description.Attribute("x-romate-qhd")
	qhd1600, _ := description.Attribute("x-romate-qhd1600")
	fastDisplay, _ := description.Attribute("x-romate-high-refresh")
	resolution, _ := description.Attribute("x-romate-resolution")
	embeddedCursor, _ := description.Attribute("x-romate-video-cursor")
	var modes videoModes
	for _, track := range description.MediaDescriptions {
		if track.MediaName.Media != "video" || track.MediaName.Port.Value == 0 {
			continue
		}
		if _, receiveOnly := track.Attribute("recvonly"); !receiveOnly {
			continue
		}
		codecs := (&sdp.SessionDescription{MediaDescriptions: []*sdp.MediaDescription{track}}).GetCodecMap()
		for _, format := range track.MediaName.Formats {
			payload, err := strconv.ParseUint(format, 10, 7)
			if err != nil {
				continue
			}
			codec := codecs[uint8(payload)]
			parameters := strings.Split(strings.ToLower(codec.Fmtp), ";")
			for index := range parameters {
				parameters[index] = strings.TrimSpace(parameters[index])
			}
			if strings.EqualFold(codec.Name, "H264") && codec.ClockRate == 90000 &&
				slices.Contains(parameters, "packetization-mode=1") &&
				slices.Contains(parameters, "level-asymmetry-allowed=1") &&
				slices.Contains(parameters, "profile-level-id=42e01f") {
				if embeddedCursor == "1" {
					modes |= videoEmbeddedCursor
				}
				level60 := slices.Contains(parameters, "max-recv-level=e03c")
				level52 := level60 || slices.Contains(parameters, "max-recv-level=e034")
				level51 := level52 || slices.Contains(parameters, "max-recv-level=e033")
				legacyHighRefresh := ultraHD == "" && quadHD == "" && ultraHD60 == ""
				highRefresh := level51 && (fastDisplay == "1" || legacyHighRefresh)
				if highRefresh {
					modes |= videoHighRefresh
				}
				if version == "4" && (level51 || slices.Contains(parameters, "max-recv-level=e02a")) {
					modes |= videoFullHD
				}
				if tuning == "1" {
					modes |= videoIndependent
					if ultraHD == "1" && level51 {
						modes |= videoUltraHD
						if ultraHD60 == "1" && level52 {
							modes |= videoUltraHD60
							if ultraHD120 == "1" && level60 && highRefresh {
								modes |= videoUltraHD120
							}
						}
					}
					if quadHD == "1" && level51 {
						modes |= videoQuadHD
						if qhd1600 == "1" {
							modes |= videoQHD1600
						}
					}
					if resolution == "1" {
						modes |= videoResize
					}
				}
			}
		}
		break
	}
	return modes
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
	if err := codecs.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: playoutDelayURI}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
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
	// At 80 Mbps, 1024 near-MTU packets cover only about 120 ms of retransmission history.
	registry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptorsWithOptions(codecs, registry,
		webrtc.WithNackResponderOptions(nack.ResponderSize(4096))); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(codecs), webrtc.WithInterceptorRegistry(registry))
	return api.NewPeerConnection(config)
}

func answerPeer(ctx context.Context, peer *webrtc.PeerConnection, offerSDP string) (string, error) {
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
	return gatherAnswer(ctx, peer, gathered, changed)
}

func gatherAnswer(ctx context.Context, peer *webrtc.PeerConnection, gathered, changed <-chan struct{}) (string, error) {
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
	until := start.Add(12 * time.Second)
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
		next := start.Add(4500 * time.Millisecond)
		if (mapped || !wantSTUN && strings.Contains(local.SDP, " typ host")) && (relay || !wantTURN) {
			next = time.Now().Add(350 * time.Millisecond)
		} else if mapped || relay {
			next = start.Add(3 * time.Second)
		}
		if next.Before(until) {
			until = next
			timer.Reset(time.Until(until))
		}
	}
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
