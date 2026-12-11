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
	window  uintptr
	done    <-chan struct{}
	display captureDisplay
	probe   string
}

func openDesktopInput(ctx context.Context, stop context.CancelFunc) (inputDevice, error) {
	if windows.GetCurrentProcessToken().IsElevated() {
		return nil, errors.New("start Romate without administrator elevation for remote input")
	}

	type opened struct {
		window uintptr
		err    error
	}
	ready := make(chan opened, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		// This window owns an OS message queue. Retire the thread with the window.
		runtime.LockOSThread()
		if !defaultInputDesktop() {
			ready <- opened{err: errors.New("the normal interactive Windows desktop is unavailable")}
			return
		}
		window, err := showInputStatus()
		ready <- opened{window, err}
		if err != nil {
			return
		}
		defer stop()
		runInputStatus(ctx, window)
	}()
	result := <-ready
	if result.err != nil {
		return nil, result.err
	}
	device := &windowsInput{window: result.window, done: done}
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
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !defaultInputDesktop() {
		return 0, errors.New("the interactive Windows desktop changed")
	}
	count, _, callErr := sendInput.Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])),
		unsafe.Sizeof(events[0]))
	runtime.KeepAlive(events)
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
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2d, 0x2e, 0xa3, 0xa5:
		flags = keyExtended
	}
	if !down {
		flags |= keyUp
	}
	count, err := sendDesktop([]nativeInput{keyboard(uint16(code), 0, flags)})
	return count == 1, err
}

func (w *windowsInput) button(button byte, down bool) (bool, error) {
	// 左、中、右下行标志在 Win32 分别为 0x0002、0x0020、0x0008。
	flag := [...]uint32{0x0002, 0x0020, 0x0008}[button]
	if down && isDown([...]byte{1, 4, 2}[button]) {
		if button != 0 {
			return false, nil
		}
		// The session does not own a down here: updateHeld already filters repeats.
		// Windows ignores a second left-down until the previous press has ended.
		events := []nativeInput{{value: nativeMouse{flags: flag << 1}}, {value: nativeMouse{flags: flag}}}
		count, err := sendDesktop(events)
		return count == len(events), err
	}
	if !down {
		flag <<= 1
	}
	count, err := sendDesktop([]nativeInput{{value: nativeMouse{flags: flag}}})
	return count == 1, err
}

func (w *windowsInput) move(x, y uint16) error {
	if w.display.name != "" {
		return w.moveOnDisplay(x, y)
	}
	_, err := sendDesktop([]nativeInput{{value: nativeMouse{
		x: int32(x), y: int32(y), flags: mouseMove | mouseAbsolute,
	}}})
	return err
}

func (w *windowsInput) setDisplay(display captureDisplay) { w.display = display }

type winRect struct{ left, top, right, bottom int32 }

func (w *windowsInput) moveOnDisplay(x, y uint16) error {
	point, err := displayPoint(w.display, x, y)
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

func showInputStatus() (uintptr, error) {
	name, _ := windows.UTF16PtrFromString("RomateActiveControl")
	title, _ := windows.UTF16PtrFromString("Romate: Remote control active - close to stop")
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
	x := max(int(screenWidth)-width-14, 0)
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

func runInputStatus(ctx context.Context, window uintptr) {
	defer destroyWindow.Call(window)
	var message inputWindowMessage
	for ctx.Err() == nil {
		result, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(result) <= 0 {
			return
		}
		dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
}
