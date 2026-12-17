package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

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
