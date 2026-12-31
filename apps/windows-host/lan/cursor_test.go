package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestCursorPacketKeepsLegacyLayoutAndIncludesInputVersion(t *testing.T) {
	sample := cursorSample{position: [5]byte{1, 24, 1, 96, 2}, epoch: 0x11223344, motion: 0x55667788}
	legacy := sample.packet(17)
	if len(legacy) != 7 || !bytes.Equal(legacy, []byte{17, 0, 1, 24, 1, 96, 2}) {
		t.Fatalf("invalid legacy packet: %x", legacy)
	}
	sample.versioned = true
	packet := sample.packet(17)
	if len(packet) != 15 || !bytes.Equal(packet[:7], legacy) ||
		binary.LittleEndian.Uint32(packet[7:11]) != sample.epoch || binary.LittleEndian.Uint32(packet[11:15]) != sample.motion {
		t.Fatalf("invalid versioned packet: %x", packet)
	}
}

func TestCursorPayloadUsesSelectedDisplayCoordinates(t *testing.T) {
	left := screenRect{left: -1920, top: 0, width: 1920, height: 1080}
	for _, sample := range []struct {
		x, y    int32
		visible byte
		mx, my  uint16
	}{
		{-1920, 0, 1, 0, 0},
		{-1, 1079, 1, 65535, 65535},
		{0, 540, 0, 0, 0},
		{-1, -1, 0, 0, 0},
	} {
		packet := cursorPayload(left, sample.x, sample.y)
		if packet[0] != sample.visible || binary.LittleEndian.Uint16(packet[1:3]) != sample.mx ||
			binary.LittleEndian.Uint16(packet[3:5]) != sample.my {
			t.Fatalf("unexpected cursor payload for %d, %d: %x", sample.x, sample.y, packet)
		}
	}
}

func TestCursorWakeCoalescesOnlyAppliedPointerVersions(t *testing.T) {
	r := newRemoteInput(t.Context())
	r.start(&testInput{})
	move := make([]byte, 12)
	send := func(epoch, seq uint32) {
		t.Helper()
		binary.LittleEndian.PutUint32(move[:4], epoch)
		binary.LittleEndian.PutUint32(move[4:], seq)
		if err := r.motion(move); err != nil {
			t.Fatal(err)
		}
	}
	send(0, 1)
	if len(r.cursorWake) != 0 || !r.enable() {
		t.Fatal("a suspended move woke the cursor")
	}
	send(0, 1)
	send(0, 2)
	send(0, 3)
	if len(r.cursorWake) != 1 || cap(r.cursorWake) != 1 {
		t.Fatal("cursor wake must coalesce")
	}
	<-r.cursorWake
	s := &sessionRecovery{input: r, cursorEpochs: true}
	if sample := s.cursorPosition(); sample.motion != 3 || sample.epoch != 0 {
		t.Fatalf("notification did not retain the newest position version: %+v", sample)
	}
	send(0, 2)
	send(1, 4)
	if err := r.reliable([]byte{inputKeyTap, 'A'}); err != nil || len(r.cursorWake) != 0 {
		t.Fatal("a stale move or unrelated key caused a cursor report", err)
	}
	if err := r.reliable([]byte{inputTap, 1, 0, 0, 0, 4, 0, 5, 0, 0}); err != nil || len(r.cursorWake) != 1 {
		t.Fatal("completed tap did not wake the cursor", err)
	}
	if err := r.suspend(); err != nil || len(r.cursorWake) != 0 {
		t.Fatal("a queued cursor wake crossed suspension", err)
	}
}

type cursorRecorder struct {
	buffer  atomic.Uint64
	packets chan []byte
}

func (r *cursorRecorder) ReadyState() webrtc.DataChannelState { return webrtc.DataChannelStateOpen }
func (r *cursorRecorder) BufferedAmount() uint64              { return r.buffer.Load() }
func (r *cursorRecorder) Send(data []byte) error {
	r.packets <- bytes.Clone(data)
	return nil
}

func TestCursorPublishFastFeedbackAndBoundedBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		input := newRemoteInput(ctx)
		input.start(&testInput{})
		input.enable()
		s := &sessionRecovery{ctx: ctx, input: input, cursorEpochs: true}
		receiver := &cursorRecorder{packets: make(chan []byte, 32)}
		go s.publishCursor(receiver)
		synctest.Wait()
		time.Sleep(80 * time.Millisecond)
		synctest.Wait()
		var packets [][]byte
		check := func(n int, motion uint32) {
			t.Helper()
			synctest.Wait()
			for len(receiver.packets) > 0 {
				packets = append(packets, <-receiver.packets)
			}
			if len(packets) != n || len(packets[n-1]) != 15 || binary.LittleEndian.Uint32(packets[n-1][11:]) != motion {
				t.Fatalf("want %d cursor updates through %d, got %v", n, motion, packets)
			}
		}
		check(1, 0)
		move := func(seq byte) {
			t.Helper()
			if err := input.motion([]byte{0, 0, 0, 0, seq, 0, 0, 0, 0, 0, 0, 0}); err != nil {
				t.Fatal(err)
			}
		}
		move(1)
		check(2, 1) // No wait for the next poll.
		move(2)
		move(3)
		time.Sleep(15 * time.Millisecond)
		check(2, 1)
		time.Sleep(2 * time.Millisecond)
		check(3, 3)
		receiver.buffer.Store(10)
		move(4)
		time.Sleep(100 * time.Millisecond)
		check(3, 3)
		receiver.buffer.Store(0)
		time.Sleep(40 * time.Millisecond)
		check(4, 4)
		time.Sleep(100 * time.Millisecond)
		check(5, 4) // The first report after the mouse stops can be lost.
		time.Sleep(500 * time.Millisecond)
		check(5, 4)
		cancel()
		synctest.Wait()
		time.Sleep(2 * time.Second)
		check(5, 4)
	})
}

func TestLegacyCursorStaysOnPeriodicPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		input := newRemoteInput(ctx)
		input.start(&testInput{})
		input.enable()
		s := &sessionRecovery{ctx: ctx, input: input}
		receiver := &cursorRecorder{packets: make(chan []byte, 32)}
		go s.publishCursor(receiver)
		synctest.Wait()
		time.Sleep(80 * time.Millisecond)
		if err := input.motion([]byte{0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(750 * time.Millisecond)
		synctest.Wait()
		if len(receiver.packets) != 1 || len(<-receiver.packets) != 7 || len(input.cursorWake) != 1 {
			t.Fatal("legacy peer unexpectedly consumed a wake or changed its report layout")
		}
		time.Sleep(300 * time.Millisecond)
		synctest.Wait()
		if len(receiver.packets) != 1 || len(<-receiver.packets) != 7 {
			t.Fatal("missing periodic legacy position refresh")
		}
	})
}

func TestCursorConfirmsQuietEpochOnceAndForgetsBlockedReports(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		input := newRemoteInput(ctx)
		input.start(&testInput{})
		input.enable()
		s := &sessionRecovery{ctx: ctx, input: input, cursorEpochs: true}
		receiver := &cursorRecorder{packets: make(chan []byte, 32)}
		go s.publishCursor(receiver)
		synctest.Wait()
		time.Sleep(80 * time.Millisecond)
		check := func(epoch uint32, seq uint16) {
			t.Helper()
			synctest.Wait()
			if len(receiver.packets) != 1 {
				t.Fatalf("want one fresh sample for epoch %d sequence %d, got %d", epoch, seq, len(receiver.packets))
			}
			data := <-receiver.packets
			if len(data) != 15 || binary.LittleEndian.Uint16(data) != seq || binary.LittleEndian.Uint32(data[7:]) != epoch {
				t.Fatal("unexpected cursor packet", data)
			}
		}
		tap := func(epoch byte) {
			t.Helper()
			if err := input.reliable([]byte{inputTap, epoch, 0, 0, 0, 4, 0, 5, 0, 0}); err != nil {
				t.Fatal(err)
			}
		}
		check(0, 1)
		tap(1)
		check(1, 2) // The first unordered position may be lost.
		time.Sleep(96 * time.Millisecond)
		check(1, 3)
		time.Sleep(250 * time.Millisecond)
		tap(2)
		check(2, 4)
		time.Sleep(24 * time.Millisecond)
		tap(3)
		check(3, 5) // The newer action supersedes the older confirmation.
		receiver.buffer.Store(1)
		time.Sleep(250 * time.Millisecond)
		receiver.buffer.Store(0)
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()
		if len(receiver.packets) != 0 {
			t.Fatal("replayed a stale cursor confirmation")
		}
	})
}
