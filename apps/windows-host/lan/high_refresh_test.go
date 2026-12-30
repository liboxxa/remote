package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestHighRefreshRequiresReceiverLevel(t *testing.T) {
	const prefix = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n"
	const fmtp = "a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"
	high := prefix + fmtp + ";max-recv-level=e033\r\n"
	if receiverVideoModes(high) != videoHighRefresh {
		t.Fatal("the 5.1 receive capability was not recognized")
	}
	for _, offer := range []string{
		prefix + fmtp + "\r\n",
		strings.Replace(high, "e033", "e02a", 1),
		strings.Replace(high, "recvonly", "sendonly", 1),
		strings.Replace(high, "packetization-mode=1", "packetization-mode=0", 1),
		strings.Replace(high, "level-asymmetry-allowed=1", "level-asymmetry-allowed=0", 1),
	} {
		if receiverVideoModes(offer) != 0 {
			t.Fatalf("accepted 120 FPS for an incompatible offer: %q", offer)
		}
	}
	extended := strings.Replace(high, "m=video", "a=x-romate-quality:4\r\nm=video", 1)
	if receiverVideoModes(extended) != videoHighRefresh|videoFullHD {
		t.Fatal("an extended receiver offering level 5.1 must acquire both capabilities")
	}
	fullHD := strings.Replace(extended, "e033", "e02a", 1)
	if receiverVideoModes(fullHD) != videoFullHD {
		t.Fatal("the level 4.2 receiver did not negotiate 60 FPS only")
	}
	if receiverVideoModes(strings.Replace(fullHD, "a=x-romate-quality:4\r\n", "", 1)) != 0 {
		t.Fatal("a receiver without the extended quality protocol was offered 60 FPS")
	}
}

func TestRMA3RequiresOptIn(t *testing.T) {
	var stream bytes.Buffer
	stream.WriteString("RMA3")
	if err := binary.Write(&stream, binary.LittleEndian, []uint32{1920, 1080, 4, quality120}); err != nil {
		t.Fatal(err)
	}
	stream.Write([]byte{0, 0, 1, 0x65})
	payload := stream.Bytes()
	var frames int
	handler := func(frame media.Sample, tier, _ int, modes videoModes) error {
		frames++
		if modes != videoHighRefresh || tier != quality120 || frame.Duration != time.Second/120 {
			t.Fatalf("unexpected high-refresh frame: %+v tier=%d modes=%v", frame, tier, modes)
		}
		return nil
	}
	if err := readVideoFrames(bytes.NewReader(payload), 0, handler); err == nil || frames != 0 {
		t.Fatalf("the unnegotiated high-refresh stream was accepted: %v", err)
	}
	if err := readVideoFrames(bytes.NewReader(payload), videoHighRefresh, handler); !errors.Is(err, io.EOF) || frames != 1 {
		t.Fatalf("the negotiated high-refresh stream was not read: %v, frames=%d", err, frames)
	}
}

func TestUltraHDCapabilityKeepsDisplayRefreshIndependent(t *testing.T) {
	offer := "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-video-settings:1\r\na=x-romate-uhd:1\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e033\r\n"
	if got := receiverVideoModes(offer); got != videoIndependent|videoUltraHD {
		t.Fatalf("4K decode capability was confused with a high-refresh display: %v", got)
	}
	if got := receiverVideoModes(strings.Replace(offer, "e033", "e02a", 1)); got != videoIndependent {
		t.Fatalf("lower AVC level advertised 4K: %v", got)
	}
	if got := receiverVideoModes(strings.Replace(offer, "m=video", "a=x-romate-high-refresh:1\r\nm=video", 1)); got != videoIndependent|videoUltraHD|videoHighRefresh {
		t.Fatalf("4K and high-refresh display capabilities were not negotiated independently: %v", got)
	}
}

func TestLarge60RequiresResolutionSpecificNegotiation(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-video-settings:1\r\na=x-romate-qhd:1\r\na=x-romate-uhd:1\r\na=x-romate-uhd60:1\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e034\r\n"
	const adaptiveModes = videoIndependent | videoQuadHD | videoUltraHD
	tall := strings.Replace(offer, "m=video", "a=x-romate-qhd1600:1\r\nm=video", 1)
	if got := receiverVideoModes(tall); got != adaptiveModes|videoUltraHD60|videoQHD1600 {
		t.Fatalf("missing 1600p capability in %v", got)
	}
	for _, incompatible := range []string{
		strings.Replace(tall, "a=x-romate-qhd:1\r\n", "", 1),
		strings.Replace(tall, "e034", "e02a", 1),
	} {
		if receiverVideoModes(incompatible)&videoQHD1600 != 0 {
			t.Fatal("1600p requires QHD and Level 5.1 or higher")
		}
	}
	if got := receiverVideoModes(offer); got != adaptiveModes|videoUltraHD60 {
		t.Fatalf("explicit 4K60 and QHD60 were not negotiated independently of 120 Hz: %v", got)
	}
	if got := receiverVideoModes(strings.Replace(offer, "e034", "e033", 1)); got != adaptiveModes {
		t.Fatalf("Level 5.1 should negotiate only 4K30 and QHD60: %v", got)
	}
	if got := receiverVideoModes(strings.Replace(offer, "a=x-romate-uhd60:1\r\n", "", 1)); got != adaptiveModes {
		t.Fatalf("a 5.2 level alone permitted 4K60: %v", got)
	}
	if got := receiverVideoModes(strings.Replace(offer, "a=x-romate-uhd:1\r\n", "", 1)); got != videoIndependent|videoQuadHD {
		t.Fatalf("a 4K60 extension without explicit 4K support was accepted: %v", got)
	}
}

func TestNVENCHighRefreshWebRTC(t *testing.T) {
	testNVENCWebRTC(t, quality120, "e033", "3", "")
}

func TestNVENCFullHDWebRTC(t *testing.T) {
	testNVENCWebRTC(t, quality60, "e02a", "4", "")
}

func TestNVENCUltraHDWebRTC(t *testing.T) {
	testNVENCWebRTC(t, qualityHigh, "e033", "", "a=x-romate-uhd:1\r\n")
}

func TestNVENCQuadHD60WebRTC(t *testing.T) {
	testNVENCWebRTC(t, quality60, "e033", "4", "a=x-romate-qhd:1\r\n")
}

func Test144HzRequiresExplicitFormatCapability(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-quality:4\r\na=x-romate-video-settings:1\r\na=x-romate-high-refresh:1\r\na=x-romate-hz144:1\r\n" +
		"a=x-romate-qhd:1\r\na=x-romate-qhd1600:1\r\na=x-romate-qhd120:1600\r\na=x-romate-qhd144:1600\r\n" +
		"a=x-romate-uhd:1\r\na=x-romate-uhd60:1\r\na=x-romate-uhd120:1\r\na=x-romate-uhd144:1\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e03d\r\n"
	const tall = video144 | videoQuadHD144 | videoQHD1600At144
	const all = tall | videoUltraHD144
	for _, tc := range []struct {
		from, to string
		want     videoModes
	}{
		{"", "", all}, {"e03d", "e03c", tall}, {"e03d", "e034", video144}, {"e03d", "e033", 0},
		{"qhd144:1600", "qhd144:1440", all &^ videoQHD1600At144},
		{"qhd120:1600", "qhd120:1440", video144 | videoUltraHD144},
		{"uhd120:1", "absent", tall}, {"uhd144:1", "absent", tall},
		{"hz144:1", "absent", 0}, {"high-refresh:1", "absent", 0}, {"video-settings:1", "absent", 0},
	} {
		if got := receiverVideoModes(strings.Replace(offer, tc.from, tc.to, 1)) & all; got != tc.want {
			t.Errorf("replace %s with %s: modes %v want %v", tc.from, tc.to, got, tc.want)
		}
	}
}

func Test144FPSIsAnIndependentCadence(t *testing.T) {
	q := newVideoQuality()
	modes := videoIndependent | videoHighRefresh | videoFullHD | video144
	q.settingsFrame(2, 2, modes)
	q.command("settings/3/5", time.Now())
	q.command("settings/5/3", time.Now())
	status, r, f, _, automatic := q.settingsFrame(5, 3, modes)
	if status != "quality/settings/3/5/3/5/345" || r != 3 || f != 5 || automatic {
		t.Fatal("144 Hz should not unlock a new bitrate", status, r, f)
	}
	status, _, f, _, automatic = q.settingsFrame(2, 3, modes&^video144)
	if status != "quality/settings/3/a/3/2/34" || f != 2 || !automatic {
		t.Fatal("retained a cadence after losing support", status)
	}
}

func TestQuadHD120RequiresExplicitLevelRefreshAndSize(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-video-settings:1\r\na=x-romate-high-refresh:1\r\na=x-romate-qhd:1\r\n" +
		"a=x-romate-qhd1600:1\r\na=x-romate-qhd120:1600\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e034\r\n"
	const tall = videoIndependent | videoQuadHD | videoQHD1600 | videoHighRefresh | videoQuadHD120 | videoQHD1600At120
	if got := receiverVideoModes(offer); got != tall {
		t.Fatalf("missing 1600p120 capabilities: %v", got)
	}
	if got := receiverVideoModes(strings.Replace(offer, "qhd120:1600", "qhd120:1440", 1)); got != tall&^videoQHD1600At120 {
		t.Fatalf("1600p60 must not grant 1600p120: %v", got)
	}
	for _, missing := range []string{"video-settings:1", "high-refresh:1", "qhd:1", "qhd1600:1", "qhd120:1600", "e034"} {
		if receiverVideoModes(strings.Replace(offer, missing, "absent", 1))&(videoQuadHD120|videoQHD1600At120) != 0 {
			t.Fatalf("accepted high refresh without %s", missing)
		}
	}
}

func TestNVENCQuadHD120WebRTC(t *testing.T) {
	for _, height := range []string{"1440", "1600"} {
		t.Run(height, func(t *testing.T) {
			extra := "a=x-romate-qhd:1\r\na=x-romate-high-refresh:1\r\na=x-romate-qhd120:" + height + "\r\n"
			if height == "1600" {
				extra += "a=x-romate-qhd1600:1\r\n"
			}
			testNVENCWebRTC(t, quality120, "e034", "34", extra)
		})
	}
}

func TestNVENC144WebRTC(t *testing.T) {
	const common = "a=x-romate-quality:4\r\na=x-romate-high-refresh:1\r\na=x-romate-hz144:1\r\n"
	for _, tc := range []struct{ name, level, extra string }{
		{"1080p", "e034", ""},
		{"1440p", "e034", "a=x-romate-qhd:1\r\na=x-romate-qhd120:1440\r\na=x-romate-qhd144:1440\r\n"},
		{"1600p", "e03c", "a=x-romate-qhd:1\r\na=x-romate-qhd1600:1\r\na=x-romate-qhd120:1600\r\na=x-romate-qhd144:1600\r\n"},
		{"2160p", "e03d", "a=x-romate-uhd:1\r\na=x-romate-uhd60:1\r\na=x-romate-uhd120:1\r\na=x-romate-uhd144:1\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testNVENCWebRTC(t, quality144, tc.level, "345", common+tc.extra)
		})
	}
}

func TestNVENCUltraHD120WebRTC(t *testing.T) {
	testNVENCWebRTC(t, quality120, "e03c", "34", "a=x-romate-uhd:1\r\na=x-romate-uhd60:1\r\na=x-romate-uhd120:1\r\na=x-romate-high-refresh:1\r\n")
}

func TestNVENCUltraHD60WebRTC(t *testing.T) {
	testNVENCWebRTC(t, quality60, "e034", "4", "a=x-romate-uhd:1\r\na=x-romate-uhd60:1\r\n")
}

func testNVENCWebRTC(t *testing.T, tier int, level, ceiling, highResolution string) {
	t.Helper()
	executable := os.Getenv("ROMATE_TEST_NVENC")
	if executable == "" {
		t.Skip("set ROMATE_TEST_NVENC to the Windows NVENC executable")
	}
	executable, err := filepath.Abs(executable)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 18*time.Second)
	defer stop()
	address := net.IPv4(127, 0, 0, 1)
	receiver, err := newLANPeer(address, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	_, err = receiver.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	})
	if err != nil {
		t.Fatal(err)
	}
	control, err := receiver.CreateDataChannel(sessionChannel, nil)
	if err != nil {
		t.Fatal(err)
	}
	status := make(chan string, 8)
	control.OnMessage(func(message webrtc.DataChannelMessage) {
		if message.IsString {
			status <- string(message.Data)
		}
	})
	type frame struct {
		timestamp uint32
		arrival   time.Time
	}
	frames := make(chan frame, 256)
	levelSeen := make(chan struct{}, 1)
	spsLevel, err := strconv.ParseUint(level[2:], 16, 8)
	if err != nil {
		t.Fatal(err)
	}
	receiver.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		var h264 codecs.H264Packet
		for {
			packet, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if highResolution != "" {
				data, _ := h264.Unmarshal(packet.Payload)
				sps := bytes.Index(data, []byte{0, 0, 0, 1, 0x67, 0x42})
				if sps >= 0 && len(data) > sps+7 && data[sps+7] == byte(spsLevel) {
					select {
					case levelSeen <- struct{}{}:
					default:
					}
				}
			}
			if packet.Marker {
				select {
				case frames <- frame{timestamp: packet.Timestamp, arrival: time.Now()}:
				default:
				}
			}
		}
	})
	offer, err := receiver.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(receiver)
	if err := receiver.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal("the receiver did not gather loopback candidates")
	}
	local := strings.Replace(receiver.LocalDescription().SDP, "profile-level-id=42e01f",
		"profile-level-id=42e01f;max-recv-level="+level, 1)
	if tier == quality60 && highResolution == "" {
		local = strings.Replace(local, "m=video", "a=x-romate-quality:4\r\nm=video", 1)
	}
	if highResolution != "" {
		local = strings.Replace(local, "m=video", highResolution+"a=x-romate-video-settings:1\r\nm=video", 1)
	}
	option := "--stream-test-pattern"
	if highResolution == "" && os.Getenv("ROMATE_TEST_NVENC_DESKTOP") == "1" {
		option = "--stream"
	}
	sources := sessionSources{encoder: processEncoder(executable, os.Stderr, option)}
	answer, closed, err := prepareSession(ctx, ctx, stop, address, sources, local, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		stop()
		<-closed
	}()
	if err := receiver.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	waitStatus := func(want string) {
		t.Helper()
		for {
			select {
			case received := <-status:
				if received == want {
					return
				}
			case <-ctx.Done():
				t.Fatalf("no encoder acknowledgement for %s", want)
			}
		}
	}
	if highResolution != "" {
		waitStatus("quality/settings/a/a/2/2/" + ceiling)
		select {
		case <-levelSeen:
		case <-ctx.Done():
			t.Fatalf("the negotiated stream contained no SPS with level_idc %d", spsLevel)
		}
		if tier == quality60 || tier == quality120 || tier == quality144 {
			fps := strconv.Itoa(tier)
			rate := "2"
			if tier == quality144 {
				rate = "3"
			} else if strings.Contains(highResolution, "x-romate-qhd120:") {
				rate = fps // exercise the full 48 Mbps/120 FPS preset
			}
			if err := control.SendText("quality/settings/" + rate + "/" + fps); err != nil {
				t.Fatal(err)
			}
			waitStatus("quality/settings/" + rate + "/" + fps + "/" + rate + "/" + fps + "/" + ceiling)
		}
	} else {
		waitStatus("quality/a/2/" + ceiling)
		requested := strconv.Itoa(tier)
		if err := control.SendText("quality/set/" + requested); err != nil {
			t.Fatal(err)
		}
		waitStatus("quality/" + requested + "/" + requested + "/" + ceiling)
	}
	read := func() frame {
		t.Helper()
		select {
		case value := <-frames:
			return value
		case <-ctx.Done():
			t.Fatal("no video access unit reached the WebRTC receiver")
			return frame{}
		}
	}
	for buffered := len(frames) + 8; buffered > 0; buffered-- {
		read()
	}
	start := read()
	var last frame
	const intervals = 300
	for index := 0; index < intervals; index++ {
		last = read()
	}
	rtpRate := float64(intervals*90000) / float64(last.timestamp-start.timestamp)
	arrivalRate := float64(intervals) / last.arrival.Sub(start.arrival).Seconds()
	t.Logf("WebRTC received %.1f access units/sec, RTP timestamp rate %.2f FPS", arrivalRate, rtpRate)
	want := float64(qualityFPS[tier])
	minimumClock := want - 0.1
	if level == "e03c" || level == "e03d" || tier == quality144 {
		// A temporarily late encoder advances RTP time by the actual missing interval.
		minimumClock = want * 0.92
	}
	if rtpRate < minimumClock || rtpRate > want+0.1 || arrivalRate < want*0.92 || arrivalRate > want*1.04 {
		t.Fatalf("the negotiated stream did not sustain %.0f FPS over WebRTC", want)
	}
	if highResolution != "" {
		return
	}
	if err := control.SendText("quality/set/2"); err != nil {
		t.Fatal(err)
	}
	waitStatus("quality/2/2/" + ceiling)
}
