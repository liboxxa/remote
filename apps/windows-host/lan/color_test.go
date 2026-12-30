package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestColorRequiresBaselineAndNegotiatedProfile(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-quality:4\r\na=x-romate-video-settings:1\r\na=x-romate-resolution:1\r\na=x-romate-color:444\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102 41\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e033\r\n" +
		"a=rtpmap:41 H264/90000\r\na=fmtp:41 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=f4001f\r\n"
	if got := receiverVideoModes(offer); got&(videoColorCap|videoColorActive) != videoColorCap {
		t.Fatal("expected available, not enabled", got)
	}
	for _, tc := range [][2]string{
		{"42e01f", "64001f"}, {"f4001f", "42001f"}, {"f4001f", "f4001f;profile-level-id=42e01f"},
		{"color:444", "color:420"}, {"a=recvonly", "a=sendonly"}, {"resolution:1", "resolution:0"},
		{"41 H264/90000", "41 VP9/90000"}, {"packetization-mode=1;profile-level-id=f4", "packetization-mode=0;profile-level-id=f4"},
		{"SAVPF 102 41", "SAVPF 102"},
	} {
		if receiverVideoModes(strings.Replace(offer, tc[0], tc[1], 1))&videoColorCap != 0 {
			t.Fatal("unsupported color", tc)
		}
	}
}

func TestColorCapabilityFollowsCapturedDisplay(t *testing.T) {
	client := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	d := &displayState{client: client, ready: true, displays: []captureDisplay{{name: "DISPLAY1"}, {name: "DISPLAY2"}}}
	if !d.catalog() || len(client.sent) != 1 {
		t.Fatal("unsolicited color message", client.sent)
	}
	for _, tc := range []struct {
		display                  int
		colorCap, active, failed bool
		want                     string
	}{
		{1, true, false, false, "420"},
		{1, true, true, false, "444"},
		{0, false, false, true, "off"},
		{1, true, false, true, "fallback"},
		{1, true, false, false, "420"},
	} {
		d.active, d.colorCap, d.colorWanted, d.colorFailed = tc.display, tc.colorCap, tc.active, tc.failed
		if !d.catalog() || client.sent[len(client.sent)-1] != "display/color/"+tc.want {
			t.Fatal("stale color choice", client.sent)
		}
	}
}

func TestColorFallbackKeepsPresentationFence(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	client := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	starts := 0
	d := &displayState{client: client, active: 1, pending: -1, colorCap: true, colorWanted: true,
		displays: []captureDisplay{{name: "DISPLAY1"}, {name: "DISPLAY2"}}, stopCapture: func() { starts++ }}
	s := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx), display: d}
	s.input.start(&testInput{})
	s.input.enable()
	start := time.Now()
	if !s.pauseDisplay("display/wait", start) || s.input.enabled {
		t.Fatal("active input at format change")
	}
	d.marker = "aabbccdd"
	if !s.checkColor(start.Add(3*time.Second)) || starts != 0 {
		t.Fatal("early rollback")
	}
	if !s.checkColor(start.Add(4*time.Second)) || starts != 1 || d.colorWanted || !d.colorFailed ||
		d.marker != "" || d.pending != 1 || d.started != start || s.input.enabled {
		t.Fatalf("failed to roll back in place: %+v", d)
	}
	if !s.checkColor(start.Add(6*time.Second)) || starts != 1 || s.input.enabled {
		t.Fatal("loop or missing input gate")
	}
}
