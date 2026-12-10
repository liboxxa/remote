package main

import (
	"testing"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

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
