package main

import (
	"image"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	previewGetDC     = user32.NewProc("GetDC")
	previewReleaseDC = user32.NewProc("ReleaseDC")
	previewStretch   = gdi32.NewProc("StretchBlt")
	previewMode      = gdi32.NewProc("SetStretchBltMode")
	previewOrigin    = gdi32.NewProc("SetBrushOrgEx")
)

// Read one bounded picture of the exact approved monitor only. The
// thread never changes desktop. Recheck the active station, input desktop
// and physical monitor identity both before and after the copy.
func previewScreen(display captureDisplay, edge int) *image.RGBA {
	defer enterMonitorPixelContext()()
	allowed := func() bool {
		if !defaultInputDesktop() {
			return false
		}
		if _, err := displayPoint(display, 0, 0); err != nil {
			return false
		}
		desktop, _, _ := threadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
		var interactive uint32
		ok, _, _ := userObjectName.Call(desktop, 6, uintptr(unsafe.Pointer(&interactive)), 4, 0) // UOI_IO
		return ok != 0 && interactive != 0
	}
	b := display.bounds
	if b.width < 2 || b.height < 2 || b.width >= 32768 || b.height >= 32768 || edge < 1 || edge > 896 || !allowed() {
		return nil
	}
	largest := max(int(b.width), int(b.height), edge)
	w, h := max(1, int(b.width)*edge/largest), max(1, int(b.height)*edge/largest)
	screen, _, _ := previewGetDC.Call(0)
	if screen == 0 {
		return nil
	}
	defer previewReleaseDC.Call(0, screen)
	dc, _, _ := createCursorDC.Call(screen)
	if dc == 0 {
		return nil
	}
	defer deleteCursorDC.Call(dc)
	header := struct {
		size          uint32
		width, height int32
		planes, bits  uint16
		rest          [6]uint32
	}{size: 40, width: int32(w), height: -int32(h), planes: 1, bits: 32}
	var pixels unsafe.Pointer
	dib, _, _ := createDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if dib == 0 {
		return nil
	}
	defer deleteBitmap.Call(dib)
	prior, _, _ := selectBitmap.Call(dc, dib)
	if prior == 0 || prior == ^uintptr(0) || pixels == nil {
		return nil
	}
	defer selectBitmap.Call(dc, prior)
	if ok, _, _ := previewMode.Call(dc, 4); ok == 0 {
		return nil
	}
	if ok, _, _ := previewOrigin.Call(dc, 0, 0, 0); ok == 0 {
		return nil
	}
	if ok, _, _ := previewStretch.Call(dc, 0, 0, uintptr(w), uintptr(h), screen, uintptr(b.left), uintptr(b.top),
		uintptr(b.width), uintptr(b.height), 0x40cc0020); ok == 0 {
		return nil
	}
	if ok, _, _ := flushDrawing.Call(); ok == 0 || !allowed() {
		return nil
	}
	source := unsafe.Slice((*byte)(pixels), w*h*4)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(source); i += 4 {
		dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = source[i+2], source[i+1], source[i], 255
	}
	return dst
}
