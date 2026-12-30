package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestHEVCRequiresMainSRSTAndBaseline(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-quality:4\r\na=x-romate-video-settings:1\r\na=x-romate-resolution:1\r\na=x-romate-hevc:1\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102 45\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e033\r\n" +
		"a=rtpmap:45 H265/90000\r\na=fmtp:45 profile-id=1;tier-flag=0;level-id=153;tx-mode=SRST\r\n"
	for _, tc := range []struct {
		from, to string
		want     videoModes
	}{
		{"", "", videoHEVCCap | videoHEVCLarge},
		{"id=153", "id=123", videoHEVCCap}, {"id=153", "id=93", 0},
		{"id=153", "id=153;level-id=153", 0}, {"profile-id=1", "profile-id=2", 0},
		{"tx-mode=SRST", "tx-mode=MRST", 0}, {"SRST", "SRST;sprop-max-don-diff=1", 0},
		{"tier-flag=0", "tier-flag=1", 0}, {"hevc:1", "hevc:0", 0},
		{"recvonly", "sendonly", 0}, {"resolution:1", "resolution:0", 0},
		{"H265/90000", "H265/48000", 0}, {"SAVPF 102 45", "SAVPF 45", 0},
		{"SAVPF 102 45", "SAVPF 102", 0}, {"42e01f", "f4001f", 0},
	} {
		got := receiverVideoModes(strings.Replace(offer, tc.from, tc.to, 1))
		if got&(videoHEVCCap|videoHEVCActive|videoHEVCLarge) != tc.want {
			t.Errorf("replace %q with %q: %x", tc.from, tc.to, got)
		}
	}
}

func TestHEVCRequiresMatchingEncoderHeader(t *testing.T) {
	const common = videoHEVCCap | videoHEVCActive
	for _, tc := range []struct {
		flags, offer videoModes
		accept       bool
	}{
		{common | videoFullHD, 0, true},
		{common | videoUltraHD | videoUltraHD60, videoHEVCLarge, true},
		{common | videoUltraHD, 0, false},
		{videoHEVCActive | videoFullHD, 0, false},
		{common | videoFullHD | videoColorCap | videoColorActive, 0, false},
		{common | videoFullHD | videoAV1Cap | videoAV1Active, 0, false},
		{common | videoFullHD | videoHighRefresh, 0, false},
		{common | videoQuadHD | videoWideRate, videoHEVCLarge, false},
		{common | videoUltraHD | videoUltraHD60 | videoUltraHD120, videoHEVCLarge, false},
	} {
		header := bytes.NewBufferString("RMA7")
		data := []uint32{1920, 1080, uint32(tc.flags), 1, 2, 0, 2, 2, 1920, 1080}
		if err := binary.Write(header, binary.LittleEndian, data); err != nil {
			t.Fatal(err)
		}
		header.WriteByte(1)
		var delivered bool
		err := readVideoFrames(header, tc.flags|tc.offer|videoIndependent|videoResize, func(s media.Sample, _, _ int, _ videoModes) error {
			frame := s.Metadata.(videoFrameInfo)
			delivered = frame.hevcActive && frame.hevcCap
			return nil
		})
		if delivered != tc.accept || errors.Is(err, io.EOF) != tc.accept {
			t.Fatalf("capability %x, delivered %v: %v", tc.flags, delivered, err)
		}
	}
	modes := common | videoIndependent | videoUltraHD | videoUltraHD60
	if modes.maximumKbps() != 40000 || pictureRate(modes, quality60, 2) != 40000 {
		t.Fatal("HEVC 5.1 Main tier bitrate limit")
	}
}

func TestHEVCFragmentationAndRecovery(t *testing.T) {
	v, err := newVideoTrack()
	if err != nil {
		t.Fatal(err)
	}
	baseline := []byte{0, 0, 0, 1, 0x65, 1}
	first := v.packetizer.Packetize(baseline, 3000)
	// A VPS and a fragmented IDR_N_LP. The recovery barrier must not
	// accept a parameter set, a P slice or a continuation on its own.
	v.payload.useCodec(false, true)
	frame := append([]byte{0, 0, 0, 1, 64, 1, 9, 0, 0, 1, 40, 1}, bytes.Repeat([]byte{0x55}, 2800)...)
	packets := v.packetizer.Packetize(frame, 3000)
	v.payload.useCodec(false, false)
	last := v.packetizer.Packetize(baseline, 3000)
	if len(first) != 1 || len(last) != 1 || len(packets) != 4 ||
		last[0].Timestamp-first[0].Timestamp != 6000 || last[0].SequenceNumber-first[0].SequenceNumber != 5 {
		t.Fatal("HEVC switch did not retain one RTP clock and sequence space")
	}
	for i, p := range packets {
		if p.MarshalSize() > 1184 || p.Marker != (i == len(packets)-1) || p.Timestamp-first[0].Timestamp != 3000 {
			t.Fatalf("invalid HEVC packet %d", i)
		}
	}
	now := time.Now()
	v.awaitingIDR, v.retiredAt, v.quality = true, now, newVideoQuality()
	f := videoFrameInfo{hevcActive: true, encoderTimed: true, resolution: 3}
	if v.acceptRefresh(packets[:1], f, now) || v.acceptRefresh(packets[2:], f, now) ||
		v.acceptRefresh([]*rtp.Packet{{Payload: []byte{2, 1, 0x7f}}}, f, now) ||
		!v.acceptRefresh(packets, f, now) || v.awaitingIDR {
		t.Fatal("accepted a dependent HEVC picture or missed the next IDR")
	}
}

func TestHEVCNoPresentationRestoresBaselineOnce(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	c := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	starts := 0
	d := &displayState{client: c, ready: true, pending: -1, hevcCap: true, hevcWanted: true, av1Cap: true, colorCap: true,
		displays: []captureDisplay{{name: "DISPLAY1"}}, stopCapture: func() { starts++ }}
	s := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx), display: d}
	s.input.start(&testInput{})
	s.input.enable()
	now := time.Now()
	if !d.catalog() || len(c.sent) != 4 || c.sent[2] != "display/hevc/active" || !s.pauseDisplay("display/wait", now) {
		t.Fatal(c.sent)
	}
	if !s.checkColor(now.Add(3500*time.Millisecond)) || !s.checkColor(now.Add(4*time.Second)) ||
		d.colorFailed || d.av1Failed || !d.hevcFailed || d.hevcWanted || starts != 1 || s.input.enabled || d.started != now {
		t.Fatal("bad HEVC presentation timeout")
	}
	d.ready = true
	if !d.catalog() || c.sent[len(c.sent)-2] != "display/hevc/fallback" {
		t.Fatal(c.sent)
	}
}
