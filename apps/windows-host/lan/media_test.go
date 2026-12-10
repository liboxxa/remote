package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/pion/webrtc/v4/pkg/media"
)

func TestDesktopIdleGapAdvancesRTPClock(t *testing.T) {
	var stream bytes.Buffer
	stream.WriteString("RMA5")
	writeWords := func(words ...uint32) {
		t.Helper()
		if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
	}
	writeWords(1280, 720, 0)
	frame := []byte{0, 0, 0, 1, 0x65, 0x88, 0x84}
	for _, gap := range []uint32{0, 220_000, 0, 10_000_001} {
		writeWords(uint32(len(frame)), qualityHigh, gap)
		stream.Write(frame)
	}
	track, err := newVideoTrack()
	if err != nil {
		t.Fatal(err)
	}
	var timestamps []uint32
	err = readVideoFrames(&stream, 0, func(sample media.Sample, tier, _ int, modes videoModes) error {
		if tier != qualityHigh || modes != 0 {
			t.Fatalf("unexpected video configuration: tier=%d, modes=%d", tier, modes)
		}
		timestamp, err := track.write(sample)
		timestamps = append(timestamps, timestamp)
		return err
	})
	if err == nil || errors.Is(err, io.EOF) || len(timestamps) != 3 {
		t.Fatalf("invalid idle gap was not rejected: frames=%d, error=%v", len(timestamps), err)
	}
	if extra := timestamps[1] - timestamps[0]; extra != 22_799 {
		t.Fatalf("RTP clock during idle = %d, want 22799 ticks", extra)
	}
	if regular := timestamps[2] - timestamps[1]; regular != 3000 {
		t.Fatalf("RTP clock after idle = %d, want 3000 ticks", regular)
	}
}
