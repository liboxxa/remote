package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	mouseMove     = 0x0001
	mouseAbsolute = 0x8000
	mouseVirtual  = 0x4000
	keyExtended   = 0x0001
	keyUp         = 0x0002
	keyUnicode    = 0x0004

	wmClose   = 0x0010
	wmDestroy = 0x0002
	wmTimer   = 0x0113
)

var (
	queryInputTick    = windows.NewLazySystemDLL("kernel32.dll").NewProc("QueryPerformanceCounter")
	user32            = windows.NewLazySystemDLL("user32.dll")
	sendInput         = user32.NewProc("SendInput")
	asyncKeyState     = user32.NewProc("GetAsyncKeyState")
	getPhysicalCursor = user32.NewProc("GetPhysicalCursorPos")
	getCursorInfo     = user32.NewProc("GetCursorInfo")
	openInputDesktop  = user32.NewProc("OpenInputDesktop")
	closeDesktop      = user32.NewProc("CloseDesktop")
	threadDesktop     = user32.NewProc("GetThreadDesktop")
	station           = user32.NewProc("GetProcessWindowStation")
	userObjectName    = user32.NewProc("GetUserObjectInformationW")

	registerClass     = user32.NewProc("RegisterClassExW")
	createWindow      = user32.NewProc("CreateWindowExW")
	destroyWindow     = user32.NewProc("DestroyWindow")
	defaultWindowProc = user32.NewProc("DefWindowProcW")
	getMessage        = user32.NewProc("GetMessageW")
	dispatchMessage   = user32.NewProc("DispatchMessageW")
	postMessage       = user32.NewProc("PostMessageW")
	postQuit          = user32.NewProc("PostQuitMessage")
	setTimer          = user32.NewProc("SetTimer")
	systemMetrics     = user32.NewProc("GetSystemMetrics")
	threadDPI         = user32.NewProc("SetThreadDpiAwarenessContext")
	monitorAt         = user32.NewProc("MonitorFromRect")
	monitorInfo       = user32.NewProc("GetMonitorInfoW")
	moduleHandle      = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

func localInputTick() uint64 {
	var tick uint64
	if ok, _, _ := queryInputTick.Call(uintptr(unsafe.Pointer(&tick))); ok == 0 {
		return 0
	}
	return tick
}

type nativeMouse struct {
	x, y              int32
	data, flags, time uint32
	extra             uintptr
}

type nativeKey struct {
	vk, scan    uint16
	flags, time uint32
	extra       uintptr
}

// 与 Win32 INPUT 的 union 使用相同的大小和对齐方式。
type nativeInput struct {
	kind  uint32
	value nativeMouse
}

type windowsInput struct {
	window    uintptr
	done      <-chan struct{}
	cancelled <-chan struct{}
	display   captureDisplay
	probe     string
	taps      [3]tapPress
	screen    *privacyControl
}

func (w *windowsInput) privacyScreen() *privacyControl { return w.screen }

// A touch tap arrives as adjacent down/up packets. Apps sampling button
// state once per display refresh can miss the entire press. Keep only
// stationary taps down for just over a 60 Hz frame, never delaying down,
// dragging, or an unconditional release during suspend/disconnect.
type tapPress struct {
	at    inputPoint
	start time.Time
}

func (p tapPress) remaining(at *inputPoint, now time.Time) time.Duration {
	if at == nil || p.start.IsZero() || *at != p.at {
		return 0
	}
	return max(0, 20*time.Millisecond-now.Sub(p.start))
}

func openDesktopInput(ctx context.Context, stop context.CancelFunc) (inputDevice, error) {
	return openLocalInput(ctx, stop, false)
}

func openLocalInput(ctx context.Context, stop context.CancelFunc, attended bool) (inputDevice, error) {
	if windows.GetCurrentProcessToken().IsElevated() != attended {
		return nil, errors.New("start Romate without administrator elevation for remote input")
	}

	type opened struct {
		window uintptr
		err    error
	}
	ready := make(chan opened, 1)
	done := make(chan struct{})
	screen := newPrivacyControl(!attended && privacyAvailable())
	go func() {
		defer close(done)
		// This window owns an OS message queue. Retire the thread with the window.
		runtime.LockOSThread()
		if !defaultInputDesktop() {
			ready <- opened{err: errors.New("the normal interactive Windows desktop is unavailable")}
			return
		}
		window, err := showInputStatus(attended)
		ready <- opened{window, err}
		if err != nil {
			return
		}
		defer stop()
		runInputStatus(ctx, window, screen, attended)
	}()
	result := <-ready
	if result.err != nil {
		return nil, result.err
	}
	device := &windowsInput{window: result.window, done: done, cancelled: ctx.Done(), screen: screen}
	if attended {
		// No process launches, focus probes or privacy screen in the helper.
		return device, nil
	}
	if executable, err := os.Executable(); err == nil {
		probe := filepath.Join(filepath.Dir(executable), "Romate.exe")
		if file, err := os.Stat(probe); err == nil && file.Mode().IsRegular() {
			device.probe = probe
		}
	}
	return device, nil
}

func (d *windowsInput) editableFocusProbe() func(context.Context) bool {
	if d.probe == "" {
		return nil
	}
	return func(ctx context.Context) bool {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if !defaultInputDesktop() {
			return false
		}
		// 隔离 UI Automation provider 的阻塞。查询子进程不启动桌面程序，也不读取文本。
		command := exec.CommandContext(ctx, d.probe, "--probe-editable-focus")
		command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return command.Run() == nil && defaultInputDesktop()
	}
}

func defaultInputDesktop() bool {
	currentStation, _, _ := station.Call()
	current, _, _ := threadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	active, _, _ := openInputDesktop.Call(0, 0, 0x0001) // DESKTOP_READOBJECTS
	if active == 0 {
		return false
	}
	defer closeDesktop.Call(active)
	return strings.EqualFold(objectName(currentStation), "WinSta0") &&
		strings.EqualFold(objectName(current), "Default") && strings.EqualFold(objectName(active), "Default")
}

func physicalCursor() (int32, int32, uintptr, bool) {
	defer enterMonitorPixelContext()()
	if !defaultInputDesktop() {
		return 0, 0, 0, false
	}
	var details struct {
		size, flags uint32
		handle      uintptr
		x, y        int32
	}
	details.size = uint32(unsafe.Sizeof(details))
	if ok, _, _ := getCursorInfo.Call(uintptr(unsafe.Pointer(&details))); ok == 0 || details.flags&3 != 1 {
		return 0, 0, 0, false
	}
	var point struct{ x, y int32 }
	ok, _, _ := getPhysicalCursor.Call(uintptr(unsafe.Pointer(&point)))
	return point.x, point.y, details.handle, ok != 0
}

func objectName(handle uintptr) string {
	if handle == 0 {
		return ""
	}
	var name [64]uint16
	ok, _, _ := userObjectName.Call(handle, 2, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), 0)
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(name[:])
}

func sendDesktop(events []nativeInput) (int, error) {
	// Absolute virtual-desktop coordinates are interpreted in the caller's
	// DPI context. Use the same physical layout here as in displayPoint and
	// physicalCursor, even if Go resumed on another OS thread in between.
	defer enterMonitorPixelContext()()
	if !defaultInputDesktop() {
		return 0, errors.New("the interactive Windows desktop changed")
	}
	count, _, callErr := sendInput.Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])),
		unsafe.Sizeof(events[0]))
	runtime.KeepAlive(events)
	// UIPI and other OS policies can refuse the complete batch. Never
	// change privileges or target, or replay a rejected action. A desktop
	// transition or any partial send still requires full cleanup.
	if count == 0 && len(events) != 0 && defaultInputDesktop() {
		return 0, errInputRefused
	}
	if int(count) != len(events) {
		return int(count), fmt.Errorf("SendInput inserted %d of %d events (%v)", count, len(events), callErr)
	}
	return int(count), nil
}

func isDown(vk byte) bool {
	state, _, _ := asyncKeyState.Call(uintptr(vk))
	return state&0x8000 != 0
}

func keyboard(vk, scan uint16, flags uint32) nativeInput {
	record := nativeInput{kind: 1}
	*(*nativeKey)(unsafe.Pointer(&record.value)) = nativeKey{vk: vk, scan: scan, flags: flags}
	return record
}

func (w *windowsInput) key(code byte, down bool) (bool, error) {
	if down && isDown(code) {
		return false, nil // 用户本地保持的按键不由远程会话释放。
	}
	var flags uint32
	switch code {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2d, 0x2e, 0x5b, 0xa3, 0xa5:
		flags = keyExtended
	}
	if !down {
		flags |= keyUp
	}
	count, err := sendDesktop([]nativeInput{keyboard(uint16(code), 0, flags)})
	return count == 1, err
}

func (w *windowsInput) shortcut(code byte) (int, error) {
	if code != 'D' && code != 0x09 {
		return 0, errInputPacket
	}
	// Do not combine with or release a key held by the local user.
	for _, key := range [...]byte{code, 0x5b, 0x5c, 0x10, 0x11, 0x12} {
		if isDown(key) {
			return 0, nil
		}
	}
	return sendDesktop([]nativeInput{
		keyboard(0x5b, 0, keyExtended), keyboard(uint16(code), 0, 0),
		keyboard(uint16(code), 0, keyUp), keyboard(0x5b, 0, keyExtended|keyUp),
	})
}

func (w *windowsInput) button(button byte, down bool, at *inputPoint) (bool, error) {
	if !down {
		if wait := w.taps[button].remaining(at, time.Now()); wait > 0 {
			select {
			case <-time.After(wait):
			case <-w.cancelled:
				at = nil
			case <-w.done:
				at = nil
			}
		}
		w.taps[button] = tapPress{}
	}
	// SendInput serializes one batch. A local move cannot split positioning
	// from the press/release on a small target such as a title-bar button.
	var events []nativeInput
	if at != nil {
		point, err := w.mousePoint(at.x, at.y)
		if err != nil {
			return false, err
		}
		events = append(events, nativeInput{value: point})
	}
	// 左、中、右下行标志在 Win32 分别为 0x0002、0x0020、0x0008。
	flag := [...]uint32{0x0002, 0x0020, 0x0008}[button]
	if down && isDown([...]byte{1, 4, 2}[button]) {
		if button != 0 {
			return false, nil
		}
		// The session does not own a down here: updateHeld already filters repeats.
		// Windows ignores a second left-down until the previous press has ended.
		events = append(events, nativeInput{value: nativeMouse{flags: flag << 1}})
	}
	if !down {
		flag <<= 1
	}
	events = append(events, nativeInput{value: nativeMouse{flags: flag}})
	count, err := sendDesktop(events)
	if down && at != nil && count == len(events) {
		w.taps[button] = tapPress{*at, time.Now()}
	}
	return count == len(events), err
}

func (w *windowsInput) mousePoint(x, y uint16) (nativeMouse, error) {
	if w.display.name != "" {
		return displayPoint(w.display, x, y)
	}
	return nativeMouse{x: int32(x), y: int32(y), flags: mouseMove | mouseAbsolute}, nil
}

func (w *windowsInput) setDisplay(display captureDisplay) { w.display = display }

type winRect struct{ left, top, right, bottom int32 }

func (w *windowsInput) move(x, y uint16) error {
	w.taps = [3]tapPress{}
	point, err := w.mousePoint(x, y)
	if err != nil {
		return err
	}
	_, err = sendDesktop([]nativeInput{{value: point}})
	return err
}

// Both input targets and cursor feedback use the captured display's physical pixels.
func enterMonitorPixelContext() func() {
	runtime.LockOSThread()
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is the signed pseudo-handle -4.
	if threadDPI.Find() == nil {
		if previous, _, _ := threadDPI.Call(^uintptr(3)); previous != 0 {
			return func() {
				threadDPI.Call(previous)
				runtime.UnlockOSThread()
			}
		}
	}
	return runtime.UnlockOSThread
}

func displayPoint(display captureDisplay, x, y uint16) (nativeMouse, error) {
	defer enterMonitorPixelContext()()
	bounds := display.bounds
	target := winRect{bounds.left, bounds.top, bounds.left + bounds.width, bounds.top + bounds.height}
	monitor, _, _ := monitorAt.Call(uintptr(unsafe.Pointer(&target)), 0)
	var info struct {
		size       uint32
		rect, work winRect
		flags      uint32
		name       [32]uint16
	}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := monitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	if ok == 0 || info.rect != target || windows.UTF16ToString(info.name[:]) != `\\.\`+display.name {
		return nativeMouse{}, errors.New("the captured monitor layout changed")
	}
	xOrigin, _, _ := systemMetrics.Call(76) // SM_XVIRTUALSCREEN
	yOrigin, _, _ := systemMetrics.Call(77) // SM_YVIRTUALSCREEN
	width, _, _ := systemMetrics.Call(78)   // SM_CXVIRTUALSCREEN
	height, _, _ := systemMetrics.Call(79)  // SM_CYVIRTUALSCREEN
	left, top, spanX, spanY := int32(xOrigin), int32(yOrigin), int32(width), int32(height)
	if spanX <= 0 || spanY <= 0 || target.left < left || target.top < top ||
		target.right > left+spanX || target.bottom > top+spanY {
		return nativeMouse{}, errors.New("the captured monitor is outside the active virtual desktop")
	}
	return nativeMouse{
		x:     desktopAxis(x, bounds.left, bounds.width, left, spanX),
		y:     desktopAxis(y, bounds.top, bounds.height, top, spanY),
		flags: mouseMove | mouseAbsolute | mouseVirtual,
	}, nil
}

func (w *windowsInput) wheel(steps int8) error {
	_, err := sendDesktop([]nativeInput{{value: nativeMouse{
		data: uint32(int32(steps) * 120), flags: 0x0800,
	}}})
	return err
}

func (w *windowsInput) text(text string) error {
	units := utf16.Encode([]rune(text))
	events := make([]nativeInput, 0, len(units)*2)
	for _, unit := range units {
		events = append(events, keyboard(0, unit, keyUnicode), keyboard(0, unit, keyUnicode|keyUp))
	}
	count, err := sendDesktop(events)
	if count%2 == 1 {
		_, releaseErr := sendDesktop(events[count : count+1])
		return errors.Join(err, releaseErr)
	}
	return err
}

func (w *windowsInput) close() {
	postMessage.Call(w.window, wmClose, 0, 0)
	<-w.done
}

type inputWindowClass struct {
	size, style                                               uint32
	proc                                                      uintptr
	classExtra, windowExtra                                   int32
	instance, icon, cursor, background, menu, name, smallIcon uintptr
}

type inputWindowMessage struct {
	hwnd           uintptr
	message        uint32
	wparam, lparam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

var inputWindowProc = windows.NewCallback(func(window, message, wparam, lparam uintptr) uintptr {
	switch message {
	case 0x111: // WM_COMMAND, only the two local safety actions
		if lparam != 0 && wparam == privacyExitButton {
			postMessage.Call(window, wmPrivacyExit, 0, 0)
		} else if lparam != 0 && wparam == privacyStopButton {
			postMessage.Call(window, wmClose, 0, 0)
		}
		return 0
	case wmDestroy:
		postQuit.Call(0)
		return 0
	case wmTimer:
		if !defaultInputDesktop() {
			destroyWindow.Call(window)
		}
		return 0
	default:
		result, _, _ := defaultWindowProc.Call(window, message, wparam, lparam)
		return result
	}
})

func showInputStatus(attended bool) (uintptr, error) {
	name, _ := windows.UTF16PtrFromString("RomateActiveControl")
	label := "Romate: Remote control active - close to stop"
	if attended {
		label = "Romate · 管理员窗口协助中 · 关闭即断开"
	}
	title, _ := windows.UTF16PtrFromString(label)
	instance, _, _ := moduleHandle.Call(0)
	class := inputWindowClass{
		size: uint32(unsafe.Sizeof(inputWindowClass{})), proc: inputWindowProc,
		instance: instance, name: uintptr(unsafe.Pointer(name)), background: 6,
	}
	atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return 0, fmt.Errorf("register control status window: %w", err)
	}
	const width = 390
	screenWidth, _, _ := systemMetrics.Call(0)
	// Leave the top-right caption buttons of maximized apps unobstructed,
	// including at high DPI. The status window stays visible and draggable.
	x := max((int(screenWidth)-width)/2, 0)
	// 始终显示控制状态，创建状态窗口时保留用户应用的前台焦点。
	hwnd, _, err := createWindow.Call(0x08000088, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)),
		0x90c80000, uintptr(x), 24, width, 48, 0, 0, instance, 0)
	runtime.KeepAlive(name)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		return 0, fmt.Errorf("show control status window: %w", err)
	}
	// Windows 11 可用时使用系统磨砂材质，旧版本保留标准的可关闭标题栏。
	backdrop := windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	if backdrop.Find() == nil {
		for _, attribute := range []struct {
			id    uintptr
			value int32
		}{{20, 0}, {33, 2}, {38, 3}} {
			backdrop.Call(hwnd, attribute.id, uintptr(unsafe.Pointer(&attribute.value)), 4)
		}
	}
	if timer, _, err := setTimer.Call(hwnd, 1, 250, 0); timer == 0 {
		destroyWindow.Call(hwnd)
		return 0, fmt.Errorf("start input desktop monitor: %w", err)
	}
	return hwnd, nil
}

func runInputStatus(ctx context.Context, window uintptr, control *privacyControl, attended bool) {
	defer destroyWindow.Call(window)
	screen := privacyLayer{status: window, control: control}
	defer screen.close()
	var message inputWindowMessage
	for ctx.Err() == nil {
		result, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(result) <= 0 {
			return
		}
		if message.hwnd == window {
			switch message.message {
			case wmTimer:
				if attended {
					visible, _, _ := privacyVisible.Call(window)
					iconic, _, _ := privacyMinimized.Call(window)
					if visible == 0 || iconic != 0 {
						return
					}
				}
				screen.tick()
			case wmPrivacyExit, 0x312: // WM_HOTKEY
				if message.message == wmPrivacyExit || message.wparam == privacyHotkey {
					screen.localExit()
				}
			}
		}
		dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
}
