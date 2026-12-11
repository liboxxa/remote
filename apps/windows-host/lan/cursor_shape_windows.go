package main

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32          = windows.NewLazySystemDLL("gdi32.dll")
	cursorIconInfo = user32.NewProc("GetIconInfo")
	drawCursorIcon = user32.NewProc("DrawIconEx")
	createCursorDC = gdi32.NewProc("CreateCompatibleDC")
	deleteCursorDC = gdi32.NewProc("DeleteDC")
	deleteBitmap   = gdi32.NewProc("DeleteObject")
	selectBitmap   = gdi32.NewProc("SelectObject")
	getBitmap      = gdi32.NewProc("GetObjectW")
	createDIB      = gdi32.NewProc("CreateDIBSection")
	flushDrawing   = gdi32.NewProc("GdiFlush")
)

type cursorBitmap struct {
	kind, width, height, stride int32
	planes, bits                uint16
	pixels                      uintptr
}

func cursorShapePixels(cursor uintptr) []byte {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if cursor == 0 || !defaultInputDesktop() {
		return nil
	}
	var info struct {
		icon, hotX, hotY uint32
		mask, color      uintptr
	}
	if ok, _, _ := cursorIconInfo.Call(cursor, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return nil
	}
	defer deleteBitmap.Call(info.mask)
	if info.color != 0 {
		defer deleteBitmap.Call(info.color)
	}
	var bounds cursorBitmap
	// 单色指针的位图上下分别保存 AND 和 XOR 掩码。
	bitmap := info.color
	if bitmap == 0 {
		bitmap = info.mask
	}
	if ok, _, _ := getBitmap.Call(bitmap, unsafe.Sizeof(bounds), uintptr(unsafe.Pointer(&bounds))); ok == 0 {
		return nil
	}
	if info.color == 0 {
		bounds.height /= 2
	}
	if bounds.width < 1 || bounds.height < 1 || bounds.width > 1024 || bounds.height > 1024 ||
		info.hotX >= uint32(bounds.width) || info.hotY >= uint32(bounds.height) {
		return nil
	}
	const limit = 96
	longest := max(bounds.width, bounds.height)
	w, h := bounds.width, bounds.height
	if longest > limit {
		w, h = max(1, w*limit/longest), max(1, h*limit/longest)
	}
	hotX, hotY := info.hotX*uint32(w)/uint32(bounds.width), info.hotY*uint32(h)/uint32(bounds.height)
	return drawCursorPixels(cursor, w, h, byte(hotX), byte(hotY))
}

func drawCursorPixels(cursor uintptr, width, height int32, hotX, hotY byte) []byte {
	dc, _, _ := createCursorDC.Call(0)
	if dc == 0 {
		return nil
	}
	defer deleteCursorDC.Call(dc)
	// BITMAPINFOHEADER, uncompressed top-down BGRA.
	header := struct {
		size          uint32
		width, height int32
		planes, bits  uint16
		rest          [6]uint32
	}{size: 40, width: width, height: -height, planes: 1, bits: 32}
	var pixels unsafe.Pointer
	dib, _, _ := createDIB.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if dib == 0 || pixels == nil {
		return nil
	}
	defer deleteBitmap.Call(dib)
	prior, _, _ := selectBitmap.Call(dc, dib)
	if prior == 0 || prior == ^uintptr(0) {
		return nil
	}
	defer selectBitmap.Call(dc, prior)

	buf := unsafe.Slice((*byte)(pixels), int(width*height*4))
	draw := func(background byte) bool {
		for i := range buf {
			buf[i] = background
		}
		ok, _, _ := drawCursorIcon.Call(dc, 0, 0, cursor, uintptr(width), uintptr(height), 0, 0, 3)
		flushDrawing.Call()
		return ok != 0
	}
	if !draw(0) {
		return nil
	}
	packet := make([]byte, 4+len(buf))
	copy(packet, []byte{byte(width), byte(height), hotX, hotY})
	copy(packet[4:], buf)
	if !draw(255) {
		return nil
	}
	for i := 0; i < len(buf); i += 4 {
		black := packet[4+i : 8+i]
		blue, green, red := int(black[0]), int(black[1]), int(black[2])
		db, dg, dr := int(buf[i])-blue, int(buf[i+1])-green, int(buf[i+2])-red
		if min(db, dg, dr) < 0 {
			// 全透明的白色标记交给浏览器按反色像素合成。
			copy(black, []byte{255, 255, 255, 0})
			continue
		}
		alpha := 255 - max(db, dg, dr)
		if alpha == 0 {
			clear(black)
			continue
		}
		black[0], black[1], black[2], black[3] = byte(min(255, red*255/alpha)),
			byte(min(255, green*255/alpha)), byte(min(255, blue*255/alpha)), byte(alpha)
	}
	return packet
}
