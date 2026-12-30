package main

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

func TestViewOnlyOffer(t *testing.T) {
	const header = "v=0\r\no=- 1 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"
	const video = "m=video 9 UDP/TLS/RTP/SAVPF 96\r\na=recvonly\r\na=rtpmap:96 H264/90000\r\n"
	const control = "m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=sctp-port:5000\r\n"
	if ok, audio := viewerOffer(header + video + control); !ok || audio {
		t.Fatal("valid receive-only offer")
	}
	for _, v := range []string{
		"", video, header + video, header + control, header + video + video + control,
		header + video + "a=sendrecv\r\n" + control, header + video + control + control,
		header + strings.Replace(video, "recvonly", "sendonly", 1) + control,
		header + video + control + "a=test:" + strings.Repeat("X", 48<<10),
	} {
		if ok, _ := viewerOffer(v); ok {
			t.Fatal("unexpected media accepted")
		}
	}
}

func TestShareStopsBeforeAndDuringNegotiation(t *testing.T) {
	s := newShare(false)
	s.close()
	if _, err := s.answer([]byte("[]"), ""); err == nil || s.status() != -1 {
		t.Fatal("closed room answered")
	}
	if s.frame([]byte{0, 0, 1, 5}, 0) {
		t.Fatal("accepted a frame after stop")
	}
	for _, bad := range []string{"", "{}", "[{\"urls\":[\"http://invalid\"]}]", strings.Repeat(" ", 8193) + "[]"} {
		if _, err := readServers([]byte(bad)); err == nil {
			t.Fatalf("accepted invalid server list length %d", len(bad))
		}
	}
}

// A real Pion viewer verifies the local audio consent, challenge, receive-only
// negotiation, on-demand playback and closure on the session channel.
func TestSharePeer(t *testing.T) {
	for _, mode := range []string{"stop", "local", "no-echo", "playback", "legacy", "silent-turn"} {
		t.Run(mode, func(t *testing.T) {
			viewer, err := webrtc.NewPeerConnection(webrtc.Configuration{})
			if err != nil {
				t.Fatal(err)
			}
			defer viewer.Close()
			s := newShare(mode == "playback" || mode == "no-echo" || mode == "legacy")
			defer s.close()
			if s.status() != 0 || s.frame([]byte{0, 0, 1, 5}, 1) {
				t.Fatal("early capture")
			}
			for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
				if mode == "legacy" && kind == webrtc.RTPCodecTypeAudio {
					continue
				}
				if _, err = viewer.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
					t.Fatal(err)
				}
			}
			gotVideo := make(chan bool, 1)
			gotAudio := make(chan bool, 1)
			viewer.OnTrack(func(v *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
				p, _, err := v.ReadRTP()
				if v.Kind() == webrtc.RTPCodecTypeAudio {
					gotAudio <- err == nil && v.Codec().MimeType == webrtc.MimeTypeOpus && len(p.Payload) == 3
					return
				}
				gotVideo <- err == nil && p.Marker && v.Kind() == webrtc.RTPCodecTypeVideo && v.Codec().MimeType == webrtc.MimeTypeH264
			})
			ctrl, err := viewer.CreateDataChannel("romate-session/1", nil)
			if err != nil {
				t.Fatal(err)
			}
			audio := make(chan string, 8)
			ctrl.OnOpen(func() {
				_ = ctrl.SendText("recover/1")
			})
			ctrl.OnMessage(func(message webrtc.DataChannelMessage) {
				// Pion dispatches OnOpen separately. Exercise the same
				// ordered stream before the first matching probe reply.
				if message.IsString && string(message.Data) == "probe/1" {
					_ = ctrl.SendText("audio/on/1")
				}
				if message.IsString && strings.HasPrefix(string(message.Data), "audio/") {
					select {
					case audio <- string(message.Data):
					default:
					}
				}
				if mode != "no-echo" && message.IsString && strings.HasPrefix(string(message.Data), "probe/") {
					_ = ctrl.SendText(string(message.Data))
				}
			})
			input, err := viewer.CreateDataChannel("romate-input/1", nil)
			if err != nil {
				t.Fatal(err)
			}
			unexpected := make(chan bool, 1)
			input.OnMessage(func(m webrtc.DataChannelMessage) {
				select {
				case unexpected <- true:
				default:
				}
			})
			offer, err := viewer.CreateOffer(nil)
			if err != nil {
				t.Fatal(err)
			}
			ready := webrtc.GatheringCompletePromise(viewer)
			if err = viewer.SetLocalDescription(offer); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			select {
			case <-ready:
			case <-ctx.Done():
				t.Fatal("gather timeout")
			}
			servers := []webrtc.ICEServer{}
			if mode == "silent-turn" {
				// A local, deliberately silent allocation endpoint. The viewer
				// still needs to get an answer in time to try direct checks.
				silent, err := net.ListenPacket("udp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer silent.Close()
				servers = append(servers, webrtc.ICEServer{URLs: []string{"turn:" + silent.LocalAddr().String()},
					Username: "fixture", Credential: "fixture"})
			}
			encoded, _ := json.Marshal(servers)
			start := time.Now()
			answer, err := s.answer(encoded, viewer.LocalDescription().SDP)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "silent-turn" {
				elapsed := time.Since(start)
				t.Logf("phone answer with silent TURN in %v", elapsed)
				if !strings.Contains(answer, " typ host") || elapsed > 4250*time.Millisecond {
					t.Fatal("unresponsive TURN delayed a usable local path")
				}
			}
			var desc sdp.SessionDescription
			if err := desc.Unmarshal([]byte(answer)); err != nil {
				t.Fatal(err)
			}
			for _, m := range desc.MediaDescriptions {
				switch m.MediaName.Media {
				case "video":
					if _, ok := m.Attribute("sendonly"); !ok || m.MediaName.Port.Value == 0 {
						t.Fatal("not sending video only")
					}
				case "audio":
					if mode == "playback" || mode == "no-echo" {
						if _, ok := m.Attribute("sendonly"); !ok || m.MediaName.Port.Value == 0 {
							t.Fatal("missing authorized playback")
						}
						continue
					}
					if _, ok := m.Attribute("inactive"); !ok && m.MediaName.Port.Value != 0 {
						t.Fatal("active audio")
					}
				case "application": // The session channel is bidirectional for stop and heartbeats.
				default:
					t.Fatal("unintended media type")
				}
			}
			if err = viewer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
				t.Fatal(err)
			}
			if mode == "no-echo" {
				time.Sleep(500 * time.Millisecond)
				if s.status() > 0 || s.audioRequest() != 0 || s.frame([]byte{0, 0, 1, 5}, 1) {
					t.Fatal("video before echo")
				}
				return
			}
			for s.status() == 0 && ctx.Err() == nil {
				time.Sleep(10 * time.Millisecond)
			}
			if s.status() <= 0 {
				t.Fatal("missing verified viewer")
			}
			silence := []byte{0xf8, 0xff, 0xfe}
			if s.audioRequest() != 0 || s.sampleAudio(1, silence, 0) {
				t.Fatal("audio started without an active request")
			}
			if mode == "playback" {
				expect := func(value string) {
					t.Helper()
					select {
					case got := <-audio:
						if got != value {
							t.Fatal("unexpected response", got)
						}
					case <-ctx.Done():
						t.Fatal("missing audio response", value)
					}
				}
				expect("audio/1")
				if err = ctrl.SendText("audio/on/2"); err != nil {
					t.Fatal(err)
				}
				for s.audioRequest() != 2 && ctx.Err() == nil {
					time.Sleep(5 * time.Millisecond)
				}
				if s.sampleAudio(1, silence, 1000) || s.sampleAudio(2, silence, -1) || s.sampleAudio(2, make([]byte, maxOpusPacket+1), 0) || !s.sampleAudio(2, silence, 20000) {
					t.Fatal("invalid Opus request, size or timestamp handling")
				}
				select {
				case ok := <-gotAudio:
					if !ok {
						t.Fatal("invalid Opus")
					}
				case <-ctx.Done():
					t.Fatal("no Opus")
				}
				if err = ctrl.SendText("audio/off/3"); err != nil {
					t.Fatal(err)
				}
				expect("audio/stopped/3")
				if s.audioRequest() != 0 || s.sampleAudio(2, silence, 40000) {
					t.Fatal("stale audio after mute")
				}
				s.revokeAudio()
				expect("audio/revoked")
				if err = ctrl.SendText("audio/on/4"); err != nil {
					t.Fatal(err)
				}
				if err = ctrl.SendText("quality/keyframe"); err != nil {
					t.Fatal(err)
				}
				s.revokeAudio()
				if s.audioRequest() != 0 || s.sampleAudio(4, silence, 60000) {
					t.Fatal("viewer re-enabled locally revoked sound")
				}
			} else {
				select {
				case <-audio:
					t.Fatal("unapproved playback")
				default:
				}
			}
			if !s.frame([]byte{0, 0, 0, 1, 0x65, 0x80, 0x01, 0x32}, 33333) {
				t.Fatal("send frame")
			}
			select {
			case valid := <-gotVideo:
				if !valid {
					t.Fatal("invalid video")
				}
			case <-ctx.Done():
				t.Fatal("no frame")
			}
			select {
			case <-unexpected:
				t.Fatal("input channel granted")
			default:
			}
			if mode == "stop" {
				if err = ctrl.SendText("stop"); err != nil {
					t.Fatal(err)
				}
			} else {
				s.close()
			}
			select {
			case <-s.ctx.Done():
			case <-ctx.Done():
				t.Fatal("did not stop")
			}
			if s.status() != -1 || s.frame([]byte{0, 0, 1, 5}, 66666) {
				t.Fatal("continued after stop")
			}
		})
	}
}

func TestLocalWithdrawalIsFinal(t *testing.T) {
	for _, before := range []bool{false, true} {
		s := newShare(true)
		s.connected.Store(true)
		now := time.Now()
		if !before {
			s.verified.Store(true)
			s.playback.command("audio/on/1", now)
			if s.audioRequest() != 1 {
				t.Fatal("missing approved request")
			}
		}
		s.revokeAudio()
		s.verified.Store(true)
		s.failAudio(1)
		for _, msg := range []string{"audio/on/2", "audio/off/3", "audio/on/4", "audio/on/2147483647"} {
			now = now.Add(2 * time.Second)
			s.playback.command(msg, now)
			if s.audioRequest() != 0 || s.status() <= 0 {
				t.Fatal("withdrawal must keep video and disable all audio requests", msg)
			}
		}
		s.close()
	}
}

func TestPhonePointerLocalGrantAndFreshness(t *testing.T) {
	now := time.Now()
	var point sharePointer
	post := func(text string) { point.offer(text, 0x21, 0x21, now) }
	post("point/21/00000000")
	if point.take(now) != 0 {
		t.Fatal("no local grant")
	}
	if !point.allow(0x21) || point.allow(0x21) {
		t.Fatal("marking can only be granted once")
	}
	for _, msg := range []string{
		"point/21/00000000", // pre-authorization heartbeat
		"point/22/abcdffff", // future heartbeat
		"point/xyz/12345678", "point/0/00000000", "point/22/0000000", "point/22/ffff-fff",
		"point/22/100000000", "point/022/00000000", "other/22/00000000",
	} {
		if msg == "point/22/abcdffff" {
			post(msg)
		} else {
			point.offer(msg, 0x22, 0x22, now)
		}
		if point.take(now) != 0 {
			t.Fatal("invalid pointer accepted", msg)
		}
	}
	point.offer("point/22/1234abcd", 0x22, 0x21, now)
	point.offer("point/22/1234abcd", 0x24, 0x24, now)
	if point.take(now) != 0 {
		t.Fatal("missing echo or stale heartbeat")
	}
	point.offer("point/22/00000000", 0x22, 0x22, now)
	point.offer("point/22/ffffffff", 0x22, 0x22, now.Add(20*time.Millisecond))
	if point.take(now) != 1 || point.take(now) != 0 {
		t.Fatal("point was displaced, lost, or replayed")
	}
	point.offer("point/22/ffffffff", 0x23, 0x22, now.Add(time.Second))
	if point.take(now.Add(time.Second)) != 1<<32 {
		t.Fatal("last pixel did not fit")
	}
	point.offer("point/23/abcddcba", 0x23, 0x23, now.Add(2*time.Second))
	if point.take(now.Add(3*time.Second)) != 0 {
		t.Fatal("stale draw")
	}
	point.offer("point/24/abcddcba", 0x24, 0x24, now.Add(3*time.Second))
	point.revoke()
	point.offer("point/25/abcddcba", 0x25, 0x25, now.Add(4*time.Second))
	if point.take(now.Add(4*time.Second)) != 0 || point.allow(0x26) {
		t.Fatal("local withdrawal must discard pending and future markers")
	}
}
