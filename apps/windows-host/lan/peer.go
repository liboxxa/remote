package main

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/liboxxa/romate/internal/icegather"
	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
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

var av1Codec = webrtc.RTPCodecCapability{
	MimeType: webrtc.MimeTypeAV1, ClockRate: 90000, SDPFmtpLine: "profile=0;tier=0",
	RTCPFeedback: h264Codec.RTCPFeedback,
}

var hevcCodec = webrtc.RTPCodecCapability{
	MimeType: webrtc.MimeTypeH265, ClockRate: 90000, SDPFmtpLine: "profile-id=1;tier-flag=0;tx-mode=SRST",
	RTCPFeedback: h264Codec.RTCPFeedback,
}

// Require a tested, explicit HEVC Main profile and level. This RTP sender
// supports single-stream, decoding-order transmission without a DONL field.
func hevcLevel(format string) int {
	seen := make(map[string]bool)
	var level int
	for item := range strings.SplitSeq(strings.ToLower(format), ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok || seen[key] {
			return 0
		}
		seen[key] = true
		switch key {
		case "profile-id":
			if value != "1" {
				return 0
			}
		case "tier-flag", "profile-space", "sprop-max-don-diff":
			if value != "0" {
				return 0
			}
		case "tx-mode":
			if value != "srst" {
				return 0
			}
		case "level-id":
			if value != "123" && value != "153" {
				return 0
			}
			level, _ = strconv.Atoi(value)
		}
	}
	if !seen["profile-id"] || !seen["tier-flag"] {
		return 0
	}
	return level
}

// Require an explicit Main profile, tier and level on the same payload.
// A stock WebView offering AV1 level 3.1 has not proved 1080p60 support.
func av1Level(format string) int {
	var main, tier bool
	var level int
	for item := range strings.SplitSeq(strings.ToLower(format), ";") {
		key, value, _ := strings.Cut(strings.TrimSpace(item), "=")
		switch key {
		case "profile":
			if main || value != "0" {
				return 0
			}
			main = true
		case "tier":
			if tier || value != "0" {
				return 0
			}
			tier = true
		case "level-idx":
			if level != 0 || (value != "9" && value != "14") {
				return 0
			}
			level, _ = strconv.Atoi(value)
		}
	}
	if !main || !tier {
		return 0
	}
	return level
}

func colorCodec() webrtc.RTPCodecCapability {
	c := h264Codec
	c.SDPFmtpLine = strings.Replace(c.SDPFmtpLine, "42e01f", "f4001f", 1)
	return c
}

func accepts444(format string) bool {
	var profile, mode, asymmetric bool
	for item := range strings.SplitSeq(strings.ToLower(format), ";") {
		name, value, found := strings.Cut(strings.TrimSpace(item), "=")
		if !found {
			continue
		}
		switch name {
		case "profile-level-id":
			if profile || value != "f4001f" {
				return false
			}
			profile = true
		case "packetization-mode":
			if mode || value != "1" {
				return false
			}
			mode = true
		case "level-asymmetry-allowed":
			if asymmetric || value != "1" {
				return false
			}
			asymmetric = true
		}
	}
	return profile && mode && asymmetric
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
	hz144, _ := description.Attribute("x-romate-hz144")
	qhd144, _ := description.Attribute("x-romate-qhd144")
	uhd144, _ := description.Attribute("x-romate-uhd144")
	resolution, _ := description.Attribute("x-romate-resolution")
	frameEcho, _ := description.Attribute("x-romate-click-frame")
	embeddedCursor, _ := description.Attribute("x-romate-video-cursor")
	color, _ := description.Attribute("x-romate-color")
	av1, _ := description.Attribute("x-romate-av1")
	hevc, _ := description.Attribute("x-romate-hevc")
	wide, _ := description.Attribute("x-romate-wide-rate")
	var modes videoModes
	var colorOffered bool
	var mainLevel, h265Level int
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
			if hevc == "1" && payload >= 35 && strings.EqualFold(codec.Name, "H265") && codec.ClockRate == 90000 {
				h265Level = max(h265Level, hevcLevel(codec.Fmtp))
			}
			if av1 == "1" && payload >= 35 && strings.EqualFold(codec.Name, "AV1") && codec.ClockRate == 90000 {
				mainLevel = max(mainLevel, av1Level(codec.Fmtp))
			}
			if color == "444" && payload >= 35 && strings.EqualFold(codec.Name, "H264") &&
				codec.ClockRate == 90000 && accepts444(codec.Fmtp) {
				colorOffered = true
			}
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
				level61 := slices.Contains(parameters, "max-recv-level=e03d")
				level60 := level61 || slices.Contains(parameters, "max-recv-level=e03c")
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
					// Demand the exact decoder size as well as an AVC level.
					// An older high-refresh offer alone never means 144 Hz.
					if fastDisplay == "1" && hz144 == "1" && level52 && modes&videoFullHD != 0 {
						modes |= video144
						if modes&videoQuadHD120 != 0 {
							if qhd144 == "1440" {
								modes |= videoQuadHD144
							} else if qhd144 == "1600" && level60 && modes&videoQHD1600At120 != 0 {
								modes |= videoQuadHD144 | videoQHD1600At144
							}
						}
						if uhd144 == "1" && level61 && modes&videoUltraHD120 != 0 {
							modes |= videoUltraHD144
						}
					}
					if resolution == "1" {
						modes |= videoResize
						if frameEcho == "1" {
							modes |= videoCaptureClock
						}
					}
				}
			}
		}
		break
	}
	if colorOffered && modes&(videoIndependent|videoResize) == videoIndependent|videoResize {
		modes |= videoColorCap
	}
	if mainLevel != 0 && modes&(videoIndependent|videoResize) == videoIndependent|videoResize {
		modes |= videoAV1Cap
		if mainLevel == 14 {
			modes |= videoAV1Large
		}
	}
	if h265Level != 0 && modes&(videoIndependent|videoResize) == videoIndependent|videoResize {
		modes |= videoHEVCCap
		if h265Level == 153 {
			modes |= videoHEVCLarge
		}
	}
	if wide == "1" && modes&(videoIndependent|videoResize) == videoIndependent|videoResize &&
		modes&(videoUltraHD|videoQuadHD|videoHighRefresh) != 0 {
		modes |= videoWideRate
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
		RTPCodecCapability: colorCodec(), PayloadType: 103,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	if delivery != nil {
		if err := codecs.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: hevcCodec, PayloadType: 105,
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
		if err := codecs.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: av1Codec, PayloadType: 104,
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
		if err := codecs.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeFlexFEC03,
				ClockRate: 90000, SDPFmtpLine: "repair-window=10000000"}, PayloadType: 118,
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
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
		// Pion attaches the repair budget to RTCP before the NACK responder.
		limiter, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
			return repairBudget{delivery}, nil
		})
		if err != nil {
			return nil, err
		}
		registry.Add(limiter)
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
	standby    bool
	turnProxy  *turnProxy
	colorBound atomic.Bool
	av1Bound   atomic.Int32
	hevcBound  atomic.Int32
	pending    atomic.Pointer[deferredRelays]
	delivery   deliveryMeter
}

type deferredRelays struct {
	candidates []webrtc.ICECandidateInit
	addresses  map[netip.Addr]bool
	mapped     bool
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
					if c.Component() == 1 && c.Type() == ice.CandidateTypeServerReflexive {
						later.mapped = true
					}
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
	restarting := peer.standby || peer.CurrentRemoteDescription() != nil
	var deferred *deferredRelays
	if config := peer.GetConfiguration(); len(config.ICEServers) > 0 && config.ICETransportPolicy != webrtc.ICETransportPolicyRelay {
		offerSDP, deferred = directOffer(offerSDP)
	}
	peer.pending.Store(deferred)
	sdp, err := icegather.Answer(ctx, peer.PeerConnection, offerSDP, restarting, 12*time.Second)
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
		headStart := 1500 * time.Millisecond
		if restarting {
			headStart = 950 * time.Millisecond
		} else if deferred.mapped && strings.Contains(sdp, " typ srflx") {
			// The controlling peer can only start punching after receiving
			// the answer. Allow four more check intervals when both STUN
			// lookups worked. Do not extend a relay-only or recovery attempt.
			headStart = 2400 * time.Millisecond
		}
		time.AfterFunc(headStart, addRelays)
	} else {
		addRelays()
	}
	return sdp, nil
}

func answerPeer(ctx context.Context, peer *webrtc.PeerConnection, offerSDP string) (string, error) {
	return icegather.Answer(ctx, peer, offerSDP, peer.CurrentRemoteDescription() != nil, 12*time.Second)
}

func (peer *sessionPeer) wanSettings() webrtc.SettingEngine {
	settings := webrtc.SettingEngine{}
	if peer.turnProxy != nil {
		settings.SetICEProxyDialer(peer.turnProxy)
	}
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
