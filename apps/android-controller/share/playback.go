package main

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

// Optional Android playback capture. No track exists without the local
// per-invitation choice and an Opus receive-only media section. No samples
// are accepted until a verified viewer explicitly unmutes this session.
const maxOpusPacket = 1140

// Request numbers on the wire are positive signed 31-bit values. Keep
// local withdrawal in the same atomic word so new requests cannot race
// an in-progress mute or re-open capture for the current invitation.
const withdrawn uint32 = 1 << 31

func acceptsPlayback(m *sdp.MediaDescription) bool {
	if m.MediaName.Port.Value == 0 {
		return false
	}
	for _, a := range m.Attributes {
		if a.Key != "rtpmap" {
			continue
		}
		args := strings.Fields(a.Value)
		if len(args) == 2 && strings.EqualFold(args[1], "opus/48000/2") && slices.Contains(m.MediaName.Formats, args[0]) {
			return true
		}
	}
	return false
}

type sharePlayback struct {
	track   *webrtc.TrackLocalStaticRTP
	control *webrtc.DataChannel
	request atomic.Uint32
	// The single ordered session channel owns these two fields.
	lastCommand uint32
	lastStart   time.Time
	mu          sync.Mutex
	seq         rtp.Sequencer
	origin      uint32
}

func (a *sharePlayback) register(engine *webrtc.MediaEngine) error {
	codec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
	if err := engine.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: codec, PayloadType: 111}, webrtc.RTPCodecTypeAudio); err != nil {
		return err
	}
	track, err := webrtc.NewTrackLocalStaticRTP(codec, "playback", "mobile")
	if err != nil {
		return err
	}
	a.track = track
	a.seq = rtp.NewRandomSequencer()
	a.origin = uint32(a.seq.NextSequenceNumber()) << 16
	return nil
}

func (a *sharePlayback) bind(pc *webrtc.PeerConnection) error {
	tx, err := pc.AddTransceiverFromTrack(a.track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return err
	}
	go func() {
		for {
			if _, _, err := tx.Sender().ReadRTCP(); err != nil {
				return
			}
		}
	}()
	return nil
}

func (a *sharePlayback) reply(state string, id uint32) {
	if a.control != nil && a.control.BufferedAmount() < 1024 {
		_ = a.control.SendText("audio/" + state + "/" + strconv.FormatUint(uint64(id), 10))
	}
}

func (a *sharePlayback) command(message string, now time.Time) {
	op, raw, ok := strings.Cut(strings.TrimPrefix(message, "audio/"), "/")
	n, err := strconv.ParseUint(raw, 10, 31)
	if !ok || err != nil || n == 0 || strconv.FormatUint(n, 10) != raw || uint32(n) <= a.lastCommand || op != "on" && op != "off" {
		return
	}
	id := uint32(n)
	a.lastCommand = id
	previous := a.request.Load()
	if previous == withdrawn {
		return
	}
	if op == "off" {
		if a.request.CompareAndSwap(previous, 0) {
			a.reply("stopped", id)
		}
		return
	}
	// Bound codec reopens. A failed start leaves only the picture.
	if now.Sub(a.lastStart) < time.Second {
		if a.request.CompareAndSwap(previous, 0) {
			a.reply("failed", id)
		}
		return
	}
	a.lastStart = now
	if !a.request.CompareAndSwap(previous, id) && a.request.Load() != withdrawn {
		a.reply("failed", id)
	}
}

func (s *share) revokeAudio() {
	a := s.playback
	if a == nil || a.request.Swap(withdrawn) == withdrawn || !s.verified.Load() {
		return
	}
	// Verification publishes the session channel. The sender's local gate
	// above does not depend on delivery of this notification.
	if a.control != nil {
		_ = a.control.SendText("audio/revoked")
	}
}

func (s *share) audioRequest() uint32 {
	if s.playback == nil || s.status() <= 0 {
		return 0
	}
	if n := s.playback.request.Load(); n != withdrawn {
		return n
	}
	return 0
}

func (s *share) failAudio(id uint32) {
	if id > 0 && id < withdrawn && s.playback != nil && s.ctx.Err() == nil && s.playback.request.CompareAndSwap(id, 0) {
		s.playback.reply("failed", id)
	}
}

func (s *share) sampleAudio(id uint32, data []byte, pts int64) bool {
	if id == 0 || id != s.audioRequest() || len(data) == 0 || len(data) > maxOpusPacket || pts < 0 {
		return false
	}
	a := s.playback
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.track == nil || id != s.audioRequest() {
		return false
	}
	// Capture timestamps are monotonic microseconds. Do not compress a
	// mute, encoder restart or gap into a burst of queued samples.
	packet := rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: a.seq.NextSequenceNumber(),
		Timestamp: a.origin + uint32(uint64(pts)*48/1000)}, Payload: data}
	return a.track.WriteRTP(&packet) == nil
}
