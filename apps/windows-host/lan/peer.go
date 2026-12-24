package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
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
	qhd120, _ := description.Attribute("x-romate-qhd120")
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
						if level52 && highRefresh && (qhd120 == "1440" || qhd120 == "1600" && qhd1600 == "1") {
							modes |= videoQuadHD120
							if qhd120 == "1600" {
								modes |= videoQHD1600At120
							}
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

func newLANPeer(ip net.IP, delivery *deliveryMeter) (*webrtc.PeerConnection, error) {
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIncludeLoopbackCandidate(ip.IsLoopback())
	settings.SetIPFilter(func(candidate net.IP) bool { return candidate.Equal(ip) })
	settings.SetRemoteIPFilter(func(candidate net.IP) bool {
		return candidate.To4() != nil && (candidate.IsPrivate() || (ip.IsLoopback() && candidate.IsLoopback()))
	})
	settings.SetSCTPMaxMessageSize(1024)
	settings.SetICETimeouts(4*time.Second, 22*time.Second, time.Second)

	return newMediaPeer(settings, webrtc.Configuration{}, delivery)
}

func newMediaPeer(settings webrtc.SettingEngine, config webrtc.Configuration, delivery *deliveryMeter) (*webrtc.PeerConnection, error) {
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
	// Bind below the NACK responder so retransmissions also get new transport
	// sequence numbers. The default interceptors negotiate transport-cc.
	if delivery != nil {
		registry.Add(delivery)
	}
	if err := webrtc.RegisterDefaultInterceptorsWithOptions(codecs, registry,
		webrtc.WithNackResponderOptions(nack.ResponderSize(4096))); err != nil {
		return nil, err
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(codecs), webrtc.WithInterceptorRegistry(registry))
	return api.NewPeerConnection(config)
}

type sessionPeer struct {
	*webrtc.PeerConnection
	pending  atomic.Pointer[deferredRelays]
	delivery deliveryMeter
}

type deferredRelays struct {
	candidates []webrtc.ICECandidateInit
	addresses  map[netip.Addr]bool
}

// A STUN mapping may already admit packets from a TURN server on the same
// IP. Otherwise the first inbound check can reintroduce a deferred relay
// as a peer-reflexive address. Never suppress an advertised direct IP.
func (p *sessionPeer) allowRemote(ip net.IP) bool {
	if !ip.IsGlobalUnicast() {
		return false
	}
	if later := p.pending.Load(); later != nil {
		addr, ok := netip.AddrFromSlice(ip)
		return ok && !later.addresses[addr.Unmap()]
	}
	return true
}

// Defer only valid remote UDP relays. Pion sends connectivity checks as
// soon as it knows the offer, which can open a port-restricted NAT to the
// controller's TURN server before the controller knows our direct address.
// Keep the original offer intact for approval and session verification.
func directOffer(offer string) (string, *deferredRelays) {
	if !strings.Contains(offer, " typ relay") {
		return offer, nil
	}
	var first strings.Builder
	later := &deferredRelays{addresses: make(map[netip.Addr]bool)}
	directIPs := make(map[netip.Addr]bool)
	var direct, end bool
	for line := range strings.SplitAfterSeq(offer, "\n") {
		value := strings.TrimRight(line, "\r\n")
		if value == "a=end-of-candidates" {
			end = true
			continue
		}
		if candidate, ok := strings.CutPrefix(value, "a=candidate:"); ok {
			c, err := ice.UnmarshalCandidate(candidate)
			if err == nil && c.NetworkType().IsUDP() {
				addr, addrErr := netip.ParseAddr(c.Address())
				if c.Type() == ice.CandidateTypeRelay {
					if len(later.candidates) >= 32 || addrErr != nil {
						return offer, nil
					}
					later.candidates = append(later.candidates, webrtc.ICECandidateInit{Candidate: value[2:]})
					later.addresses[addr.Unmap()] = true
					continue
				}
				if addrErr == nil {
					directIPs[addr.Unmap()] = true
				}
				direct = direct || c.Component() == 1
			}
		}
		first.WriteString(line)
	}
	if !direct || len(later.candidates) == 0 {
		return offer, nil
	}
	for ip := range directIPs {
		delete(later.addresses, ip)
	}
	if end {
		later.candidates = append(later.candidates, webrtc.ICECandidateInit{})
	}
	return first.String(), later
}

func (peer *sessionPeer) answer(ctx context.Context, offerSDP string) (string, error) {
	var deferred *deferredRelays
	if config := peer.GetConfiguration(); len(config.ICEServers) > 0 && config.ICETransportPolicy != webrtc.ICETransportPolicyRelay {
		offerSDP, deferred = directOffer(offerSDP)
	}
	peer.pending.Store(deferred)
	sdp, err := answerPeer(ctx, peer.PeerConnection, offerSDP)
	if deferred == nil || err != nil {
		peer.pending.CompareAndSwap(deferred, nil)
		return sdp, err
	}
	generation := peer.RemoteDescription()
	addRelays := func() {
		// A newer offer owns its own filter, even if its answer is still gathering.
		if !peer.pending.CompareAndSwap(deferred, nil) {
			return
		}
		for _, item := range deferred.candidates {
			if peer.RemoteDescription() != generation || peer.SignalingState() != webrtc.SignalingStateStable {
				return
			}
			_ = peer.AddICECandidate(item)
		}
	}
	if strings.Contains(sdp, " typ host") || strings.Contains(sdp, " typ srflx") {
		// Include time for the non-trickle answer to reach the controller.
		time.AfterFunc(1500*time.Millisecond, addRelays)
	} else {
		addRelays()
	}
	return sdp, nil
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
		} else if mapped || relay && !wantSTUN {
			next = start.Add(3 * time.Second)
		}
		if next.Before(until) {
			until = next
			timer.Reset(time.Until(until))
		}
	}
}

func (peer *sessionPeer) wanSettings() webrtc.SettingEngine {
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	settings.SetIPFilter(func(candidate net.IP) bool {
		return candidate.IsGlobalUnicast()
	})
	settings.SetRemoteIPFilter(peer.allowRemote)
	settings.SetRelayAcceptanceMinWait(1500 * time.Millisecond)
	// Pion can already be checking pairs while the answer is gathering
	// and crossing the signaling server. Seven checks (~1.4 s) can expire
	// before the controlling browser starts punching its side of the NAT.
	settings.SetICEMaxBindingRequests(24)
	settings.SetSCTPMaxMessageSize(1024)
	settings.SetICETimeouts(4*time.Second, 22*time.Second, time.Second)
	return settings
}
