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

func TestUHDFrameRequiresNegotiatedUHD(t *testing.T) {
	var pipe bytes.Buffer
	pipe.WriteString("RMA6")
	if err := binary.Write(&pipe, binary.LittleEndian, []uint32{3840, 2160, uint32(videoUltraHD), 4, qualityHigh, 0, qualityHigh}); err != nil {
		t.Fatal(err)
	}
	pipe.Write([]byte{0, 0, 1, 0x65})
	count := 0
	read := func(_ media.Sample, fps, rate int, modes videoModes) error {
		if fps != qualityHigh || rate != qualityHigh || modes != videoUltraHD|videoIndependent {
			t.Fatalf("unexpected UHD frame rate=%d bitrate=%d modes=%v", fps, rate, modes)
		}
		count++
		return nil
	}
	if err := readVideoFrames(bytes.NewReader(pipe.Bytes()), videoIndependent, read); err == nil || count != 0 {
		t.Fatal("unnegotiated UHD frame was accepted")
	}
	if err := readVideoFrames(&pipe, videoIndependent|videoUltraHD, read); !errors.Is(err, io.EOF) || count != 1 {
		t.Fatalf("negotiated UHD frame failed: read %d, %v", count, err)
	}
}

func TestResolutionFrameRequiresNegotiatedGeometry(t *testing.T) {
	const modes = videoIndependent | videoUltraHD | videoResize
	for _, test := range []struct {
		offered videoModes
		size    uint32
		valid   bool
	}{
		{modes, 2560, true},
		{modes &^ videoResize, 2560, false},
		{modes &^ videoUltraHD, 2560, false},
		{modes, 2562, false},
	} {
		var stream bytes.Buffer
		stream.WriteString("RMA7")
		words := []uint32{3840, 2160, uint32(videoUltraHD), 4, qualityHigh, 0, qualityHigh, 1, test.size, 1440}
		if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
		stream.Write([]byte{0, 0, 1, 0x65})
		var received bool
		err := readVideoFrames(&stream, test.offered, func(sample media.Sample, _, _ int, negotiated videoModes) error {
			if negotiated != modes || sample.Metadata != (videoFrameInfo{resolution: 1, width: 2560, height: 1440}) {
				t.Fatalf("unexpected resized video metadata: %v, modes %v", sample.Metadata, negotiated)
			}
			received = true
			return nil
		})
		if test.valid != received || test.valid != errors.Is(err, io.EOF) {
			t.Fatalf("offer = %v, width = %d: frame received = %t, err = %v", test.offered, test.size, received, err)
		}
	}
}
