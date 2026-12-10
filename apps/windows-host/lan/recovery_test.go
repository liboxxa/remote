package main

import (
	"context"
	"encoding/binary"
	"reflect"
	"testing"
	"time"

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
