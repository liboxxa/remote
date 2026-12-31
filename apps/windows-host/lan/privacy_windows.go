package main

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	privacyExitButton = 101
	privacyStopButton = 102
	privacyHotkey     = 103
	wmPrivacyExit     = 0x8001
	excludeCapture    = 0x11 // WDA_EXCLUDEFROMCAPTURE
)

var (
	privacySetAffinity = user32.NewProc("SetWindowDisplayAffinity")
	privacyGetAffinity = user32.NewProc("GetWindowDisplayAffinity")
	privacyLayered     = user32.NewProc("SetLayeredWindowAttributes")
	privacyRegisterKey = user32.NewProc("RegisterHotKey")
	privacyReleaseKey  = user32.NewProc("UnregisterHotKey")
	privacyPosition    = user32.NewProc("SetWindowPos")
	privacyVisible     = user32.NewProc("IsWindowVisible")
	privacyMinimized   = user32.NewProc("IsIconic")
	privacyWindowRect  = user32.NewProc("GetWindowRect")
	privacyClientRect  = user32.NewProc("GetClientRect")
	privacyMonitors    = user32.NewProc("EnumDisplayMonitors")
	privacySetTitle    = user32.NewProc("SetWindowTextW")
	privacyPaintStart  = user32.NewProc("BeginPaint")
	privacyPaintEnd    = user32.NewProc("EndPaint")
	privacyDrawText    = user32.NewProc("DrawTextW")
	privacyFont        = gdi32.NewProc("CreateFontW")
	privacyTextColor   = gdi32.NewProc("SetTextColor")
	privacyTextMode    = gdi32.NewProc("SetBkMode")
	privacyStockObject = gdi32.NewProc("GetStockObject")
	privacyComposition = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmIsCompositionEnabled")
)

// Older builds silently turn 0x11 into WDA_MONITOR, which would also
// black out the remote picture. This feature always requires composition.
func privacyAvailable() bool {
	if windows.RtlGetVersion().BuildNumber < 19041 || privacyComposition.Find() != nil {
		return false
	}
	var enabled int32
	hr, _, _ := privacyComposition.Call(uintptr(unsafe.Pointer(&enabled)))
	return hr == 0 && enabled != 0
}

type privacyLayout struct {
	rects [16]winRect
	count int
}

var privacyMonitorProc = windows.NewCallback(func(_ uintptr, _ uintptr, rect *winRect, layout *privacyLayout) uintptr {
	if rect == nil || layout.count == len(layout.rects) || rect.right <= rect.left || rect.bottom <= rect.top {
		return 0
	}
	layout.rects[layout.count] = *rect
	layout.count++
	return 1
})

func currentPrivacyLayout() (privacyLayout, bool) {
	var layout privacyLayout
	ok, _, _ := privacyMonitors.Call(0, 0, privacyMonitorProc, uintptr(unsafe.Pointer(&layout)))
	return layout, ok != 0 && layout.count != 0
}

// Each pane is opaque on the monitor and transparent to hit testing. It
// never takes focus, blocks hardware input or changes any display setting.
// The ordinary control status window remains visible above the panes.
type privacyLayer struct {
	status  uintptr
	control *privacyControl
	panes   []uintptr
	layout  privacyLayout
	buttons []uintptr
	normal  winRect
	hotkey  bool
}

func (s *privacyLayer) tick() {
	action := s.control.want.Swap(0)
	if len(s.panes) != 0 && !s.intact() {
		s.close()
		s.control.report("unavailable")
		return
	}
	if action == 0 {
		return
	}
	state := s.control.status()
	if action == privacyClose && state == "on" {
		s.close()
		state = "off"
	} else if action == privacyOpen && state == "off" {
		if s.open() {
			state = "on"
		} else {
			s.close()
			state = "unavailable"
		}
	}
	s.control.report(state)
}

func (s *privacyLayer) localExit() {
	if len(s.panes) != 0 {
		s.close()
		s.control.report("local")
	}
}

func (s *privacyLayer) open() bool {
	if !defaultInputDesktop() || !privacyAvailable() {
		return false
	}
	// Ctrl+Alt+Shift+P, registered only for the lifetime of the panes.
	if ok, _, _ := privacyRegisterKey.Call(s.status, privacyHotkey, 0x4007, 'P'); ok == 0 {
		return false
	}
	s.hotkey = true
	if ok, _, _ := privacyWindowRect.Call(s.status, uintptr(unsafe.Pointer(&s.normal))); ok == 0 {
		return false
	}
	if !s.openPanes() {
		return false
	}
	// Keep the local exit and stop actions on the standard, captured
	// status window. Create children in their parent's DPI context so
	// that both buttons fit on mixed-scale desktops.
	screenWidth, _, _ := systemMetrics.Call(0)
	const width = 404
	left := max(0, (int(screenWidth)-width)/2)
	if ok, _, _ := privacyPosition.Call(s.status, ^uintptr(0), uintptr(left), 20, width, 116, 0x0050); ok == 0 {
		return false
	}
	var client winRect
	gotArea, _, _ := privacyClientRect.Call(s.status, uintptr(unsafe.Pointer(&client)))
	if gotArea == 0 || client.right < 284 || client.bottom < 34 || !s.title("Remote · 正在远程控制 · 隐私屏已开启") {
		return false
	}
	buttonWidth := (client.right - 36) / 2
	buttonHeight := min(client.bottom-8, 36)
	for i, label := range []string{"退出隐私屏", "断开连接"} {
		name, _ := windows.UTF16PtrFromString("BUTTON")
		text, _ := windows.UTF16PtrFromString(label)
		hwnd, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(text)),
			0x50000000, uintptr(12+int32(i)*(buttonWidth+12)), uintptr((client.bottom-buttonHeight)/2),
			uintptr(buttonWidth), uintptr(buttonHeight), s.status, uintptr(privacyExitButton+i), 0, 0)
		runtime.KeepAlive(text)
		runtime.KeepAlive(name)
		if hwnd == 0 {
			return false
		}
		s.buttons = append(s.buttons, hwnd)
	}
	return s.intact() && defaultInputDesktop()
}

func (s *privacyLayer) openPanes() bool {
	defer enterMonitorPixelContext()()
	layout, ok := currentPrivacyLayout()
	if !ok {
		return false
	}
	s.layout = layout
	picture := localPrivacyPicture()
	for _, rect := range layout.rects[:layout.count] {
		hwnd := createPrivacyPane(rect, picture)
		if hwnd == 0 {
			return false
		}
		s.panes = append(s.panes, hwnd)
	}
	return true
}

func (s *privacyLayer) title(label string) bool {
	text, _ := windows.UTF16PtrFromString(label)
	ok, _, _ := privacySetTitle.Call(s.status, uintptr(unsafe.Pointer(text)))
	runtime.KeepAlive(text)
	return ok != 0
}

func (s *privacyLayer) intact() bool {
	defer enterMonitorPixelContext()()
	layout, ok := currentPrivacyLayout()
	if !ok || layout != s.layout || len(s.panes) != layout.count {
		return false
	}
	visible, _, _ := privacyVisible.Call(s.status)
	minimized, _, _ := privacyMinimized.Call(s.status)
	if visible == 0 || minimized != 0 || len(s.buttons) != 2 {
		return false
	}
	for _, button := range s.buttons {
		if shown, _, _ := privacyVisible.Call(button); shown == 0 {
			return false
		}
	}
	for i, hwnd := range s.panes {
		var affinity uint32
		var bounds winRect
		visible, _, _ := privacyVisible.Call(hwnd)
		valid, _, _ := privacyGetAffinity.Call(hwnd, uintptr(unsafe.Pointer(&affinity)))
		sized, _, _ := privacyWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&bounds)))
		if visible == 0 || valid == 0 || affinity != excludeCapture || sized == 0 || bounds != layout.rects[i] {
			return false
		}
	}
	return true
}

func (s *privacyLayer) close() {
	for _, handle := range s.panes {
		destroyWindow.Call(handle)
		privacyBackgrounds.Delete(handle)
	}
	s.panes = nil
	for _, handle := range s.buttons {
		destroyWindow.Call(handle)
	}
	s.buttons = nil
	if s.hotkey {
		privacyReleaseKey.Call(s.status, privacyHotkey)
		s.hotkey = false
		if r := s.normal; r.right > r.left && r.bottom > r.top {
			s.title("Remote: Remote control active - close to stop")
			privacyPosition.Call(s.status, ^uintptr(0), uintptr(r.left), uintptr(r.top),
				uintptr(r.right-r.left), uintptr(r.bottom-r.top), 0x0010)
		}
	}
}

func createPrivacyPane(r winRect, picture *privacyPicture) uintptr {
	name, _ := windows.UTF16PtrFromString("RemotePrivacyScreen")
	title, _ := windows.UTF16PtrFromString("Remote · 本机正在接受远程控制")
	instance, _, _ := moduleHandle.Call(0)
	black, _, _ := privacyStockObject.Call(4) // BLACK_BRUSH
	class := inputWindowClass{size: uint32(unsafe.Sizeof(inputWindowClass{})), proc: privacyPaneProc,
		instance: instance, name: uintptr(unsafe.Pointer(name)), background: black}
	atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 && err != windows.ERROR_CLASS_ALREADY_EXISTS {
		return 0
	}
	hwnd, _, _ := createWindow.Call(0x080800a8, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)),
		0x80000000, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top),
		0, 0, instance, 0)
	runtime.KeepAlive(name)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		return 0
	}
	layered, _, _ := privacyLayered.Call(hwnd, 0, 255, 2)
	excluded, _, _ := privacySetAffinity.Call(hwnd, excludeCapture)
	if layered == 0 || excluded == 0 {
		destroyWindow.Call(hwnd)
		return 0
	}
	if picture != nil {
		privacyBackgrounds.Store(hwnd, picture)
	}
	if ok, _, _ := privacyPosition.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, 0x0053); ok == 0 {
		privacyBackgrounds.Delete(hwnd)
		destroyWindow.Call(hwnd)
		return 0
	}
	return hwnd
}

var privacyPaneProc = windows.NewCallback(func(window, message, wparam, lparam uintptr) uintptr {
	if message != 0x000f { // WM_PAINT
		result, _, _ := defaultWindowProc.Call(window, message, wparam, lparam)
		return result
	}
	var paint struct {
		dc              uintptr
		erase           int32
		rect            winRect
		restore, update int32
		reserved        [32]byte
	}
	dc, _, _ := privacyPaintStart.Call(window, uintptr(unsafe.Pointer(&paint)))
	if dc == 0 {
		return 0
	}
	defer privacyPaintEnd.Call(window, uintptr(unsafe.Pointer(&paint)))
	var bounds winRect
	privacyClientRect.Call(window, uintptr(unsafe.Pointer(&bounds)))
	if picture, ok := privacyBackgrounds.Load(window); ok {
		picture.(*privacyPicture).draw(dc, bounds)
	}
	privacyTextMode.Call(dc, 1)
	unit := max(11, min(30, bounds.right/35, bounds.bottom/18))
	line := func(text string, y, size int32, weight, color uintptr) {
		family, _ := windows.UTF16PtrFromString("Microsoft YaHei UI")
		font, _, _ := privacyFont.Call(uintptr(-size), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(family)))
		runtime.KeepAlive(family)
		if font != 0 {
			previous, _, _ := selectBitmap.Call(dc, font)
			defer deleteBitmap.Call(font)
			defer selectBitmap.Call(dc, previous)
		}
		privacyTextColor.Call(dc, color)
		value, _ := windows.UTF16PtrFromString(text)
		rect := winRect{0, bounds.bottom/2 + y - size, bounds.right, bounds.bottom/2 + y + size}
		privacyDrawText.Call(dc, uintptr(unsafe.Pointer(value)), ^uintptr(0), uintptr(unsafe.Pointer(&rect)), 0x825)
		runtime.KeepAlive(value)
	}
	line("Remote   /   隐私屏", -4*unit, unit, 600, 0xf0db83)
	line("此电脑正在被远程控制", -unit, unit*2, 600, 0xffffff)
	line("按 Ctrl + Alt + Shift + P 退出隐私屏", 2*unit, unit, 400, 0xe1d4cb)
	line("点击屏幕上方的「断开连接」可停止控制", 4*unit, unit, 400, 0xe1d4cb)
	return 0
})
