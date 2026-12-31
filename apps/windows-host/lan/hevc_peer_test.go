package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// This peer only receives generated pictures on loopback. Exercise the
// real channel, SDP negotiation, capture changes and per-binding RTP PT.
func TestHEVCPeerSwitch(t *testing.T) {
	stream := func(offer videoModes, _ *videoQuality, _ func(string) bool) mediaSource {
		return func(ctx context.Context, write func(media.Sample) error) error {
			header := videoFrameInfo{width: 1920, height: 1080, resolution: 2, encoderTimed: true,
				hevcCap: offer&videoHEVCCap != 0, hevcActive: offer&videoHEVCActive != 0}
			nal := []byte{0, 0, 0, 1, 0x65, 1}
			if header.hevcActive {
				nal = append([]byte{0, 0, 0, 1, 40, 1}, bytes.Repeat([]byte{0x55}, 2800)...)
			}
			tick := time.NewTicker(frameDuration)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-tick.C:
					if err := write(media.Sample{Metadata: header, Data: nal, Duration: frameDuration}); err != nil {
						return err
					}
				}
			}
		}
	}
	data := hevcSession(t, stream, "")
	if !bytes.Contains(data, bytes.Repeat([]byte{0x55}, 2800)) {
		t.Fatal("loopback HEVC fragments were not reassembled")
	}
}

func TestNVENCHEVCWebRTC(t *testing.T) {
	path, decoder := os.Getenv("REMOTE_TEST_NVENC"), os.Getenv("REMOTE_TEST_HEVC_FFMPEG")
	if path == "" || decoder == "" {
		t.Skip("set REMOTE_TEST_NVENC and REMOTE_TEST_HEVC_FFMPEG for the optional HEVC hardware test")
	}
	for _, size := range []string{"1920x1080", "3840x2160"} {
		t.Run(size, func(t *testing.T) {
			data := hevcSession(t, processEncoder(path, os.Stderr, "--stream-test-motion-text"), size)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, decoder, "-hide_banner", "-xerror", "-f", "hevc", "-i", "pipe:0", "-f", "null", "-", "-progress", "pipe:1")
			cmd.Stdin = bytes.NewReader(data)
			out, err := cmd.CombinedOutput()
			out = bytes.ReplaceAll(out, []byte("\r\n"), []byte("\n"))
			if err != nil || !bytes.Contains(out, []byte(size)) || !bytes.Contains(out, []byte("hevc (Main)")) ||
				!bytes.Contains(out, []byte("frame=12\n")) {
				t.Fatalf("HEVC decode did not match the stream: %v\n%s", err, out)
			}
			t.Logf("decoded 12 HEVC Main pictures, %s, %d bytes over WebRTC, and switched back to H.264", size, len(data))
		})
	}
}

func hevcSession(t *testing.T, encode videoEncoder, size string) []byte {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 14*time.Second)
	defer stop()
	ip := net.IPv4(127, 0, 0, 1)
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetIPFilter(func(addr net.IP) bool { return addr.Equal(ip) })
	engine := &webrtc.MediaEngine{}
	hevc := hevcCodec
	main, level, attrs := "123", "e02a", ""
	if size == "3840x2160" {
		main, level, attrs = "153", "e034", "a=x-romate-uhd:1\r\na=x-romate-uhd60:1\r\n"
	}
	hevc.SDPFmtpLine += ";level-id=" + main
	const hevcType = 116
	for _, codec := range []webrtc.RTPCodecParameters{
		{RTPCodecCapability: h264Codec, PayloadType: 102}, {RTPCodecCapability: hevc, PayloadType: hevcType},
	} {
		if err := engine.RegisterCodec(codec, webrtc.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(settings), webrtc.WithMediaEngine(engine))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	c, err := pc.CreateDataChannel(sessionChannel, nil)
	if err != nil {
		t.Fatal(err)
	}
	state := make(chan string, 128)
	c.OnOpen(func() {
		for _, command := range []string{recoveryHello, "display/1"} {
			_ = c.SendText(command)
		}
	})
	c.OnMessage(func(msg webrtc.DataChannelMessage) {
		value := string(msg.Data)
		if strings.HasPrefix(value, "probe/") {
			_ = c.SendText(value)
		} else if strings.HasPrefix(value, "display/") || strings.HasPrefix(value, "quality/resolution/") {
			select {
			case state <- value:
			case <-ctx.Done():
			}
		}
	})
	type picture struct {
		pt    uint8
		stamp uint32
		data  []byte
	}
	frames := make(chan picture, 64)
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		var decoder codecs.H265Depacketizer
		var data []byte
		for {
			packet, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			if packet.PayloadType == hevcType {
				part, err := decoder.Unmarshal(packet.Payload)
				if err != nil || len(data)+len(part) > 2*maxFrameBytes {
					stop()
					return
				}
				data = append(data, part...)
			}
			if packet.Marker {
				select {
				case frames <- picture{packet.PayloadType, packet.Timestamp, data}:
				case <-ctx.Done():
					return
				}
				data = nil
			}
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal("no local ICE candidates")
	}
	sdp := strings.Replace(pc.LocalDescription().SDP, "profile-level-id=42e01f", "profile-level-id=42e01f;max-recv-level="+level, 1)
	sdp = strings.Replace(sdp, "m=video", attrs+"a=x-romate-quality:4\r\na=x-romate-video-settings:1\r\na=x-romate-resolution:1\r\na=x-romate-hevc:1\r\nm=video", 1)
	if receiverVideoModes(sdp)&videoHEVCCap == 0 {
		t.Fatal("no HEVC mode in the receiver's offer")
	}
	sources := sessionSources{encoder: encode, displayEncoder: func(string) videoEncoder { return encode },
		displays: func(context.Context) []captureDisplay { return readDisplays("DISPLAY1 0 0 3840 2160 1") }}
	answer, closed, err := prepareSession(ctx, ctx, stop, ip, sources, sdp, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { stop(); <-closed }()
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	// Wait for the actual timestamp at the receiver before acknowledging
	// a transition. Do not treat the ordered notification as a decoded frame.
	var received bytes.Buffer
	count := 0
	sized, asked := size == "", false
	for _, step := range []struct {
		state, command string
		pt             uint8
	}{{"ready", "on", 102}, {"active", "off", hevcType}, {"ready", "", 102}} {
		status, boundary := false, ""
		seen := make(map[string]bool)
		for !sized || !status || len(seen) == 0 || step.pt == hevcType && count < 12 {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out switching to %s, seen %d pictures, sized %t, state %t, pending %q", step.state, len(seen), sized, status, boundary)
			case v := <-state:
				if strings.HasPrefix(v, "quality/resolution/") && !asked {
					// Quality commands are ignored until the encoder reports
					// its actual modes. Wait for the requested source size.
					asked = true
					for _, command := range []string{"quality/settings/2/2", "quality/resolution/2"} {
						if err := c.SendText(command); err != nil {
							t.Fatal(err)
						}
					}
				} else if v == "quality/resolution/2/2/"+strings.Replace(size, "x", "/", 1) {
					sized = true
				} else if v == "display/hevc/"+step.state {
					status = true
				} else if strings.HasPrefix(v, "display/frame/") {
					boundary = strings.TrimPrefix(v, "display/frame/")
				} else if v == "display/hevc/fallback" {
					t.Fatal("host unexpectedly fell back to H.264")
				}
			case p := <-frames:
				if p.pt != step.pt {
					continue
				}
				seen[fmt.Sprintf("%08x", p.stamp)] = true
				if step.pt == hevcType && count < 12 {
					count++
					received.Write(p.data)
				}
			}
			if boundary != "" && seen[boundary] {
				if err := c.SendText("display/seen/" + boundary); err != nil {
					t.Fatal(err)
				}
				boundary = ""
			}
		}
		if step.command == "" {
			break
		}
		if step.command == "off" {
			// Keep reading the RTP stream throughout the cooldown.
			cooldown := time.After(2100 * time.Millisecond)
		wait:
			for {
				select {
				case <-ctx.Done():
					t.Fatal("session ended during switch cooldown")
				case <-frames:
				case <-cooldown:
					break wait
				}
			}
		}
		if err = c.SendText("display/hevc/" + step.command); err != nil {
			t.Fatal(err)
		}
	}
	return received.Bytes()
}
