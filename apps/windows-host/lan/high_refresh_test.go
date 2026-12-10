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

func TestNVENCHighRefreshWebRTC(t *testing.T) {
	testNVENCWebRTC(t, quality120, "e033", "3", false)
}

func TestNVENCFullHDWebRTC(t *testing.T) {
	testNVENCWebRTC(t, quality60, "e02a", "4", false)
}

func TestNVENCUltraHDWebRTC(t *testing.T) {
	testNVENCWebRTC(t, qualityHigh, "e033", "", true)
}

func testNVENCWebRTC(t *testing.T, tier int, level, ceiling string, ultraHD bool) {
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
	receiver, err := newLANPeer(address)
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
	level51 := make(chan struct{}, 1)
	receiver.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		var h264 codecs.H264Packet
		for {
			packet, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if ultraHD {
				data, _ := h264.Unmarshal(packet.Payload)
				sps := bytes.Index(data, []byte{0, 0, 0, 1, 0x67, 0x42})
				if sps >= 0 && len(data) > sps+7 && data[sps+7] == 51 {
					select {
					case level51 <- struct{}{}:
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
	if tier == quality60 {
		local = strings.Replace(local, "m=video", "a=x-romate-quality:4\r\nm=video", 1)
	}
	if ultraHD {
		local = strings.Replace(local, "m=video", "a=x-romate-uhd:1\r\na=x-romate-video-settings:1\r\nm=video", 1)
	}
	option := "--stream-test-pattern"
	if !ultraHD && os.Getenv("ROMATE_TEST_NVENC_DESKTOP") == "1" {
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
	if ultraHD {
		waitStatus("quality/settings/a/a/2/2/")
		select {
		case <-level51:
		case <-ctx.Done():
			t.Fatal("the negotiated UHD stream contained no Level 5.1 SPS")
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
	if rtpRate < want-0.1 || rtpRate > want+0.1 || arrivalRate < want*0.92 || arrivalRate > want*1.04 {
		t.Fatalf("the negotiated stream did not sustain %.0f FPS over WebRTC", want)
	}
	if ultraHD {
		return
	}
	if err := control.SendText("quality/set/2"); err != nil {
		t.Fatal(err)
	}
	waitStatus("quality/2/2/" + ceiling)
}
