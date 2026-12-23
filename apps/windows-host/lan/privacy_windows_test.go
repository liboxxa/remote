package main

import (
	"context"
	"os"
	"testing"
	"time"
	"unsafe"
)

func TestPrivacyLocalExitTakesPrecedence(t *testing.T) {
	for _, state := range []string{"local", "unavailable"} {
		p := newPrivacyControl(true)
		p.state.Store(state)
		screen := privacyLayer{control: p}
		for _, requested := range []bool{true, false, true} {
			p.request(requested)
			screen.tick()
			if p.status() != state || len(screen.panes) != 0 {
				t.Fatalf("privacy %v overrode %q", requested, state)
			}
		}
	}
}

// Supervised interactive test only. Use the real status window and its own
// buttons, never send desktop input. Context cancellation tears down the
// windows even when an assertion fails.
func TestWindowsPrivacyScreen(t *testing.T) {
	if os.Getenv("ROMATE_TEST_PRIVACY") != "1" {
		t.Skip("set ROMATE_TEST_PRIVACY=1 on an idle supervised desktop")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	d, err := openDesktopInput(ctx, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	w := d.(*windowsInput)
	screen := w.screen
	check := func(expected string) {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal("screen control cancelled")
		case <-time.After(1200 * time.Millisecond):
			t.Fatalf("no confirmation for %s", expected)
		case <-screen.changed:
			if screen.status() != expected {
				t.Fatalf("expected %s, got %s", expected, screen.status())
			}
			t.Logf("Windows confirmed privacy state %s", expected)
		}
	}
	screen.request(true)
	check("on")
	verifyPrivacyActions(t, w.window)
	screen.request(false)
	check("off")
	screen.request(true)
	check("on")
	button, _, _ := user32.NewProc("GetDlgItem").Call(w.window, privacyExitButton)
	if button == 0 {
		t.Fatal("missing local exit button")
	}
	postMessage.Call(button, 0xf5, 0, 0) // BM_CLICK
	check("local")
	screen.request(true)
	check("local")
}

func verifyPrivacyActions(t *testing.T, window uintptr) {
	t.Helper()
	defer enterMonitorPixelContext()()
	for _, id := range []uintptr{privacyExitButton, privacyStopButton} {
		hwnd, _, _ := user32.NewProc("GetDlgItem").Call(window, id)
		var r winRect
		if ok, _, _ := privacyWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); hwnd == 0 || ok == 0 {
			t.Fatalf("missing local safety action %d", id)
		}
		center := uintptr(uint32((r.left+r.right)/2)) | uintptr(uint32((r.top+r.bottom)/2))<<32
		if hit, _, _ := user32.NewProc("WindowFromPoint").Call(center); hit != hwnd {
			t.Fatalf("privacy action %d obstructed at %v", id, r)
		}
	}
}

func TestWindowsPrivacyStop(t *testing.T) {
	if os.Getenv("ROMATE_TEST_PRIVACY") != "1" {
		t.Skip("set ROMATE_TEST_PRIVACY=1 on an idle supervised desktop")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	d, err := openDesktopInput(ctx, cancel)
	if err != nil {
		t.Fatal(err)
	}
	w := d.(*windowsInput)
	w.screen.request(true)
	select {
	case <-time.After(1200 * time.Millisecond):
		t.Fatal("no privacy response")
	case <-w.screen.changed:
		if w.screen.status() != "on" {
			t.Fatal("privacy did not start")
		}
	}
	verifyPrivacyActions(t, w.window)
	button, _, _ := user32.NewProc("GetDlgItem").Call(w.window, privacyStopButton)
	postMessage.Call(button, 0xf5, 0, 0)
	select {
	case <-time.After(time.Second):
		t.Fatal("local disconnect did not close the privacy desktop")
	case <-w.done:
		if ctx.Err() != context.Canceled {
			t.Fatal("local disconnect did not stop the session")
		}
	}
}
