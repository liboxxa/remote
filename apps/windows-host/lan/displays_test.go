package main

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type bufferedDisplay struct {
	state  webrtc.DataChannelState
	buffer uint64
	sent   []string
}

func (b *bufferedDisplay) ReadyState() webrtc.DataChannelState { return b.state }
func (b *bufferedDisplay) BufferedAmount() uint64              { return b.buffer }
func (b *bufferedDisplay) SendText(message string) error {
	b.sent = append(b.sent, message)
	return nil
}

func TestPictureReceiptSharesOneHeartbeatOnly(t *testing.T) {
	const message = "picture/00000001/00000002"
	channel := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	for _, buffered := range []uint64{0, 8, 22, 23, 25, 256} {
		channel.buffer = buffered
		sendPictureReceipt(channel, message)
	}
	channel.state, channel.buffer = webrtc.DataChannelStateClosed, 0
	sendPictureReceipt(channel, message)
	if !reflect.DeepEqual(channel.sent, []string{message, message, message}) {
		t.Fatalf("unexpected picture measurements: %v", channel.sent)
	}
}

func TestCongestedPresentation(t *testing.T) {
	client := &bufferedDisplay{state: webrtc.DataChannelStateOpen, buffer: 4096}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d := &displayState{client: client}
	s := &sessionRecovery{display: d, stop: stop, input: newRemoteInput(ctx)}
	s.input.start(&testInput{})
	s.input.enable()
	start := time.Now()
	for i, marker := range []string{"00000001", "00000002"} {
		if !s.pauseDisplay("display/resize", start.Add(time.Duration(i)*time.Millisecond)) || !d.send("display/frame/"+marker) {
			t.Fatal("temporary congestion aborted a display transition")
		}
	}
	s.tick(start)
	if ctx.Err() != nil || len(client.sent) > 0 || d.started != start || s.input.enabled {
		t.Fatal("congested transition closed or resumed early")
	}
	client.buffer = 0
	s.tick(start.Add(time.Second))
	if !reflect.DeepEqual(client.sent, []string{"display/resize", "display/frame/00000002"}) || d.started.IsZero() {
		t.Fatalf("did not preserve the latest presentation barrier: %v", client.sent)
	}
	client.buffer = 4096
	d.presented = true
	d.send("display/list/DISPLAY1/DISPLAY1,1280,720,true")
	s.finishPresentation()
	if d.started.IsZero() {
		t.Fatal("resumed before the catalog was sent")
	}
	client.buffer = 0
	s.tick(start.Add(2 * time.Second))
	if !d.started.IsZero() || d.presented {
		t.Fatal("rendered transition did not resume after draining")
	}
	client.state = webrtc.DataChannelStateClosed
	if d.send("display/resize") {
		t.Fatal("closed display channel accepted a transition")
	}
	client.state, client.buffer = webrtc.DataChannelStateOpen, 4096
	s.pauseDisplay("display/resize", start)
	s.tick(start.Add(displaySwitchLimit))
	if ctx.Err() == nil {
		t.Fatal("an unconfirmed display transition outlived its deadline")
	}
}

func TestDisplayCatalog(t *testing.T) {
	displays := readDisplays("DISPLAY1 0 0 2560 1600 1\r\nDISPLAY8 -1080 -420 1080 1920 0\r\n")
	if len(displays) != 2 || !displays[0].primary || displays[1].primary ||
		displays[1].bounds != (screenRect{-1080, -420, 1080, 1920}) {
		t.Fatalf("unexpected display layout: %+v", displays)
	}
	for _, invalid := range []string{
		"DISPLAY1 0 0 0 1600 1",
		"DISPLAY1 100000 0 2560 1600 1",
		"DISPLAY1 0 0 2560 1600 1\nDISPLAY1 -1080 0 1080 1920 0",
		"--stream 0 0 2560 1600 1",
	} {
		if readDisplays(invalid) != nil {
			t.Fatalf("accepted invalid display list: %q", invalid)
		}
	}
}

func TestVerifiedScaleContinuityAndStalePicture(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		scale, manual, restart, ack bool
	}{
		{"same-source", true, false, false, true},
		{"stalled", true, false, false, false},
		{"older-controller", false, false, false, false},
		{"user-requested", true, true, false, false},
		{"new-capture", true, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
			d := &displayState{client: client, displays: []captureDisplay{{name: "DISPLAY1"}}, pending: -1, scaleSupported: tc.scale}
			session := &sessionRecovery{ctx: ctx, stop: cancel, input: newRemoteInput(ctx), display: d, quality: newVideoQuality(), connected: true}
			if tc.manual {
				session.quality.resolution = '0'
			}
			device := &testInput{}
			session.input.start(device)
			session.input.enable()
			if err := session.input.reliable([]byte{inputKey, 'A', 1}); err != nil {
				t.Fatal(err)
			}
			err := session.playDisplays(ctx, func(string) mediaSource {
				return func(_ context.Context, write func(media.Sample) error) error {
					for _, frame := range []videoFrameInfo{
						{width: 1920, height: 1080, resolution: 2},
						{width: 960, height: 540, resolution: 0, encoderTimed: !tc.restart},
					} {
						if err := write(media.Sample{Metadata: frame}); err != nil {
							return err
						}
					}
					return nil
				}
			}, func(media.Sample) (uint32, error) { return 23, nil }, func() {})
			if err != nil || ctx.Err() != nil {
				t.Fatal(err, ctx.Err())
			}
			if tc.scale && !tc.manual && !tc.restart {
				if !session.input.enabled || len(device.seen) != 1 || client.sent[len(client.sent)-1] != "display/scale/00000017" {
					t.Fatalf("scale interrupted the held key: %v %v", device.seen, client.sent)
				}
				if tc.ack {
					d.confirmScale("00000017")
				} else {
					d.confirmScale("00000016")
				}
				session.tick(time.Now().Add(3 * time.Second))
				if tc.ack {
					if !session.input.enabled || len(device.seen) != 1 || !d.scaleAt.IsZero() {
						t.Fatal("acknowledged scale interrupted input")
					}
					return
				}
			}
			if session.input.enabled || !reflect.DeepEqual(device.seen, []string{"key 65 true", "key 65 false"}) ||
				client.sent[len(client.sent)-1] != "display/frame/00000017" || d.marker == "" {
				t.Fatalf("unconfirmed frame did not fence input: %v %v", device.seen, client.sent)
			}
		})
	}
}

func TestPinnedSizeGuardKeepsOnlyConfirmedSameScreenTransitions(t *testing.T) {
	q := newVideoQuality()
	q.settingsFrame(2, 2, videoResize|videoIndependent|videoFullHD)
	now := time.Now()
	q.command("resolution/2", now)
	client := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	d := &displayState{client: client, pending: -1, ready: true, scaleSupported: true}
	s := &sessionRecovery{display: d, quality: q, connected: true}
	full := videoFrameInfo{width: 1920, height: 1080, resolution: 2, encoderTimed: true}
	reduced := videoFrameInfo{width: 1280, height: 720, resolution: 1, encoderTimed: true}
	half := videoFrameInfo{width: 960, height: 540, resolution: 0, encoderTimed: true}
	q.resolutionFrame(full, frameDuration)
	q.budget.guard.active = true
	if _, target := q.resolutionFrame(full, frameDuration); target != 1 {
		t.Fatal("missing temporary cap")
	}
	// An encoder may already have a full-size frame in the pipe.
	q.resolutionFrame(full, frameDuration)
	if !s.canScale(reduced, full) || s.canScale(half, full) || s.canScale(full, reduced) {
		t.Fatal("unrelated size accepted or confirmed downscale refused")
	}
	d.scaleSupported = false
	if s.canScale(reduced, full) {
		t.Fatal("old client skipped the presentation barrier")
	}
	d.scaleSupported = true
	q.resolutionFrame(reduced, frameDuration)
	if s.canScale(reduced, full) {
		t.Fatal("reused a completed transition")
	}
	q.budget.guard.active = false
	q.resolutionFrame(reduced, frameDuration)
	if !s.canScale(full, reduced) {
		t.Fatal("guard recovery released input on the same screen")
	}
	reopened := full
	reopened.encoderTimed = false
	if s.canScale(reopened, reduced) {
		t.Fatal("reopened capture bypassed the presentation barrier")
	}
	q.command("resolution/1", now)
	q.command("resolution/2", now)
	q.resolutionFrame(reduced, frameDuration)
	if s.canScale(full, reduced) {
		t.Fatal("a manual edit reused a previous network adjustment")
	}
}

func TestProfileScaleNeedsIssuedCommandOnCurrentCapture(t *testing.T) {
	const modes = videoResize | videoIndependent | videoFullHD
	full := videoFrameInfo{width: 1920, height: 1080, resolution: 2, encoderTimed: true}
	reduced := videoFrameInfo{width: 1280, height: 720, resolution: 1, encoderTimed: true}
	for _, scenario := range []string{"applied", "no-write", "old-client", "unconfirmed", "replaced",
		"restarted", "new-route", "wrong-size", "no-callback", "stall"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
			d := &displayState{client: client, displays: []captureDisplay{{name: "DISPLAY1"}}, pending: -1,
				scaleSupported: scenario != "no-callback"}
			q := newVideoQuality()
			q.settingsFrame(2, 2, modes)
			s := &sessionRecovery{ctx: ctx, stop: cancel, input: newRemoteInput(ctx), display: d, quality: q, connected: true}
			device := &testInput{}
			s.input.start(device)
			s.input.enable()
			if err := s.input.reliable([]byte{inputKey, 'A', 1}); err != nil {
				t.Fatal(err)
			}
			source := func(string) mediaSource {
				return func(_ context.Context, write func(media.Sample) error) error {
					if err := write(media.Sample{Metadata: full}); err != nil {
						return err
					}
					now := time.Now()
					if scenario == "old-client" {
						q.command("resolution/1", now)
					} else {
						q.command("profile/4/4/1", now)
					}
					last := 2
					if scenario == "unconfirmed" {
						last = 0
					}
					plan := q.planEncoder(full, frameDuration, 2048, 2, 2, modes, last, now)
					next := reduced
					switch scenario {
					case "replaced":
						q.command("profile/2/2/0", now)
						q.command("profile/4/4/1", now)
					case "new-route":
						q.resetPathFeedback()
					case "restarted":
						next.encoderTimed = false
					case "wrong-size":
						next = videoFrameInfo{width: 960, height: 540, resolution: 0, encoderTimed: true}
					}
					if scenario != "no-write" {
						q.issuedResize(plan.resize)
					}
					// One more old picture was already in the pipe.
					q.planEncoder(full, frameDuration, 2048, 2, 2, modes, 1, now)
					return write(media.Sample{Metadata: next})
				}
			}
			if err := s.playDisplays(ctx, source, func(media.Sample) (uint32, error) { return 23, nil }, func() {}); err != nil {
				t.Fatal(err)
			}
			if scenario == "applied" || scenario == "stall" {
				if !s.input.enabled || len(device.seen) != 1 || d.scaleMarker != "00000017" {
					t.Fatal("expected seamless confirmed profile", device.seen, client.sent)
				}
				if scenario == "applied" {
					d.confirmScale("00000017")
					q.planEncoder(reduced, frameDuration, 2048, 4, 4, modes, 1, time.Now())
					if s.canScale(reduced, full) {
						t.Fatal("reused a completed command")
					}
					return
				}
				s.tick(time.Now().Add(3 * time.Second))
			}
			if s.input.enabled || d.marker != "00000017" || !reflect.DeepEqual(device.seen, []string{"key 65 true", "key 65 false"}) {
				t.Fatal("unverified transition did not fence controls", device.seen, client.sent)
			}
		})
	}
}

func TestPointerMapsToPhysicalDisplayWithinVirtualDesktop(t *testing.T) {
	for _, test := range []struct {
		point               uint16
		origin, wide, start int32
		screen, want        int32
	}{
		{0, -1080, 1080, -1080, 3640, -1080},
		{65535, -1080, 1080, -1080, 3640, -1},
		{0, 0, 2560, -1080, 3640, 0},
		{65535, 0, 2560, -1080, 3640, 2559},
		{32768, -420, 1920, -420, 2020, 540},
	} {
		absolute := desktopAxis(test.point, test.origin, test.wide, test.start, test.screen)
		if got := (absolute*test.screen)/65536 + test.start; got != test.want {
			t.Fatalf("mapped %+v to %d", test, got)
		}
	}
}

func TestVideoRTPClockContinuesAcrossEncoderSwitch(t *testing.T) {
	track, err := newVideoTrack()
	if err != nil {
		t.Fatal(err)
	}
	idr := []byte{0, 0, 0, 1, 0x65, 0x88, 0x84}
	first, err := track.write(media.Sample{Data: idr, Duration: time.Second / 30})
	if err != nil {
		t.Fatal(err)
	}
	boundary, err := track.write(media.Sample{Data: idr, Duration: time.Second / 120})
	if err != nil || boundary-first != 2999 {
		t.Fatalf("switch timestamp delta = %d, error %v", boundary-first, err)
	}
	next, err := track.write(media.Sample{Data: idr, Duration: time.Second / 120})
	if err != nil || next-boundary != 750 {
		t.Fatalf("new rate timestamp delta = %d, error %v", next-boundary, err)
	}
}

func TestCaptureReopensOnlyWithinOriginalGeometry(t *testing.T) {
	for _, changed := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		original := captureDisplay{name: "DISPLAY1", primary: true, bounds: screenRect{0, 0, 1920, 1080}}
		observed := original
		if changed {
			observed.bounds.width = 2560
		}
		recovery := &sessionRecovery{ctx: ctx, stop: cancel, input: newRemoteInput(ctx),
			display: &displayState{displays: []captureDisplay{original}, pending: -1,
				list: func(context.Context) []captureDisplay { return []captureDisplay{observed} }}}
		attempts, rendered := 0, 0
		err := recovery.playDisplays(ctx, func(name string) mediaSource {
			if name != original.name {
				t.Fatalf("capture reopened the wrong display: %s", name)
			}
			return func(_ context.Context, write func(media.Sample) error) error {
				attempts++
				if attempts == 1 {
					return errCaptureUnavailable
				}
				return write(media.Sample{})
			}
		}, func(media.Sample) (uint32, error) { return 1, nil }, func() { rendered++ })
		cancel()
		if changed && (err == nil || errors.Is(err, errCaptureUnavailable) || attempts != 1 || rendered != 0) {
			t.Fatalf("capture resumed after the display geometry changed: attempts=%d rendered=%d err=%v", attempts, rendered, err)
		}
		if !changed && (err != nil || attempts != 2 || rendered != 1 || recovery.display.reopening) {
			t.Fatalf("capture did not resume on the original display: attempts=%d rendered=%d err=%v", attempts, rendered, err)
		}
	}
}

func TestCaptureWaitsForMissingApprovedDisplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	approved := captureDisplay{name: "DISPLAY1", bounds: screenRect{0, 0, 1920, 1080}}
	checks, attempts := 0, 0
	session := &sessionRecovery{ctx: ctx, stop: cancel, input: newRemoteInput(ctx),
		display: &displayState{displays: []captureDisplay{approved}, pending: -1, list: func(context.Context) []captureDisplay {
			checks++
			if checks == 1 {
				return []captureDisplay{{name: "DISPLAY2", bounds: approved.bounds}}
			}
			return []captureDisplay{approved}
		}}}
	err := session.playDisplays(ctx, func(name string) mediaSource {
		attempts++
		if attempts > 1 && (checks < 2 || name != approved.name) {
			t.Fatal("capture opened before the approved monitor returned")
		}
		return func(context.Context, func(media.Sample) error) error {
			if attempts == 1 {
				return errCaptureUnavailable
			}
			return nil
		}
	}, nil, nil)
	if err != nil || attempts != 2 || checks != 2 {
		t.Fatalf("attempts=%d checks=%d err=%v", attempts, checks, err)
	}
}

func TestControlledResolutionChangeRequiresPresentationChannel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	device := &testInput{}
	input := newRemoteInput(ctx)
	input.start(device)
	input.enable()
	if err := input.reliable([]byte{inputKey, 'A', 1}); err != nil {
		t.Fatal(err)
	}
	session := &sessionRecovery{ctx: ctx, stop: cancel, input: input, controls: &webrtc.DataChannel{},
		display: &displayState{displays: []captureDisplay{{name: "DISPLAY1"}}, pending: -1}}
	frames := 0
	err := session.playDisplays(ctx, func(string) mediaSource {
		return func(_ context.Context, write func(media.Sample) error) error {
			if err := write(media.Sample{Metadata: videoFrameInfo{width: 1920, height: 1080}}); err != nil {
				return err
			}
			return write(media.Sample{Metadata: videoFrameInfo{width: 960, height: 540}})
		}
	}, func(media.Sample) (uint32, error) { frames++; return uint32(frames), nil }, func() {})
	if frames != 1 || !errors.Is(err, context.Canceled) || input.enabled ||
		!reflect.DeepEqual(device.seen, []string{"key 65 true", "key 65 false"}) {
		t.Fatalf("unconfirmed resolution change kept input or sent a frame: frames=%d events=%v err=%v", frames, device.seen, err)
	}
}

func TestSkippedVideoNeverAcknowledgesARenderBoundary(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	session := &sessionRecovery{ctx: ctx, stop: cancel, input: newRemoteInput(ctx),
		display: &displayState{client: client, displays: []captureDisplay{{name: "DISPLAY1"}}, pending: -1}}
	writes, first := 0, 0
	err := session.playDisplays(ctx, func(string) mediaSource {
		return func(_ context.Context, write func(media.Sample) error) error {
			for _, width := range []uint32{1280, 1280, 1920, 1920} {
				if err := write(media.Sample{Metadata: videoFrameInfo{width: width, height: 720}}); err != nil {
					return err
				}
			}
			return nil
		}
	}, func(media.Sample) (uint32, error) {
		writes++
		if writes%2 == 1 {
			return 0, errSkipVideo
		}
		return uint32(writes), nil
	}, func() { first = writes })
	if err != nil || first != 2 || session.display.marker != "00000004" || len(client.sent) != 3 {
		t.Fatalf("skipped frame acknowledged: first=%d messages=%v err=%v", first, client.sent, err)
	}
}
