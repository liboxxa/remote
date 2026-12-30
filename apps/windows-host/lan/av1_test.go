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

func TestAV1RequiresMainAndBaseline(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-quality:4\r\na=x-romate-video-settings:1\r\na=x-romate-resolution:1\r\na=x-romate-av1:1\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102 41\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e033\r\n" +
		"a=rtpmap:41 AV1/90000\r\na=fmtp:41 level-idx=14;profile=0;tier=0\r\n"
	for _, tc := range []struct {
		from, to string
		want     videoModes
	}{
		{"", "", videoAV1Cap | videoAV1Large},
		{"idx=14", "idx=9", videoAV1Cap},
		{"idx=14", "idx=5", 0}, {"idx=14", "idx=14;level-idx=14", 0},
		{"av1:1", "av1:0", 0}, {"profile=0", "profile=1", 0}, {"tier=0", "tier=1", 0},
		{"recvonly", "sendonly", 0}, {"resolution:1", "resolution:0", 0},
		{"AV1/90000", "AV1/48000", 0}, {"SAVPF 102 41", "SAVPF 41", 0},
		{"SAVPF 102 41", "SAVPF 102", 0}, {"42e01f", "f4001f", 0},
	} {
		got := receiverVideoModes(strings.Replace(offer, tc.from, tc.to, 1))
		if got&(videoAV1Cap|videoAV1Active|videoAV1Large) != tc.want {
			t.Errorf("replace %q with %q: %x", tc.from, tc.to, got)
		}
	}
}

func TestAV1RequiresMatchingEncoderHeader(t *testing.T) {
	const common = videoAV1Cap | videoAV1Active
	for _, tc := range []struct {
		flags, offer videoModes
		accept       bool
	}{
		{common | videoFullHD, 0, true},
		{common | videoUltraHD | videoUltraHD60, videoAV1Large, true},
		{common | videoUltraHD, 0, false},
		{videoAV1Active | videoFullHD, 0, false},
		{common | videoFullHD | videoColorCap | videoColorActive, 0, false},
		{common | videoFullHD | videoHighRefresh, 0, false},
		{common | videoQuadHD | videoWideRate, videoAV1Large, false},
		{common | videoUltraHD | videoUltraHD60 | videoUltraHD120, videoAV1Large, false},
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
			delivered = frame.av1Active && frame.av1Cap
			return nil
		})
		if delivered != tc.accept || errors.Is(err, io.EOF) != tc.accept {
			t.Fatalf("capability %x, delivered %v: %v", tc.flags, delivered, err)
		}
	}
}

func TestAV1SwitchKeepsSequenceAndRequiresNewSequenceHeader(t *testing.T) {
	v, err := newVideoTrack()
	if err != nil {
		t.Fatal(err)
	}
	baseline := []byte{0, 0, 0, 1, 0x65, 0x01}
	first := v.packetizer.Packetize(baseline, 3000)
	// A temporal delimiter, a sequence OBU and a fragmented frame OBU.
	main := append([]byte{0x12, 0, 0x0a, 1, 0, 0x32, 0x80, 0x10}, make([]byte, 2048)...)
	v.payload.main = true
	packets := v.packetizer.Packetize(main, 3000)
	v.payload.main = false
	last := v.packetizer.Packetize(baseline, 3000)
	if len(first) != 1 || len(last) != 1 || len(packets) < 2 || last[0].Timestamp-first[0].Timestamp != 6000 ||
		last[0].SequenceNumber-first[0].SequenceNumber != uint16(len(packets)+1) {
		t.Fatal("discontinuous RTP settings")
	}
	for i, p := range packets {
		if p.MarshalSize() > 1184 || p.Marker != (i == len(packets)-1) || p.Timestamp-first[0].Timestamp != 3000 {
			t.Fatalf("invalid AV1 packet %d", i)
		}
	}
	now := time.Now()
	v.awaitingIDR, v.retiredAt, v.quality = true, now, newVideoQuality()
	frame := videoFrameInfo{av1Active: true, encoderTimed: true, resolution: 3}
	if v.acceptRefresh([]*rtp.Packet{{Payload: []byte{0x05}}}, frame, now) || v.acceptRefresh(packets[1:], frame, now) ||
		!v.acceptRefresh(packets, frame, now) || v.awaitingIDR {
		t.Fatal("accepted a dependent AV1 picture or ignored the next sequence")
	}
}

func TestAV1NoPresentationRestoresBaselineOnce(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	c := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	starts := 0
	d := &displayState{client: c, ready: true, pending: -1, av1Cap: true, av1Wanted: true, colorCap: true,
		displays: []captureDisplay{{name: "DISPLAY1"}}, stopCapture: func() { starts++ }}
	s := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx), display: d}
	s.input.start(&testInput{})
	s.input.enable()
	now := time.Now()
	if !d.catalog() || len(c.sent) != 3 || c.sent[1] != "display/av1/active" || !s.pauseDisplay("display/wait", now) {
		t.Fatal(c.sent)
	}
	if !s.checkColor(now.Add(3500*time.Millisecond)) || !s.checkColor(now.Add(4*time.Second)) ||
		d.colorFailed || !d.av1Failed || d.av1Wanted || d.pending != 0 || starts != 1 || s.input.enabled || d.started != now {
		t.Fatal("bad presentation timeout")
	}
	d.ready = true
	if !d.catalog() || c.sent[len(c.sent)-2] != "display/av1/fallback" {
		t.Fatal(c.sent)
	}
}
