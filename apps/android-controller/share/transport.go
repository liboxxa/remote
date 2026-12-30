// The mobile sender only accepts an explicitly confirmed, receive-only
// offer. It has no input, clipboard, file or capture APIs. The Android
// foreground service owns the consent token, screen surface and codec.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/liboxxa/romate/internal/icegather"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/sdp/v3"
	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
)

const (
	initialBPS    = 1600000
	minBPS        = 300000
	maxBPS        = 3800000
	maxAccessUnit = 512 << 10
)

func main() {}

func viewerOffer(offer string) (bool, bool) {
	if len(offer) > 48<<10 || strings.Count(offer, "a=candidate:") > 128 {
		return false, false
	}
	var session sdp.SessionDescription
	if session.Unmarshal([]byte(offer)) != nil {
		return false, false
	}
	var video, audio, data int
	var opus bool
	for _, m := range session.MediaDescriptions {
		switch m.MediaName.Media {
		case "video", "audio":
			if _, ok := m.Attribute("recvonly"); !ok {
				return false, false
			}
			for _, dir := range []string{"sendrecv", "sendonly", "inactive"} {
				if _, ok := m.Attribute(dir); ok {
					return false, false
				}
			}
			if m.MediaName.Media == "video" {
				video++
			} else {
				audio++
				opus = acceptsPlayback(m)
			}
		case "application":
			data++
		default:
			return false, false
		}
	}
	return video == 1 && audio <= 1 && data == 1, opus
}

// Only the pinned service supplies ICE servers. Parse this subset of its
// reply, never an entire peer configuration controlled by the invitation.
func readServers(encoded []byte) ([]webrtc.ICEServer, error) {
	var servers []webrtc.ICEServer
	bad := errors.New("invalid ICE configuration")
	if len(encoded) > 8192 || json.Unmarshal(encoded, &servers) != nil || servers == nil || len(servers) > 12 {
		return nil, bad
	}
	total := 0
	for _, v := range servers {
		total += len(v.URLs)
		if len(v.URLs) == 0 || total > 24 {
			return nil, bad
		}
		for _, url := range v.URLs {
			if _, err := stun.ParseURI(url); err != nil || len(url) > 512 {
				return nil, bad
			}
		}
	}
	return servers, nil
}

type share struct {
	ctx       context.Context
	cancel    context.CancelFunc
	started   atomic.Bool
	claimed   atomic.Bool
	verified  atomic.Bool
	connected atomic.Bool
	refresh   atomic.Bool
	pacing    *sharePacer
	video     *webrtc.TrackLocalStaticRTP
	playback  *sharePlayback
	viewer    *webrtc.DataChannel
	probe     atomic.Uint64
	pointer   sharePointer
	writeMu   sync.Mutex
	h264      codecs.H264Payloader
	sequence  rtp.Sequencer
	origin    uint32
}

func newShare(allowPlayback bool) *share {
	ctx, cancel := context.WithCancel(context.Background())
	s := &share{ctx: ctx, cancel: cancel, sequence: rtp.NewRandomSequencer()}
	// Parameter sets must not be cached across borrowed codec buffers.
	s.h264.DisableStapA = true
	s.origin = uint32(s.sequence.NextSequenceNumber()) << 16
	s.pacing = &sharePacer{NoOpPacer: gcc.NewNoOpPacer(), ctx: ctx}
	s.pacing.SetTargetBitrate(initialBPS)
	if allowPlayback {
		s.playback = &sharePlayback{}
	}
	return s
}

func (s *share) close() { s.cancel() }

// Negative means ended, zero means wait, positive means ready to send
// at the indicated encoder rate. Leave headroom for RTP, RTX and ICE.
func (s *share) status() int {
	if s.ctx.Err() != nil {
		return -1
	}
	if !s.connected.Load() || !s.verified.Load() {
		return 0
	}
	rate := int(s.pacing.bps.Load()) * 8 / 10000
	if s.playback != nil {
		if n := s.playback.request.Load(); n != 0 && n != withdrawn {
			rate = max(160, rate-64)
		}
	}
	return rate
}

func (s *share) answer(encoded []byte, offer string) (string, error) {
	if !s.started.CompareAndSwap(false, true) || s.ctx.Err() != nil {
		return "", errors.New("inactive share")
	}
	ok := false
	defer func() {
		if !ok {
			s.close()
		}
	}()
	valid, opus := viewerOffer(offer)
	if !valid {
		return "", errors.New("receive-only offer required")
	}
	servers, err := readServers(encoded)
	if err != nil {
		return "", err
	}
	codec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
		SDPFmtpLine:  "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		RTCPFeedback: []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}}}
	engine := &webrtc.MediaEngine{}
	if opus && s.playback != nil {
		if err = s.playback.register(engine); err != nil {
			return "", err
		}
	}
	if err = engine.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: codec, PayloadType: 102}, webrtc.RTPCodecTypeVideo); err != nil {
		return "", err
	}
	reg := &interceptor.Registry{}
	controller, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		return gcc.NewSendSideBWE(gcc.SendSideBWEInitialBitrate(initialBPS), gcc.SendSideBWEMinBitrate(minBPS),
			gcc.SendSideBWEMaxBitrate(maxBPS), gcc.SendSideBWEPacer(s.pacing))
	})
	if err != nil {
		return "", err
	}
	reg.Add(controller)
	if err = webrtc.ConfigureTWCCHeaderExtensionSender(engine, reg); err != nil {
		return "", err
	}
	if err = webrtc.RegisterDefaultInterceptors(engine, reg); err != nil {
		return "", err
	}
	var settings webrtc.SettingEngine
	settings.SetICETimeouts(4*time.Second, 12*time.Second, time.Second)
	// Stay available for direct checks while the non-trickle answer
	// travels back. Keep the relay for a NAT that cannot connect directly.
	settings.SetICEMaxBindingRequests(24)
	settings.SetRelayAcceptanceMinWait(1500 * time.Millisecond)
	settings.SetSCTPMaxMessageSize(1024)
	settings.SetSCTPMaxReceiveBufferSize(64 << 10)
	api := webrtc.NewAPI(webrtc.WithMediaEngine(engine), webrtc.WithSettingEngine(settings), webrtc.WithInterceptorRegistry(reg))
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: servers})
	if err != nil {
		return "", err
	}
	go func() {
		<-s.ctx.Done()
		_ = pc.Close()
	}()
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		s.connected.Store(state == webrtc.PeerConnectionStateConnected)
		switch state {
		case webrtc.PeerConnectionStateConnected:
			s.refresh.Store(true)
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.close()
		}
	})
	pc.OnDataChannel(s.channel)
	s.video, err = webrtc.NewTrackLocalStaticRTP(codec, "screen", "mobile")
	if err != nil {
		return "", err
	}
	transceiver, err := pc.AddTransceiverFromTrack(s.video, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return "", err
	}
	if opus && s.playback != nil {
		if err = s.playback.bind(pc); err != nil {
			return "", err
		}
	}
	answer, err := icegather.Answer(s.ctx, pc, offer, false, 4500*time.Millisecond)
	if err != nil {
		return "", err
	}
	if !strings.Contains(answer, "a=sendonly") || len(answer) > 48<<10 || s.ctx.Err() != nil {
		return "", errors.New("no local media path")
	}
	go s.receiveReports(transceiver.Sender())
	ok = true
	go func() {
		select {
		case <-s.ctx.Done():
		case <-time.After(25 * time.Second):
			if !s.verified.Load() {
				s.close()
			}
		}
	}()
	return answer, nil
}

func (s *share) receiveReports(sender *webrtc.RTPSender) {
	for s.ctx.Err() == nil {
		reports, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, report := range reports {
			switch report.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				s.refresh.Store(true)
			}
		}
	}
}

// Other data channels exist for compatibility with the common viewer. Do
// not send grants, register control handlers or process remote payloads.
func (s *share) channel(c *webrtc.DataChannel) {
	if c.Label() != "romate-session/1" {
		_ = c.Close()
		return
	}
	if !c.Ordered() || c.MaxPacketLifeTime() != nil || c.MaxRetransmits() != nil || !s.claimed.CompareAndSwap(false, true) {
		s.close()
		return
	}
	s.viewer = c
	seq := &s.probe
	var acked atomic.Uint64
	playback := s.playback
	if playback != nil && playback.track != nil {
		playback.control = c
	} else {
		playback = nil
	}
	c.OnClose(s.close)
	c.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !msg.IsString || len(msg.Data) > 64 {
			return
		}
		value := string(msg.Data)
		if strings.HasPrefix(value, "point/") && s.status() > 0 {
			s.pointer.offer(value, seq.Load(), acked.Load(), time.Now())
			return
		}
		if playback != nil && s.verified.Load() && strings.HasPrefix(value, "audio/") {
			playback.command(value, time.Now())
			return
		}
		switch value {
		case "stop":
			s.close()
		case "quality/keyframe", "quality/stalled", "quality/stalled/1":
			s.refresh.Store(true)
		default:
			if key, ok := strings.CutPrefix(value, "probe/"); ok {
				n, err := strconv.ParseUint(key, 16, 64)
				upper := seq.Load()
				if err == nil && n > acked.Load() && n <= upper && upper-n < 6 {
					acked.Store(n)
					if !s.verified.Swap(true) && playback != nil && playback.request.Load() != withdrawn {
						_ = c.SendText("audio/1")
					}
				}
			}
		}
	})
	c.OnOpen(func() {
		if err := c.SendText("recover/1"); err != nil {
			s.close()
			return
		}
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			if s.ctx.Err() != nil {
				return
			}
			n := seq.Add(1)
			if n-acked.Load() > 7 || c.BufferedAmount() > 4096 || c.SendText("probe/"+strconv.FormatUint(n, 16)) != nil {
				s.close()
				return
			}
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
}

// A frame is borrowed from MediaCodec until this call returns. No Android
// references or encoder buffers are retained after the JNI call.
func (s *share) frame(data []byte, pts int64) bool {
	if len(data) == 0 || len(data) > maxAccessUnit || pts < 0 || s.status() <= 0 {
		return false
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.status() <= 0 || s.video == nil {
		return false
	}
	payloads := s.h264.Payload(1140, data)
	timestamp := s.origin + uint32(uint64(pts)*9/100)
	for i, payload := range payloads {
		if s.status() <= 0 {
			return false
		}
		packet := rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: s.sequence.NextSequenceNumber(),
			Timestamp: timestamp, Marker: i+1 == len(payloads)}, Payload: payload}
		if err := s.video.WriteRTP(&packet); err != nil {
			return false
		}
	}
	return len(payloads) != 0
}

// Keep pacing synchronous so a slow link exerts backpressure on the
// encoder drain instead of building an unbounded queue of old pictures.
type sharePacer struct {
	*gcc.NoOpPacer
	ctx context.Context
	mu  sync.Mutex
	due time.Time
	bps atomic.Int64
}

func (p *sharePacer) SetTargetBitrate(bps int) { p.bps.Store(int64(max(minBPS, min(maxBPS, bps)))) }
func (p *sharePacer) Write(h *rtp.Header, b []byte, a interceptor.Attributes) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	now := time.Now()
	if wait := p.due.Sub(now); wait > 2*time.Millisecond {
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-p.ctx.Done():
			timer.Stop()
			return 0, p.ctx.Err()
		}
	}
	if p.due.Before(now.Add(-8 * time.Millisecond)) {
		p.due = now.Add(-8 * time.Millisecond)
	}
	p.due = p.due.Add(time.Duration(len(b)+64) * 8 * time.Second / time.Duration(p.bps.Load()))
	return p.NoOpPacer.Write(h, b, a)
}
