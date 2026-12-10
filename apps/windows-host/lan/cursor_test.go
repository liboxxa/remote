package main

import (
	"bytes"
	"encoding/binary"
	"testing"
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
