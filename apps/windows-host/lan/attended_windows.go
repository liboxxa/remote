package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// No network listener is elevated. The ordinary host creates a single
// local instance before asking Windows to start the input-only process.
func assistanceName(nonce string) (*uint16, error) {
	if len(nonce) != 32 {
		return nil, errAssistance
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return nil, errAssistance
	}
	return windows.UTF16PtrFromString("\\\\.\\pipe\\Romate-Attended-" + nonce)
}

func newAssistancePipe(nonce string) (windows.Handle, error) {
	name, err := assistanceName(nonce)
	if err != nil {
		return 0, err
	}
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return 0, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + owner.User.Sid.String() + ")")
	if err != nil {
		return 0, err
	}
	attrs := windows.SecurityAttributes{SecurityDescriptor: sd}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	return windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 1024, 1024, 0, &attrs)
}

func joinAssistancePipe(nonce string) (windows.Handle, error) {
	name, err := assistanceName(nonce)
	if err != nil {
		return 0, err
	}
	// Never let the ordinary server impersonate the elevated client.
	return windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
}

func acceptAssistance(ctx context.Context, h, child windows.Handle) error {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	op := &windows.Overlapped{HEvent: event}
	err = windows.ConnectNamedPipe(h, op)
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	var received uint32
	for ctx.Err() == nil {
		result, err := windows.WaitForMultipleObjects([]windows.Handle{event, child}, false, 100)
		if err != nil {
			break
		}
		if result == windows.WAIT_OBJECT_0 {
			return windows.GetOverlappedResult(h, op, &received, true)
		}
		if result != uint32(windows.WAIT_TIMEOUT) {
			break
		}
	}
	windows.CancelIoEx(h, op)
	windows.GetOverlappedResult(h, op, &received, true)
	return errAssistance
}

type shellRequest struct {
	size, mask                     uint32
	owner                          windows.HWND
	verb, file, parameters, folder *uint16
	show                           int32
	instance                       windows.Handle
	items                          uintptr
	class                          *uint16
	key                            windows.Handle
	hotkey                         uint32
	icon, process                  windows.Handle
}

func launchAttended(nonce string) (windows.Handle, error) {
	if _, err := assistanceName(nonce); err != nil {
		return 0, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	file, err := windows.UTF16PtrFromString(self)
	if err != nil {
		return 0, err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	params, _ := windows.UTF16PtrFromString(fmt.Sprintf("--attended-input %d %s", os.Getpid(), nonce))
	// SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC. Show Windows' own
	// elevation prompt. No credentials or consent decisions are supplied.
	info := shellRequest{mask: 0x40 | 0x100, verb: verb, file: file, parameters: params, show: 1}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(info)
	if ok == 0 || info.process == 0 {
		return 0, errAssistance
	}
	return info.process, nil
}

func assistanceClient(h, child windows.Handle) bool {
	expected, err := windows.GetProcessId(child)
	var peer uint32
	if err != nil || expected == 0 || windows.GetNamedPipeClientProcessId(h, &peer) != nil || peer != expected {
		return false
	}
	status, err := windows.WaitForSingleObject(child, 0)
	return err == nil && status == uint32(windows.WAIT_TIMEOUT)
}

// The elevated side also authenticates the server. A different account
// entered in a credential prompt must not control this account's desktop.
func assistanceOwner(h windows.Handle, expected uint32) (windows.Handle, error) {
	var pid, session, current uint32
	if expected == 0 || windows.GetNamedPipeServerProcessId(h, &pid) != nil || pid != expected ||
		windows.ProcessIdToSessionId(pid, &session) != nil || windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &current) != nil ||
		current == 0 || current != session {
		return 0, errAssistance
	}
	owner, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return 0, errAssistance
	}
	keep := false
	defer func() {
		if !keep {
			windows.CloseHandle(owner)
		}
	}()
	var buf [32768]uint16
	size := uint32(len(buf))
	path, err := os.Executable()
	if err != nil || windows.QueryFullProcessImageName(owner, 0, &buf[0], &size) != nil ||
		!strings.EqualFold(windows.UTF16ToString(buf[:size]), path) {
		return 0, errAssistance
	}
	var token windows.Token
	if windows.OpenProcessToken(owner, windows.TOKEN_QUERY, &token) != nil {
		return 0, errAssistance
	}
	defer token.Close()
	a, err := token.GetTokenUser()
	if err != nil || token.IsElevated() {
		return 0, errAssistance
	}
	b, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !a.User.Sid.Equals(b.User.Sid) {
		return 0, errAssistance
	}
	keep = true
	return owner, nil
}

func prepareAttendedInput(request, lifetime context.Context, stop context.CancelFunc, code string) (inputDevice, error) {
	if !validAssistanceCode(code) || request.Err() != nil || lifetime.Err() != nil ||
		windows.GetCurrentProcessToken().IsElevated() || !defaultInputDesktop() {
		return nil, errAssistance
	}
	// Only a split token can authorize as the same interactive Windows user.
	var kind, size uint32
	if windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevationType,
		(*byte)(unsafe.Pointer(&kind)), 4, &size) != nil || size != 4 || kind != 3 {
		return nil, errAssistance
	}
	ctx, cancel := context.WithTimeout(request, 50*time.Second)
	defer cancel()
	finish := context.AfterFunc(lifetime, cancel)
	defer finish()
	var random [16]byte
	rand.Read(random[:])
	nonce := hex.EncodeToString(random[:])
	h, err := newAssistancePipe(nonce)
	if err != nil {
		return nil, errAssistance
	}
	defer func() {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}()
	launched := make(chan windows.Handle)
	go func() {
		child, _ := launchAttended(nonce)
		select {
		case launched <- child:
		case <-ctx.Done():
			if child != 0 {
				windows.CloseHandle(child)
			}
		}
	}()
	var child windows.Handle
	select {
	case <-ctx.Done():
		return nil, errAssistance
	case child = <-launched:
	}
	if child == 0 {
		return nil, errAssistance
	}
	defer windows.CloseHandle(child)
	if acceptAssistance(ctx, h, child) != nil || !assistanceClient(h, child) {
		return nil, errAssistance
	}
	pipe := os.NewFile(uintptr(h), "Romate attended input")
	h = 0
	deadline, _ := ctx.Deadline()
	abort := context.AfterFunc(ctx, func() { pipe.Close() })
	defer abort()
	if pipe.SetDeadline(deadline) != nil {
		pipe.Close()
		return nil, errAssistance
	}
	var ready [1]byte
	if n, err := pipe.Write([]byte(code)); n != 8 || err != nil {
		pipe.Close()
		return nil, errAssistance
	}
	if _, err := io.ReadFull(pipe, ready[:]); err != nil || ready[0] != assistReady || !abort() ||
		ctx.Err() != nil || lifetime.Err() != nil || !defaultInputDesktop() {
		pipe.Close()
		return nil, errAssistance
	}
	return connectAttended(pipe, stop), nil
}

var peekAssistance = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// The original GUI process may still be running after a request is
// cancelled. No input is valid while local confirmation is pending.
func pendingAssistance(h windows.Handle) bool {
	var waiting uint32
	ok, _, _ := peekAssistance.Call(uintptr(h), 0, 0, 0, uintptr(unsafe.Pointer(&waiting)), 0)
	return ok != 0 && waiting == 0
}

// Even after Windows grants elevation, a local user must explicitly
// confirm the code in this higher-integrity window. Default is Cancel.
func confirmAttended(owner, h windows.Handle, code string) bool {
	if !validAssistanceCode(code) || !defaultInputDesktop() || !pendingAssistance(h) {
		return false
	}
	reply := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		message, _ := windows.UTF16PtrFromString("核对码  " + code + "\n\n仅在你已核对两端代码且信任对方时允许。对方将能通过键鼠操作本机管理员窗口并更改系统设置。\n\n权限仅本次有效。关闭顶部状态窗口即可断开。不能远程操作 Windows 授权提示或锁屏。")
		caption, _ := windows.UTF16PtrFromString("Romate · 确认本次管理员窗口协助")
		result, err := windows.MessageBox(0, message, caption, windows.MB_OKCANCEL|windows.MB_ICONWARNING|
			windows.MB_DEFBUTTON2|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
		reply <- err == nil && result == 1
	}()
	for deadline := time.Now().Add(35 * time.Second); time.Now().Before(deadline); {
		status, err := windows.WaitForSingleObject(owner, 100)
		if err != nil || status != uint32(windows.WAIT_TIMEOUT) || !defaultInputDesktop() || !pendingAssistance(h) {
			return false
		}
		select {
		case accepted := <-reply:
			return accepted
		default:
		}
	}
	return false
}

func runAttendedInput(args []string) error {
	if len(args) != 2 || !windows.GetCurrentProcessToken().IsElevated() {
		return errAssistance
	}
	pid, err := strconv.ParseUint(args[0], 10, 32)
	if err != nil || pid == 0 {
		return errAssistance
	}
	h, err := joinAssistancePipe(args[1])
	if err != nil {
		return errAssistance
	}
	owner, err := assistanceOwner(h, uint32(pid))
	if err != nil {
		windows.CloseHandle(h)
		return errAssistance
	}
	defer windows.CloseHandle(owner)
	pipe := os.NewFile(uintptr(h), "Romate attended input")
	defer pipe.Close()
	var code [8]byte
	if pipe.SetDeadline(time.Now().Add(5*time.Second)) != nil {
		return errAssistance
	}
	if _, err := io.ReadFull(pipe, code[:]); err != nil || !confirmAttended(owner, h, string(code[:])) {
		return errAssistance
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	device, err := openLocalInput(ctx, stop, true)
	if err != nil {
		return errAssistance
	}
	abort := context.AfterFunc(ctx, func() { pipe.Close() })
	defer abort()
	if pipe.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		device.close()
		return errAssistance
	}
	if n, err := pipe.Write([]byte{assistReady}); n != 1 || err != nil {
		device.close()
		return errAssistance
	}
	return serveAttended(ctx, pipe, device)
}
