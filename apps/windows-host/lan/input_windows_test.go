package main

import (
	"os"
	"testing"
)

func TestWindowsDisplayPointMatchesDXGIOutput(t *testing.T) {
	encoder := os.Getenv("ROMATE_TEST_NVENC")
	if encoder == "" {
		t.Skip("set ROMATE_TEST_NVENC to verify the current Windows display geometry")
	}
	displays := enumerateDisplays(t.Context(), encoder)
	if len(displays) == 0 {
		t.Fatal("DXGI did not report an active NVIDIA display")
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
