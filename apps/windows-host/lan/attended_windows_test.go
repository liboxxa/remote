package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func testPipeName() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func TestAssistanceWindowsPipe(t *testing.T) {
	for _, early := range []bool{true, false} {
		nonce := testPipeName()
		h, err := newAssistancePipe(nonce)
		if err != nil {
			t.Fatal(err)
		}
		if other, err := newAssistancePipe(nonce); err == nil {
			windows.CloseHandle(other)
			t.Fatal("second server acquired an existing name")
		}
		self, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, windows.GetCurrentProcessId())
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(self)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		connected := make(chan error, 1)
		if !early {
			go func() { connected <- acceptAssistance(ctx, h, self) }()
			time.Sleep(20 * time.Millisecond)
		}
		client, err := joinAssistancePipe(nonce)
		if err != nil {
			t.Fatal(err)
		}
		if early {
			connected <- acceptAssistance(ctx, h, self)
		}
		if err := <-connected; err != nil {
			t.Fatal(err)
		}
		if !assistanceClient(h, self) {
			t.Fatal("could not identify the pipe client")
		}
		if owner, err := assistanceOwner(client, windows.GetCurrentProcessId()+1); err == nil {
			windows.CloseHandle(owner)
			t.Fatal("wrong server PID")
		}
		if !windows.GetCurrentProcessToken().IsElevated() {
			session := uint32(0)
			windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
			if session != 0 {
				owner, err := assistanceOwner(client, windows.GetCurrentProcessId())
				if err != nil {
					t.Fatal("could not authenticate the ordinary user", err)
				}
				windows.CloseHandle(owner)
			}
		}
		checkAttendedPipe(t, os.NewFile(uintptr(h), "ordinary"), os.NewFile(uintptr(client), "inert"))
	}
}

func TestAssistancePendingEndsWithRequest(t *testing.T) {
	for _, early := range []bool{false, true} {
		nonce := testPipeName()
		server, err := newAssistancePipe(nonce)
		if err != nil {
			t.Fatal(err)
		}
		host := os.NewFile(uintptr(server), "ordinary")
		defer host.Close()
		client, err := joinAssistancePipe(nonce)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(client)
		if !pendingAssistance(client) {
			t.Fatal("new request unavailable")
		}
		if early {
			if _, err := host.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
		} else {
			host.Close()
		}
		if pendingAssistance(client) {
			t.Fatal("local confirmation survived cancellation or early input")
		}
	}
}

func TestAssistanceWindowsCancellation(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(shellRequest{}) != 112 {
		t.Fatal("bad SHELLEXECUTEINFO layout")
	}
	if _, err := assistanceName("anything-else"); err == nil {
		t.Fatal("invalid name")
	}
	if err := runAttendedInput(nil); !errors.Is(err, errAssistance) {
		t.Fatal("unsupported arguments")
	}
	h, err := newAssistancePipe(testPipeName())
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := acceptAssistance(ctx, h, 0); err == nil {
		t.Fatal("connected after cancellation")
	}
	if d, err := prepareAttendedInput(ctx, ctx, cancel, "deadbeef"); d != nil || err == nil {
		t.Fatal("attempted a canceled grant")
	}
}

// Two ordinary test processes exercise Windows' real peer PID checks,
// deadlines and release ledger. No elevation, consent UI or OS input.
func TestAssistanceSeparateOrdinaryProcess(t *testing.T) {
	var session uint32
	if windows.GetCurrentProcessToken().IsElevated() ||
		windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session == 0 {
		t.Skip("requires a non-elevated interactive test process")
	}
	const env = "REMOTE_TEST_INERT_PIPE"
	if nonce := os.Getenv(env); nonce != "" {
		h, err := joinAssistancePipe(nonce)
		if err != nil {
			t.Fatal(err)
		}
		pipe := os.NewFile(uintptr(h), "inert test client")
		defer pipe.Close()
		owner, err := assistanceOwner(h, uint32(os.Getppid()))
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(owner)
		if err := pipe.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var token [8]byte
		if _, err := io.ReadFull(pipe, token[:]); err != nil || string(token[:]) != "deadbeef" || !pendingAssistance(h) {
			t.Fatal("unexpected fixture handshake", err)
		}
		if n, err := pipe.Write([]byte{assistReady}); n != 1 || err != nil {
			t.Fatal("fixture reply failed", err)
		}
		target := new(attendedTarget)
		if err := serveAttended(context.Background(), pipe, target); err == nil {
			t.Fatal("fixture did not observe the pipe closing")
		}
		if !slices.Equal(target.seen, []string{"key 65 true", "key 65 false", "close"}) {
			t.Fatal("unreleased simulated key", target.seen)
		}
		return
	}
	nonce := testPipeName()
	h, err := newAssistancePipe(nonce)
	if err != nil {
		t.Fatal(err)
	}
	pipe := os.NewFile(uintptr(h), "inert test server")
	defer pipe.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestAssistanceSeparateOrdinaryProcess$")
	cmd.Env = append(os.Environ(), env+"="+nonce)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	child, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(child)
	if err := acceptAssistance(ctx, h, child); err != nil || !assistanceClient(h, child) || assistanceClient(h, windows.CurrentProcess()) {
		t.Fatal("failed to distinguish fixture peers", err)
	}
	if err := pipe.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := pipe.Write([]byte("deadbeef")); err != nil {
		t.Fatal(err)
	}
	var reply [1]byte
	if _, err := io.ReadFull(pipe, reply[:]); err != nil || reply[0] != assistReady {
		t.Fatal("missing fixture reply", err)
	}
	parent, stop := context.WithCancel(ctx)
	defer stop()
	device := connectAttended(pipe, stop)
	if ok, err := device.key('A', true); !ok || err != nil {
		t.Fatal("mock key failed", err)
	}
	device.close()
	if err := cmd.Wait(); err != nil || parent.Err() == nil {
		t.Fatal("child cleanup failed", err)
	}
}
