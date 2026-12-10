package main

import (
	"encoding/binary"
	"testing"
)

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
