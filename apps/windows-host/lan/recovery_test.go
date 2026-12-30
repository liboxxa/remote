package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

func TestReliableHeartbeatBeforeJitterCrossesDeadline(t *testing.T) {
	start := time.Now()
	pulse := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	reliable := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx),
		supported: true, connected: true, lastReply: start, pulse: pulse, healthControl: reliable}
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	s.tick(at(1000))
	s.pulseReply("probe/1", at(1002))
	s.tick(at(2001)) // This unreliable probe is lost.
	if len(reliable.sent) != 0 {
		t.Fatal("duplicated a healthy heartbeat")
	}
	s.tick(at(3001)) // 1999 ms since the reply. The next tick will be too late.
	if !reflect.DeepEqual(reliable.sent, []string{"probe/3"}) || pulse.sent[2] != reliable.sent[0] {
		t.Fatalf("missing reliable copy before deadline: %v", reliable.sent)
	}
	s.pulseReply("probe/3", at(3030))
	s.pulseReply("probe/3", at(3090)) // the second copy grants no extra time
	s.tick(at(4003))
	if s.inRecovery() || !s.lastReply.Equal(at(3030)) || len(reliable.sent) != 1 {
		t.Fatal("fresh reliable echo failed to prevent a false pause, or duplicate extended the deadline")
	}
	s.tick(at(5001))
	s.tick(at(6030))
	if !s.inRecovery() || !s.suspended.Equal(at(6030)) {
		t.Fatal("losing both echoes must still suspend at the original deadline")
	}
	s.pulseReply("probe/5", at(6031))
	if !s.inRecovery() {
		t.Fatal("a late fallback echo cleared a later pause")
	}
}

func TestSessionRecoveryFencesRemoteInput(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	device := &testInput{}
	input := newRemoteInput(ctx)
	input.start(device)
	input.enable()
	for _, event := range [][]byte{
		{inputKey, 'A', 1}, {inputButton, 1, 0, 0, 0, 20, 0, 30, 0, 0, 1},
	} {
		if err := input.reliable(event); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	health := &sessionRecovery{ctx: ctx, stop: stop, input: input, supported: true, connected: true,
		lastReply: now, probes: [3]heartbeatProbe{{value: "probe/1", sent: now.Add(time.Second)}}}
	interruption := now.Add(heartbeatMiss)
	health.tick(interruption)
	if !health.inRecovery() || ctx.Err() != nil {
		t.Fatal("short outage did not leave the authorized session available")
	}
	health.pulseReply("probe/1", interruption.Add(time.Millisecond))
	if !health.inRecovery() {
		t.Fatal("a heartbeat sent before suspension resumed the session")
	}

	health.probes[1] = heartbeatProbe{value: "probe/2", sent: interruption.Add(2 * time.Millisecond)}
	health.pulseReply("probe/2", interruption.Add(3*time.Millisecond))
	if health.inRecovery() {
		t.Fatal("a fresh heartbeat did not restore the connection")
	}
	if err := input.reliable([]byte{inputText, 'x'}); err != nil {
		t.Fatal(err)
	}
	want := []string{"key 65 true", "move 20 30", "button 0 true", "button 0 false", "key 65 false"}
	if !reflect.DeepEqual(device.seen, want) {
		t.Fatalf("desktop events = %q; want %q", device.seen, want)
	}
	var move [12]byte
	binary.LittleEndian.PutUint32(move[:4], 1)
	binary.LittleEndian.PutUint32(move[4:8], 42)
	health.inputEpoch = 123
	health.pendingSync = "sync/0000007b"
	health.inputMessage("sync/0000007a")
	if input.enabled || health.pendingSync == "" {
		t.Fatal("old input barrier reenabled control")
	}
	health.inputMessage("sync/0000007b")
	if !input.enabled || health.pendingSync != "" {
		t.Fatal("could not enable the post-recovery input epoch")
	}
	if err := input.motion(move[:]); err != nil || len(device.seen) != len(want) {
		t.Fatal("a delayed pointer packet from the old epoch reached Windows")
	}
	binary.LittleEndian.PutUint32(move[:4], 123)
	if err := input.motion(move[:]); err != nil || len(device.seen) != len(want)+1 {
		t.Fatal("the fresh pointer epoch was not accepted")
	}
	if sample := health.cursorPosition(); sample.versioned {
		t.Fatal("legacy receivers should receive the original cursor packet")
	}
	health.message(nil, "cursor/2", interruption)
	if sample := health.cursorPosition(); !sample.versioned || sample.epoch != 123 || sample.motion != 42 {
		t.Fatalf("cursor sample did not acknowledge the new input epoch: %+v", sample)
	}
}

func TestHandoffInputRequiresBothProofs(t *testing.T) {
	for _, order := range []string{"early", "missing", "wrong", "restart", "second-pause", "disconnected"} {
		t.Run(order, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			now := time.Now()
			out := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
			s := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx), controls: out,
				connected: true, supported: true, suspended: now, restarting: true}
			s.input.start(&testInput{})
			defer s.input.close()
			if !s.prepareInputSync() {
				t.Fatal("no input barrier")
			}
			early := s.pendingSync
			switch order {
			case "early":
				s.inputMessage(early)
			case "wrong":
				s.inputMessage("sync/expired")
			case "restart":
				s.inputMessage(early)
				s.beginRestart()
			case "second-pause":
				s.inputMessage(early)
				s.pause(now.Add(time.Millisecond), "receiver-paused")
			case "disconnected":
				s.state(webrtc.PeerConnectionStateDisconnected)
				s.inputMessage(early)
				s.state(webrtc.PeerConnectionStateConnected)
			}
			s.restarting = false
			if s.input.enabled || !s.inRecovery() {
				t.Fatal("control before a fresh heartbeat")
			}
			probe := s.nextProbe(now.Add(2 * time.Millisecond))
			s.probes[0] = probe
			s.pulseReply(probe.value, now.Add(3*time.Millisecond))
			if s.inRecovery() {
				t.Fatal("heartbeat did not restore transport")
			}
			if order == "early" {
				if s.pendingSync != "" || !s.input.enabled || s.handoffEcho {
					t.Fatal("expected a single grant without a second trip")
				}
			} else {
				if s.input.enabled || s.pendingSync == "" || s.handoffEcho || len(out.sent) != 1 || out.sent[0] != s.pendingSync {
					t.Fatal("missing the ordinary input barrier")
				}
				if early != s.pendingSync {
					s.inputMessage(early)
					if s.input.enabled {
						t.Fatal("late reply opened a later barrier")
					}
				}
				s.inputMessage(s.pendingSync)
				if !s.input.enabled {
					t.Fatal("ordinary synchronization failed")
				}
			}
		})
	}
}

func TestInputBackpressureDoesNotSuspendMedia(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	device := &testInput{}
	input := newRemoteInput(ctx)
	input.start(device)
	input.enable()
	reliable := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	s := &sessionRecovery{ctx: ctx, stop: stop, input: input, connected: true, controls: reliable}
	if err := input.reliable([]byte{inputKey, 'A', 1}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	request := func() { s.message(nil, "input/resync", now) }
	request()
	if !input.enabled || len(reliable.sent) != 0 {
		t.Fatal("an unnegotiated reset must have no effect")
	}
	s.supported = true
	request()
	request()
	if input.enabled || s.inRecovery() || ctx.Err() != nil || s.pendingSync == "" ||
		!reflect.DeepEqual(reliable.sent, []string{s.pendingSync}) {
		t.Fatalf("need a single input-only barrier, got %q", reliable.sent)
	}
	if err := input.reliable([]byte{inputKey, 'B', 1}); err != nil {
		t.Fatal(err)
	}
	s.inputMessage(s.pendingSync)
	if !input.enabled || !reflect.DeepEqual(device.seen, []string{"key 65 true", "key 65 false"}) {
		t.Fatalf("stale input reached the desktop or key stuck: %q", device.seen)
	}
	s.pulseReply("pause", now)
	request()
	if s.pendingSync != "" || input.enabled || !s.inRecovery() {
		t.Fatal("input pressure superseded the route recovery")
	}
	s.controls = nil
	request()
	if ctx.Err() != nil || input.enabled {
		t.Fatal("a viewer without an input channel cannot request control")
	}
}

func TestHandoffInputReceiptIsOrderedAndBounded(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	input, device := newRemoteInput(ctx), &testInput{}
	input.start(device)
	input.enable()
	stream := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	s := &sessionRecovery{ctx: ctx, stop: stop, input: input, connected: true, supported: true,
		controls: stream, routes: &sessionRoutes{available: true}}
	s.announceInput()
	if !strings.Contains(strings.Join(stream.sent, ","), "drain/1,") {
		t.Fatal("no input receipt capability")
	}
	stream.sent = nil
	const marker = "drain/bc012398"
	s.inputMessage(marker)
	s.routes.negotiated.Store(true)
	for _, bad := range []string{"drain/", "drain/1", "drain/xx012398", marker + "f", "drain/+c012398"} {
		s.inputMessage(bad)
	}
	s.pendingSync = "sync/00000031"
	s.inputMessage(marker)
	s.pendingSync = ""
	s.suspended = time.Now()
	s.inputMessage(marker)
	s.suspended = time.Time{}
	if len(stream.sent) != 0 || ctx.Err() != nil {
		t.Fatalf("acknowledged unauthorized or expired input %v", stream.sent)
	}
	for _, edge := range []byte{1, 0} {
		if err := input.reliable([]byte{inputKey, 'B', edge}); err != nil {
			t.Fatal(err)
		}
	}
	s.inputMessage(marker)
	s.inputMessage("drain/00000002")
	if !reflect.DeepEqual(stream.sent, []string{marker}) || !input.enabled ||
		!reflect.DeepEqual(device.seen, []string{"key 66 true", "key 66 false"}) || ctx.Err() != nil {
		t.Fatal("receipt must neither replay input nor grant control", stream.sent, device.seen)
	}
}

func TestRefusedBatchIsNotReplayed(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	device := &testInput{}
	input := newRemoteInput(ctx)
	input.start(device)
	input.enable()
	reliable := &bufferedDisplay{state: webrtc.DataChannelStateOpen}
	s := &sessionRecovery{ctx: ctx, stop: stop, input: input, connected: true, supported: true, controls: reliable}
	for _, err := range []error{errInputPacket, errors.New("desktop switched"), errors.Join(errInputRefused, io.ErrShortWrite)} {
		if s.resyncInput(err) || !input.enabled {
			t.Fatal("incomplete or unsafe input batch was treated as recoverable")
		}
	}
	if err := input.reliable([]byte{inputKey, 'A', 1}); err != nil {
		t.Fatal(err)
	}
	if !s.resyncInput(errInputRefused) || !s.resyncInput(errInputRefused) || input.enabled || s.inRecovery() ||
		s.pendingSync == "" || !reflect.DeepEqual(reliable.sent, []string{s.pendingSync, "input/refused"}) {
		t.Fatal("expected a single synchronization and permission notice", reliable.sent)
	}
	_ = input.reliable([]byte{inputKeyTap, 13})
	s.inputMessage(s.pendingSync)
	if !input.enabled || ctx.Err() != nil || !reflect.DeepEqual(device.seen, []string{"key 65 true", "key 65 false"}) {
		t.Fatal("missed a release or replayed a dropped event", device.seen)
	}
	if err := input.reliable([]byte{inputKey, 'B', 1}); err != nil {
		t.Fatal(err)
	}
	device.failUp = true
	if s.resyncInput(errInputRefused) || input.enabled {
		t.Fatal("cannot continue if releasing an existing key failed")
	}
	if err := input.close(); err != nil || input.keys['B'] {
		t.Fatal("close did not retry releasing the remaining key")
	}
}

func TestSessionRecoveryExpiresAndLegacyStops(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	health := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx), supported: true}
	health.state(webrtc.PeerConnectionStateDisconnected)
	if !health.inRecovery() || ctx.Err() != nil {
		t.Fatal("recoverable transport loss closed the session immediately")
	}
	health.tick(health.suspended.Add(recoveryLimit))
	if ctx.Err() == nil {
		t.Fatal("expired session still had live authorization")
	}

	legacyCtx, legacyStop := context.WithCancel(context.Background())
	defer legacyStop()
	legacy := &sessionRecovery{ctx: legacyCtx, stop: legacyStop, input: newRemoteInput(legacyCtx)}
	legacy.state(webrtc.PeerConnectionStateDisconnected)
	if legacyCtx.Err() == nil {
		t.Fatal("a peer lacking recovery support did not close after transport loss")
	}
}

func TestReliablePauseFencesLostPulse(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	input := newRemoteInput(ctx)
	device := &testInput{}
	input.start(device)
	input.enable()
	if err := input.reliable([]byte{inputKey, 'A', 1}); err != nil {
		t.Fatal(err)
	}
	health := &sessionRecovery{ctx: ctx, stop: stop, input: input, connected: true, supported: true}
	now := time.Now()
	health.message(nil, "pause", now)
	health.message(nil, "pause", now.Add(time.Second))
	if !health.suspended.Equal(now) || input.enabled || ctx.Err() != nil ||
		!reflect.DeepEqual(device.seen, []string{"key 65 true", "key 65 false"}) {
		t.Fatalf("reliable pause failed to release once: %v", device.seen)
	}
}

func TestNewProbeInPauseClockTick(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	now := time.Unix(123, 0)
	s := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx), supported: true, connected: true,
		probes: [3]heartbeatProbe{{value: "probe/1", sent: now}}}
	s.message(nil, "pause", now)
	s.pulseReply("probe/1", now)
	if !s.inRecovery() {
		t.Fatal("same-tick probe issued before release was accepted")
	}
	s.probes[1] = heartbeatProbe{value: "probe/2", sent: now}
	s.pulseReply("probe/2", now)
	if s.inRecovery() || s.resumedProbe != 2 {
		t.Fatal("fresh challenge and reply within one clock tick must resume")
	}
}

func TestReliablePauseDoesNotReopenRecoveredOutage(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	health := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx),
		connected: true, supported: true, sequence: 0xa}
	now := time.Now()
	health.message(nil, "pause/9", now)
	if !health.inRecovery() {
		t.Fatal("the first reliable pause must take effect immediately")
	}
	health.probes[0] = heartbeatProbe{value: "probe/a", sent: now.Add(time.Second)}
	health.pulseReply("probe/a", now.Add(1100*time.Millisecond))
	if health.inRecovery() {
		t.Fatal("new heartbeat did not end recovery")
	}
	// The health channel can overtake a reliable pause queued before the restart.
	for _, message := range []string{"pause/9", "pause/0", "pause/b", "pause/", "pause/x", "pause/10000000000000000"} {
		health.message(nil, message, now.Add(1200*time.Millisecond))
		if health.inRecovery() {
			t.Fatalf("stale or invalid %q paused the recovered route", message)
		}
	}
	health.message(nil, "pause/a", now.Add(1300*time.Millisecond))
	if !health.inRecovery() {
		t.Fatal("a new outage after the same heartbeat was ignored")
	}
}

func TestRenegotiationRechecksBandwidthButKeepsInputSuspended(t *testing.T) {
	now := time.Now()
	q := newVideoQuality()
	q.narrow = bandwidthProbe{failed: now, holdUntil: now.Add(35 * time.Second)}
	q.stableWindows = 3
	q.lastFeedback = now
	q.fpsChoice = '4'
	q.retryFPSAfter = now.Add(12 * time.Second)
	s := &sessionRecovery{quality: q, suspended: now, restarting: true}
	s.finishRestart()
	if s.restarting || s.suspended.IsZero() || !q.narrow.holdUntil.IsZero() || q.stableVideo(now) {
		t.Fatal("new ICE route inherited the old link assessment or restored input prematurely")
	}
	if q.fpsChoice != '4' || !q.retryFPSAfter.After(now) {
		t.Fatal("new route reset a user preference or the local decode limit")
	}
}

func TestEarlyVideoTransportLossHoldsInputUntilVideoAndProbe(t *testing.T) {
	for _, failure := range []error{ice.ErrNoCandidatePairs, io.ErrClosedPipe} {
		ctx, cancel := context.WithCancel(t.Context())
		health := &sessionRecovery{ctx: ctx, stop: cancel, input: newRemoteInput(ctx), connected: true}
		now := time.Now()
		if err := health.videoResult(failure, now); !errors.Is(err, failure) {
			t.Fatal("legacy receiver masked a failed video write")
		}
		health.supported = true
		if !errors.Is(health.videoResult(errors.Join(failure, failure), now), errSkipVideo) || !health.inRecovery() {
			t.Fatal("lost pair before ICE's disconnected callback ended the session")
		}
		health.probes[0] = heartbeatProbe{value: "probe/1", sent: now.Add(time.Millisecond)}
		health.pulseReply("probe/1", now.Add(2*time.Millisecond))
		if !health.inRecovery() {
			t.Fatal("one live heartbeat hid a broken video sender")
		}
		if err := health.videoResult(nil, now.Add(3*time.Millisecond)); err != nil || !health.inRecovery() {
			t.Fatal("a local video write cannot by itself resume input")
		}
		health.probes[0] = heartbeatProbe{value: "probe/2", sent: now.Add(4 * time.Millisecond)}
		health.pulseReply("probe/2", now.Add(5*time.Millisecond))
		if health.inRecovery() || ctx.Err() != nil {
			t.Fatal("failed to resume after video and a fresh heartbeat")
		}
		fatal := errors.New("invalid RTP")
		if err := health.videoResult(fatal, now.Add(time.Second)); !errors.Is(err, fatal) {
			t.Fatal("non-network errors must terminate capture")
		}
		cancel()
	}
}

func TestFilePickerDeferralNeedsPermissionAndHasDeadline(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	now := time.Now()
	recovery := &sessionRecovery{ctx: ctx, stop: stop, input: newRemoteInput(ctx),
		supported: true, connected: true, lastReply: now}
	recovery.message(nil, "file-picker", now)
	if !recovery.pickerUntil.IsZero() {
		t.Fatal("unapproved file capability changed the session timeout")
	}
	recovery.files = &sessionFiles{desktop: &desktopFiles{}}
	recovery.message(nil, "file-picker", now)
	recovery.message(nil, "file-picker", now.Add(10*time.Second))
	if !recovery.pickerUntil.Equal(now.Add(fileDecision)) {
		t.Fatal("duplicate file picker message extended its deadline")
	}
	recovery.tick(now.Add(heartbeatMiss))
	if recovery.inRecovery() || ctx.Err() != nil {
		t.Fatal("heartbeat timeout closed an approved file picker prematurely")
	}
	resumed := now.Add(2 * heartbeatMiss)
	recovery.message(nil, "file-picker-end", resumed)
	if !recovery.lastReply.Equal(resumed) || !recovery.pickerUntil.IsZero() {
		t.Fatal("returning from the picker did not restore the normal heartbeat interval")
	}
	recovery.message(nil, "file-picker", resumed)
	recovery.tick(resumed.Add(fileDecision))
	if ctx.Err() == nil {
		t.Fatal("file picker outlived the authorization deadline")
	}
}
