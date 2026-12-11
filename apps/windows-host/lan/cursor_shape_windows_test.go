package main

import (
	"bytes"
	"runtime"
	"testing"
	"unsafe"
)

func TestPhysicalCursorUsesMonitorPixels(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, _ := threadDPI.Call(^uintptr(3))
	if previous == 0 {
		t.Skip("per-monitor DPI context unavailable")
	}
	defer threadDPI.Call(previous)
	var point struct{ x, y int32 }
	if ok, _, _ := getPhysicalCursor.Call(uintptr(unsafe.Pointer(&point))); ok == 0 {
		t.Skip("interactive pointer unavailable")
	}
	threadDPI.Call(^uintptr(0)) // DPI_AWARENESS_CONTEXT_UNAWARE, like a host worker.
	x, y, _, visible := physicalCursor()
	if !visible {
		t.Skip("a visible desktop pointer is required")
	}
	threadDPI.Call(^uintptr(3))
	var after struct{ x, y int32 }
	getPhysicalCursor.Call(uintptr(unsafe.Pointer(&after)))
	if point != after {
		t.Skip("local pointer moved during sampling")
	}
	if x != point.x || y != point.y {
		t.Fatalf("cursor returned (%d,%d), monitor pixels are (%d,%d)", x, y, point.x, point.y)
	}
}

func TestWindowsCursorShapeUsesNativeIconAndHotspot(t *testing.T) {
	if !defaultInputDesktop() {
		t.Skip("the normal interactive Windows desktop is required")
	}
	loadCursor := user32.NewProc("LoadCursorW")
	arrowHandle, _, _ := loadCursor.Call(0, 32512) // IDC_ARROW
	textHandle, _, _ := loadCursor.Call(0, 32513)  // IDC_IBEAM
	arrow, text := cursorShapePixels(arrowHandle), cursorShapePixels(textHandle)
	for i, shape := range [][]byte{arrow, text} {
		if len(shape) < 8 || len(shape) != 4+int(shape[0])*int(shape[1])*4 || shape[2] >= shape[0] || shape[3] >= shape[1] {
			t.Fatalf("native cursor %d did not produce bounded pixels and hotspot", i)
		}
		visible := false
		for pixel := 4; pixel < len(shape); pixel += 4 {
			if shape[pixel+3] != 0 || shape[pixel] == 255 {
				visible = true
				break
			}
		}
		if !visible {
			t.Fatalf("native cursor %d was fully transparent", i)
		}
	}
	if bytes.Equal(arrow, text) || bytes.Equal(arrow[2:4], text[2:4]) {
		t.Fatal("the pointer and text cursors must have distinct shapes and hotspots")
	}
}
