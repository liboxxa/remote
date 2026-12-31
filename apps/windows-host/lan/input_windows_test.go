package main

import (
	"os"
	"testing"
	"time"
)

func TestTapDurationOnlyForInstantStationaryClick(t *testing.T) {
	now := time.Now()
	point := inputPoint{320, 750}
	press := tapPress{point, now}
	if wait := press.remaining(&point, now.Add(3*time.Millisecond)); wait != 17*time.Millisecond {
		t.Fatalf("unexpected remaining click duration: %v", wait)
	}
	if press.remaining(nil, now) != 0 || press.remaining(&inputPoint{320, 751}, now) != 0 ||
		press.remaining(&point, now.Add(40*time.Millisecond)) != 0 || (tapPress{}).remaining(&point, now) != 0 {
		t.Fatal("release, movement or long press should not be delayed")
	}
}

// Explicit opt-in: briefly moves the cursor on the interactive desktop, never
// clicks, and restores its original position. Run with mixed display scaling.
func TestWindowsMixedDPICursorRoundTrip(t *testing.T) {
	encoder := os.Getenv("REMOTE_TEST_NVENC")
	if encoder == "" || os.Getenv("REMOTE_TEST_POINTER") != "1" {
		t.Skip("set REMOTE_TEST_POINTER=1 and REMOTE_TEST_NVENC for the supervised cursor test")
	}
	displays := enumerateDisplays(t.Context(), encoder)
	if len(displays) == 0 {
		t.Fatal("missing displays")
	}
	originalX, originalY, _, ok := physicalCursor()
	if !ok || isDown(1) || isDown(2) || isDown(4) {
		t.Fatal("need the normal desktop and no mouse buttons held")
	}
	defer func() {
		defer enterMonitorPixelContext()()
		if ok, _, _ := user32.NewProc("SetPhysicalCursorPos").Call(uintptr(originalX), uintptr(originalY)); ok == 0 {
			t.Error("could not restore pointer")
		}
	}()
	for _, display := range displays {
		t.Run(display.name, func(t *testing.T) {
			bounds := display.bounds
			input := &windowsInput{display: display}
			for _, at := range []inputPoint{{33177, 29490}, {16384, 16384}, {63000, 3200}, {49151, 49151}} {
				if isDown(1) || isDown(2) || isDown(4) {
					t.Fatal("pointer in use")
				}
				x := bounds.left + int32((int64(at.x)*int64(bounds.width-1)+32767)/65535)
				y := bounds.top + int32((int64(at.y)*int64(bounds.height-1)+32767)/65535)
				if err := input.move(at.x, at.y); err != nil {
					t.Fatal(err)
				}
				time.Sleep(50 * time.Millisecond)
				actualX, actualY, _, visible := physicalCursor()
				t.Logf("requested (%d,%d), observed (%d,%d)", x, y, actualX, actualY)
				if !visible || x != actualX || y != actualY {
					t.Errorf("physical cursor did not match the captured pixel on %s", display.name)
				}
			}
		})
	}
}

func TestWindowsDisplayPointMatchesActiveMonitor(t *testing.T) {
	encoder := os.Getenv("REMOTE_TEST_NVENC")
	if encoder == "" {
		t.Skip("set REMOTE_TEST_NVENC to verify the current Windows display geometry")
	}
	displays := enumerateDisplays(t.Context(), encoder)
	if len(displays) == 0 {
		t.Fatal("Windows did not report an active monitor")
	}
	for _, display := range displays {
		t.Run(display.name, func(t *testing.T) {
			topLeft, err := displayPoint(display, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			bottomRight, err := displayPoint(display, 65535, 65535)
			if err != nil || bottomRight.x <= topLeft.x || bottomRight.y <= topLeft.y ||
				topLeft.flags != mouseMove|mouseAbsolute|mouseVirtual {
				t.Fatalf("unexpected mapped corners: %+v to %+v: %v", topLeft, bottomRight, err)
			}
			display.name = "DISPLAY0000"
			if _, err := displayPoint(display, 0, 0); err == nil {
				t.Fatal("accepted coordinates for a different Windows display")
			}
		})
	}
}
