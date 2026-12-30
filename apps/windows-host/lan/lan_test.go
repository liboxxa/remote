package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestInvitationOneUseAndExplicitApproval(t *testing.T) {
	var prompts int
	server, err := newPairServer(func(_ context.Context, _ string, code string) bool {
		prompts++
		if code != "b9c4bb5f" {
			t.Fatalf("unexpected confirmation %q", code)
		}
		return false
	}, func(context.Context, string) (string, error) {
		t.Fatal("unapproved request reached media negotiation")
		return "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	token := base64.RawURLEncoding.EncodeToString(server.token[:])
	request := func(path, credential, body string, secure bool) int {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if secure {
			r.TLS = &tls.ConnectionState{}
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+credential)
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, r)
		return recorder.Code
	}
	valid := `{"version":1,"sdp":"local session description"}`
	tests := []struct {
		body   string
		token  string
		secure bool
		want   int
	}{
		{valid, token, false, http.StatusNotFound},
		{valid, strings.Repeat("A", 43), true, http.StatusUnauthorized},
		{valid + valid, token, true, http.StatusBadRequest},
		{valid, token, true, http.StatusForbidden},
		{valid, token, true, http.StatusConflict},
	}
	for index, test := range tests {
		if got := request("/v1/offer", test.token, test.body, test.secure); got != test.want {
			t.Fatalf("request %d: got %d; want %d", index, got, test.want)
		}
	}
	if prompts != 1 {
		t.Fatalf("got %d confirmation prompts; want 1", prompts)
	}
}

func TestFramedVideo(t *testing.T) {
	var stream bytes.Buffer
	stream.WriteString("RMA1")
	for _, number := range []uint32{320, 180, 4} {
		if err := binary.Write(&stream, binary.LittleEndian, number); err != nil {
			t.Fatal(err)
		}
	}
	unit := []byte{0, 0, 1, 0x65}
	stream.Write(unit)
	count := 0
	err := readVideo(&stream, func(sample media.Sample) error {
		count++
		if !bytes.Equal(sample.Data, unit) || sample.Duration != frameDuration {
			t.Fatalf("unexpected sample: %+v", sample)
		}
		return nil
	})
	if err != io.EOF || count != 1 {
		t.Fatalf("got frames=%d err=%v; want 1 and EOF", count, err)
	}
}

func TestPairedPeersTransmitH264(t *testing.T) {
	t.Run("view only", func(t *testing.T) { testPairedPeers(t, false, false, false) })
	t.Run("separate input grant", func(t *testing.T) { testPairedPeers(t, true, false, false) })
	t.Run("input recovery", func(t *testing.T) { testPairedPeers(t, true, true, false) })
	t.Run("resolution boundary", func(t *testing.T) { testPairedPeers(t, true, false, true) })
}

func testPairedPeers(t *testing.T, control, recoverControl, resize bool) {
	device := &testInput{keyDown: make(chan struct{}, 1)}
	var factory inputFactory
	if control {
		factory = func(context.Context, context.CancelFunc) (inputDevice, error) {
			return device, nil
		}
	}
	deadline, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	ctx, stop := context.WithCancel(deadline)
	defer stop()
	ip := net.IPv4(127, 0, 0, 1)
	cert, _, err := makeCertificate(ip)
	if err != nil {
		t.Fatal(err)
	}
	var approved atomic.Bool
	var captured atomic.Bool
	clipboardEvents := make(chan hostEvent, 20)
	report := hostEvents(func(event hostEvent) { clipboardEvents <- event })
	clipboard := &desktopClipboard{report: report}
	var clipboardSource *desktopClipboard
	if recoverControl {
		clipboardSource = clipboard
	}
	sessionDone := make(chan (<-chan struct{}), 1)
	expected := []byte{0x65, 0x88, 0x84, 0x21}
	relay := func(ctx context.Context, send func(media.Sample) error) error {
		if !approved.Load() {
			return io.ErrUnexpectedEOF
		}
		captured.Store(true)
		tick := time.NewTicker(frameDuration)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
				if err := send(media.Sample{Data: append([]byte{0, 0, 0, 1}, expected...),
					Duration: frameDuration}); err != nil {
					return err
				}
			}
		}
	}
	sources := sessionSources{video: relay, clipboard: clipboardSource}
	var smaller atomic.Bool
	if resize {
		sources.displays = func(context.Context) []captureDisplay {
			return []captureDisplay{{name: "DISPLAY1", bounds: screenRect{0, 0, 1920, 1080}, primary: true}}
		}
		sources.displayEncoder = func(string) videoEncoder {
			return func(_ videoModes, _ *videoQuality, _ func(string) bool) mediaSource {
				return func(ctx context.Context, send func(media.Sample) error) error {
					return relay(ctx, func(sample media.Sample) error {
						picture := videoFrameInfo{resolution: 2, width: 1920, height: 1080}
						if smaller.Load() {
							picture = videoFrameInfo{resolution: 0, width: 960, height: 540}
						}
						sample.Metadata = picture
						return send(sample)
					})
				}
			}
		}
	}
	keyframes := make(chan struct{}, 1)
	if !control {
		sources.encoder = func(_ videoModes, video *videoQuality, _ func(string) bool) mediaSource {
			return func(ctx context.Context, send func(media.Sample) error) error {
				return relay(ctx, func(sample media.Sample) error {
					if video.takeKeyframe(time.Now()) {
						select {
						case keyframes <- struct{}{}:
						default:
						}
					}
					return send(sample)
				})
			}
		}
	}
	pairing, err := newPairServer(func(_ context.Context, _ string, _ string) bool {
		approved.Store(true)
		return true
	}, func(request context.Context, sdp string) (string, error) {
		answer, closed, err := prepareSession(request, ctx, stop, ip,
			sources, sdp, factory, report)
		sessionDone <- closed
		return answer, err
	})
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewUnstartedServer(pairing)
	host.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	host.StartTLS()
	defer host.Close()
	controller, err := newLANPeer(ip, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	payloads := make(chan []byte, 1)
	verifyDelay := control && !recoverControl && !resize
	delayPackets := make(chan *rtp.Packet, 1)
	delayID := make(chan uint8, 1)
	feedback := make(chan error, 1)
	controller.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		packet, _, err := track.ReadRTP()
		if err == nil {
			payloads <- packet.Payload
			if verifyDelay {
				for _, ext := range receiver.GetParameters().HeaderExtensions {
					if ext.URI == playoutDelayURI {
						delayID <- uint8(ext.ID)
					}
				}
				for {
					select {
					case delayPackets <- packet:
					case <-ctx.Done():
						return
					}
					packet, _, err = track.ReadRTP()
					if err != nil {
						return
					}
				}
			}
			if !control {
				feedback <- controller.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{
					MediaSSRC: uint32(track.SSRC()),
				}})
			}
		}
	})
	if _, err = controller.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatal(err)
	}
	channel, err := controller.CreateDataChannel("romate-session/1", nil)
	if err != nil {
		t.Fatal(err)
	}
	var dropPongs atomic.Bool
	var fallback atomic.Bool
	established := make(chan struct{}, 1)
	inputRecovery := make(chan struct{}, 1)
	fallbackReceived := make(chan struct{}, 1)
	displayEvents := make(chan string, 8)
	if resize {
		channel.OnOpen(func() {
			_ = channel.SendText(recoveryHello)
			_ = channel.SendText("display/1")
		})
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			value := string(message.Data)
			if message.IsString && strings.HasPrefix(value, "probe/") {
				_ = channel.SendText(value)
			} else if message.IsString && strings.HasPrefix(value, "display/") {
				displayEvents <- value
			}
		})
	}
	if recoverControl {
		ordered, retries := false, uint16(0)
		pulse, err := controller.CreateDataChannel(healthChannel, &webrtc.DataChannelInit{
			Ordered: &ordered, MaxRetransmits: &retries,
		})
		if err != nil {
			t.Fatal(err)
		}
		channel.OnOpen(func() { _ = channel.SendText(recoveryHello) })
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			value := string(message.Data)
			if message.IsString && value == "recover/input" {
				inputRecovery <- struct{}{}
			}
			if message.IsString && strings.HasPrefix(value, "probe/") && fallback.Load() && channel.SendText(value) == nil {
				select {
				case fallbackReceived <- struct{}{}:
				default:
				}
			}
		})
		pulse.OnMessage(func(message webrtc.DataChannelMessage) {
			value := string(message.Data)
			if message.IsString && strings.HasPrefix(value, "probe/") && !dropPongs.Load() {
				if pulse.SendText(value) == nil {
					select {
					case established <- struct{}{}:
					default:
					}
				}
			}
		})
	}
	input, err := controller.CreateDataChannel(inputChannel, nil)
	if err != nil {
		t.Fatal(err)
	}
	clip, err := controller.CreateDataChannel(clipboardChannel, nil)
	if err != nil {
		t.Fatal(err)
	}
	clipClosed := make(chan struct{})
	clip.OnClose(func() { close(clipClosed) })
	frames := make(chan webrtc.DataChannelMessage, 8)
	clip.OnMessage(func(message webrtc.DataChannelMessage) { frames <- message })
	rejected := make(chan struct{})
	grant := make(chan string, 4)
	input.OnClose(func() { close(rejected) })
	input.OnMessage(func(m webrtc.DataChannelMessage) {
		if m.IsString {
			grant <- string(m.Data)
		}
	})
	local, err := controller.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(controller)
	if err := controller.SetLocalDescription(local); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	encoded, err := json.Marshal(offer{Version: 1, SDP: controller.LocalDescription().SDP})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, host.URL+"/v1/offer", bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+base64.RawURLEncoding.EncodeToString(pairing.token[:]))
	response, err := host.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var reply offer
	err = json.NewDecoder(response.Body).Decode(&reply)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("offer could not be exchanged: status=%d error=%v", response.StatusCode, err)
	}
	if captured.Load() {
		t.Fatal("media started before remote negotiation")
	}
	if err := controller.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer, SDP: reply.SDP,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case packet := <-payloads:
		if !bytes.Equal(packet, expected) {
			t.Fatalf("unexpected RTP payload %x", packet)
		}
	case <-ctx.Done():
		t.Fatal("no H.264 RTP payload arrived")
	}
	if verifyDelay {
		var id uint8
		select {
		case id = <-delayID:
		case <-ctx.Done():
			t.Fatal("playout-delay extension was not negotiated")
		}
		for _, step := range []struct {
			command string
			want    []byte
		}{{"", nil}, {"playout/fast", []byte{0, 0, 0}}, {"playout/av", []byte{0, 0, 10}}, {"playout/auto", []byte{0, 15, 255}}} {
			if step.command != "" {
				if err := channel.SendText(step.command); err != nil {
					t.Fatal(err)
				}
			}
			for {
				select {
				case packet := <-delayPackets:
					if !bytes.Equal(packet.Payload, expected) {
						t.Fatal("playout preference changed H.264 data")
					}
					if !bytes.Equal(packet.GetExtension(id), step.want) {
						continue
					}
				case <-ctx.Done():
					t.Fatalf("missing RTP playout preference %q", step.command)
				}
				break
			}
		}
	}
	if !control {
		select {
		case err := <-feedback:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("no picture loss feedback was sent")
		}
		select {
		case <-keyframes:
		case <-ctx.Done():
			t.Fatal("the video source did not receive the RTCP keyframe request")
		}
	}
	if control {
		nextControlMessage := func() string {
			t.Helper()
			select {
			case mode := <-grant:
				return mode
			case <-ctx.Done():
				t.Fatal("authorized data channel did not receive the expected control message")
				return ""
			}
		}
		expectEnabled := func() {
			t.Helper()
			for _, want := range []string{"motion-end/1", "ack-probe/1", "tap/1", "enabled"} {
				if got := nextControlMessage(); got != want {
					t.Fatalf("unexpected input capability or permission: %q, want %q", got, want)
				}
			}
		}
		expectEnabled()
		if err := input.Send([]byte{inputKey, 'A', 1}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-device.keyDown:
		case <-ctx.Done():
			t.Fatal("authorized key was not delivered")
		}
		if resize {
			nextDisplay := func(prefix string) string {
				t.Helper()
				select {
				case message := <-displayEvents:
					if !strings.HasPrefix(message, prefix) {
						t.Fatalf("got %q, wanted prefix %q", message, prefix)
					}
					return strings.TrimPrefix(message, prefix)
				case <-ctx.Done():
					t.Fatalf("display event %q was not sent", prefix)
					return ""
				}
			}
			nextDisplay("display/list/DISPLAY1/")
			smaller.Store(true)
			nextDisplay("display/resize")
			marker := nextDisplay("display/frame/")
			if mode := nextControlMessage(); mode != "paused" {
				t.Fatalf("resolution switch did not pause input: %q", mode)
			}
			if err := input.Send([]byte{inputKey, 'B', 1}); err != nil {
				t.Fatal(err)
			}
			if err := channel.SendText("display/seen/" + marker); err != nil {
				t.Fatal(err)
			}
			nextDisplay("display/list/DISPLAY1/")
			barrier := nextControlMessage()
			if !strings.HasPrefix(barrier, "sync/") {
				t.Fatalf("resolution switch did not require a new input epoch: %q", barrier)
			}
			if err := input.SendText(barrier); err != nil {
				t.Fatal(err)
			}
			expectEnabled()
			if err := input.Send([]byte{inputKey, 'C', 1}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-device.keyDown:
			case <-ctx.Done():
				t.Fatal("input was not delivered after resizing")
			}
		}
		if recoverControl {
			epoch := exchangeClipboard(t, ctx, clipboard, clipboardEvents, clip, frames, "")
			select {
			case <-established:
			case <-ctx.Done():
				t.Fatal("recovery heartbeat was not negotiated")
			}
			// A stalled ordered transport can release more than 48 valid
			// events at once. It must fence the old inputs, not end the video.
			for range 96 {
				if err := input.Send([]byte{inputKey, 'A', 1}); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case barrier := <-grant:
				if !strings.HasPrefix(barrier, "sync/") {
					t.Fatalf("expected new input epoch after burst, got %q", barrier)
				}
				if err := input.Send([]byte{inputKey, 'B', 1}); err != nil {
					t.Fatal(err)
				}
				if err := input.SendText(barrier); err != nil {
					t.Fatal(err)
				}
				expectEnabled()
			case <-ctx.Done():
				t.Fatal("valid input burst disconnected the session")
			}
			select {
			case <-inputRecovery:
			case <-ctx.Done():
				t.Fatal("input-only recovery not advertised")
			}
			if err := channel.SendText("input/resync"); err != nil {
				t.Fatal(err)
			}
			nextEpoch := nextControlMessage()
			if !strings.HasPrefix(nextEpoch, "sync/") {
				t.Fatalf("input backpressure affected the whole session: %q", nextEpoch)
			}
			if err := input.Send([]byte{inputKey, 'B', 1}); err != nil {
				t.Fatal(err)
			}
			if err := input.SendText(nextEpoch); err != nil {
				t.Fatal(err)
			}
			expectEnabled()
			fallback.Store(true)
			dropPongs.Store(true)
			for range 2 {
				select {
				case <-fallbackReceived:
				case unexpected := <-grant:
					t.Fatalf("lost unreliable probes paused a live reliable channel: %q", unexpected)
				case <-ctx.Done():
					t.Fatal("recovery probes were not retried on the reliable channel")
				}
			}
			fallback.Store(false)
			if mode := nextControlMessage(); mode != "paused" {
				t.Fatalf("lost heartbeat did not pause input: %q", mode)
			}
			waitClipboardEvent(t, ctx, clipboardEvents, "clipboard-unavailable")
			dropPongs.Store(false)
			barrier := nextControlMessage()
			if !strings.HasPrefix(barrier, "sync/") {
				t.Fatalf("resumed connection did not require a new input barrier: %q", barrier)
			}
			if err := input.Send([]byte{inputKey, 'B', 1}); err != nil {
				t.Fatal(err)
			}
			if err := input.SendText(barrier); err != nil {
				t.Fatal(err)
			}
			expectEnabled()
			exchangeClipboard(t, ctx, clipboard, clipboardEvents, clip, frames, epoch)
			if err := input.Send([]byte{inputKey, 'C', 1}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-device.keyDown:
			case <-ctx.Done():
				t.Fatal("newly authorized input was not delivered after recovery")
			}
		}
	} else {
		select {
		case <-rejected:
		case <-ctx.Done():
			t.Fatal("view-only connection did not close the input channel")
		}
	}
	if clipboardSource == nil {
		select {
		case <-clipClosed:
		case <-ctx.Done():
			t.Fatal("the host left the clipboard channel open without a grant")
		}
	}
	if err := channel.SendText("stop"); err != nil {
		t.Fatal(err)
	}
	closed := <-sessionDone
	select {
	case <-closed:
	case <-deadline.Done():
		t.Fatal("remote stop did not close the media process")
	}
	if clipboardSource != nil {
		waitClipboardEvent(t, deadline, clipboardEvents, "clipboard-unavailable")
	}
	if control {
		want := "key 65 true,key 65 false,close"
		if recoverControl || resize {
			want = "key 65 true,key 65 false,key 67 true,key 67 false,close"
		}
		if got := strings.Join(device.seen, ","); got != want {
			t.Fatalf("remote stop failed to release held key: %s", got)
		}
	} else if len(device.seen) != 0 {
		t.Fatalf("view-only input reached the desktop: %v", device.seen)
	}
}

func waitClipboardEvent(t *testing.T, ctx context.Context, events <-chan hostEvent, kind string) hostEvent {
	t.Helper()
	for {
		select {
		case event := <-events:
			if event.Type == kind {
				return event
			}
			if strings.HasPrefix(event.Type, "clipboard-") {
				t.Fatalf("got unexpected clipboard event %q while waiting for %q", event.Type, kind)
			}
		case <-ctx.Done():
			t.Fatalf("clipboard event %q did not arrive", kind)
		}
	}
}

func exchangeClipboard(t *testing.T, ctx context.Context, desktop *desktopClipboard, events <-chan hostEvent,
	channel *webrtc.DataChannel, frames <-chan webrtc.DataChannelMessage, previousEpoch string) string {
	t.Helper()
	next := func() webrtc.DataChannelMessage {
		select {
		case message := <-frames:
			return message
		case <-ctx.Done():
			t.Fatal("clipboard frame did not arrive")
			return webrtc.DataChannelMessage{}
		}
	}
	if previousEpoch != "" {
		if message := next(); !message.IsString || string(message.Data) != "paused/"+previousEpoch {
			t.Fatal("the peer was not told to drop the old clipboard epoch")
		}
	}
	epoch := waitClipboardEvent(t, ctx, events, "clipboard-ready").Code
	if message := next(); !message.IsString || string(message.Data) != "ready/"+epoch ||
		epoch == previousEpoch || len(epoch) != clipboardEpoch {
		t.Fatal("the endpoints did not establish a fresh clipboard epoch")
	}
	for _, invalid := range [][]byte{
		append([]byte(epoch), 0xff), []byte(epoch + "a\x00b"),
		[]byte(epoch + strings.Repeat("x", clipboardLimit+1)), []byte(previousEpoch + "stale"),
	} {
		if err := channel.Send(invalid); err != nil {
			t.Fatal(err)
		}
	}
	text := strings.Repeat("a", 980) + "临时文字\n🧪\r\n "
	if len(text) != clipboardLimit {
		t.Fatalf("invalid test fixture size %d", len(text))
	}
	if err := channel.Send([]byte(epoch + text)); err != nil {
		t.Fatal(err)
	}
	if event := waitClipboardEvent(t, ctx, events, "clipboard-text"); event.Text != text {
		t.Fatal("the Windows host accepted an invalid frame or changed the clipboard text")
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	desktop.sendLocal(ctx, previousEpoch+" "+encoded)
	desktop.sendLocal(ctx, epoch+" "+encoded)
	waitClipboardEvent(t, ctx, events, "clipboard-sent")
	if message := next(); message.IsString || string(message.Data) != epoch+text {
		t.Fatal("the clipboard peer received stale or altered Windows text")
	}
	return epoch
}
