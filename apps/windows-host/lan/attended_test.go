package main

import (
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

func TestAttendedApprovalIsExplicitAndBoundToOneRequest(t *testing.T) {
	for _, tc := range []struct {
		command                         string
		allowInput, gui, allowed, admin bool
	}{
		{"control-admin deadbeef", true, true, true, true},
		{"control-admin-audio-clipboard-files deadbeef", true, true, true, true},
		{"control-admin deadbeef", false, true, false, false},
		{"control-admin deadbeef", true, false, false, false},
		{"allow-admin deadbeef", true, true, false, false},
		{"control-admin 11111111", true, true, false, false},
		{"control-admin-admin deadbeef", true, true, false, false},
		{"control deadbeef", true, true, true, false},
		{"allow deadbeef", true, true, true, false},
	} {
		ch := make(chan string, 1)
		ch <- tc.command
		var report hostEvents
		var out []hostEvent
		if tc.gui {
			report = func(e hostEvent) { out = append(out, e) }
		}
		s := sessionSources{audio: func(context.Context, func(media.Sample) error) error { return nil }, clipboard: &desktopClipboard{}, files: &desktopFiles{}}
		got, allowed := approveSession(context.Background(), "fixture", "deadbeef", tc.allowInput, s, ch, report)
		if allowed != tc.allowed || (got.adminCode != "") != tc.admin || (tc.admin && (got.adminCode != "deadbeef" || got.input == nil)) {
			t.Errorf("wrong scope for %q: allowed=%t admin=%t", tc.command, allowed, got.adminCode != "")
		}
		if tc.gui && (len(out) != 2 || out[0].Admin || out[1].Admin != tc.admin) {
			t.Fatalf("bad announcement: %+v", out)
		}
		if (sessionApproval{}).sources(got.sources(s)).adminCode != "" {
			t.Fatal("approval leaked to the next session")
		}
	}
}

type attendedTarget struct {
	shortcutFixture
	display captureDisplay
}

func (d *attendedTarget) setDisplay(m captureDisplay) { d.display = m }

func checkAttendedPipe(t *testing.T, host, helper assistancePipe) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	target := &attendedTarget{}
	target.inserted = 4
	done := make(chan error, 1)
	go func() { defer helper.Close(); done <- serveAttended(ctx, helper, target) }()
	parent, closeParent := context.WithCancel(context.Background())
	c := connectAttended(host, closeParent)
	defer c.close()
	d := captureDisplay{name: "DISPLAY2", bounds: screenRect{-1920, 0, 1920, 1080}}
	c.setDisplay(d)
	if err := c.move(100, 202); err != nil {
		t.Fatal(err)
	}
	if _, err := c.shortcut('D'); err != nil {
		t.Fatal(err)
	}
	if err := c.wheel(-3); err != nil {
		t.Fatal(err)
	}
	if err := c.text("文字"); err != nil {
		t.Fatal(err)
	}
	if ok, err := c.key('A', true); err != nil || !ok {
		t.Fatal("key not delivered", err)
	}
	if ok, err := c.button(0, true, &inputPoint{65535, 32000}); err != nil || !ok {
		t.Fatal("button not delivered", err)
	}
	// End the link without sending an up. The helper owns its own release ledger.
	c.close()
	if parent.Err() == nil {
		t.Fatal("disconnect did not stop parent")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("helper survived the broken pipe")
	}
	want := []string{"move 100 202", "shortcut 68", "wheel -3", "text 文字", "key 65 true", "move 65535 32000", "button 0 true", "button 0 false", "key 65 false", "close"}
	if !reflect.DeepEqual(want, target.seen) || d != target.display {
		t.Fatalf("events=%v display=%v", target.seen, target.display)
	}
	if err := c.move(1, 1); !errors.Is(err, errAssistance) {
		t.Fatal("closed device accepted a move")
	}
}

func TestAttendedRoundTripAndLostParent(t *testing.T) {
	server, client := net.Pipe()
	checkAttendedPipe(t, server, client)
}

func TestAttendedSuspendReleasesBeforeDisplayOrRouteChange(t *testing.T) {
	server, client := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target := new(attendedTarget)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer client.Close()
		_ = serveAttended(context.Background(), client, target)
	}()
	r := newRemoteInput(ctx)
	pipe := connectAttended(server, cancel)
	defer pipe.close()
	r.start(pipe)
	if !r.enable() {
		t.Fatal("mock input unavailable")
	}
	send := func(packet ...byte) {
		t.Helper()
		if err := r.reliable(packet); err != nil {
			t.Fatal(err)
		}
	}
	send(inputKey, 'A', 1)
	send(inputButton, 1, 0, 0, 0, 5, 0, 7, 0, 0, 1)
	if err := r.suspend(); err != nil {
		t.Fatal(err)
	}
	send(inputKeyTap, 'B') // discarded while waiting for the next rendered frame
	d := captureDisplay{name: "DISPLAY2", bounds: screenRect{-1920, 0, 1920, 1080}}
	r.setDisplay(d)
	if !r.resumeAt(9) {
		t.Fatal("suspended input did not resume")
	}
	if err := r.motion([]byte{1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 4, 0}); err != nil {
		t.Fatal(err)
	}
	send(inputKeyTap, 'C')
	send(inputTap, 10, 0, 0, 0, 11, 0, 13, 0, 0)
	if err := r.close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("helper did not stop")
	}
	want := []string{"key 65 true", "move 5 7", "button 0 true", "button 0 false", "key 65 false",
		"key 67 true", "key 67 false", "move 11 13", "button 0 true", "move 11 13", "button 0 false", "close"}
	if !reflect.DeepEqual(target.seen, want) || target.display != d || ctx.Err() == nil {
		t.Fatalf("stale, held or missing simulated input: %v, display %+v", target.seen, target.display)
	}
}

func TestAttendedRejectsMalformedInput(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	r := newRemoteInput(ctx)
	to := new(attendedTarget)
	r.start(to)
	r.enable()
	for _, b := range [][]byte{nil, {255}, {0, 1}, {inputButton, 0, 1}, {inputKey, 0x5b, 1}, {inputKey, 65, 2}, {inputButton, 3, 1, 0, 0, 0, 0},
		{inputWheel, 9}, {inputWheel, 0}, {inputText, 0x0d}, {inputText, 255}, {inputMoveEnd, 0}, {inputShortcut, 3},
		{assistDisplay, 255}, []byte("\nDISPLAY1 0 0 1 2 1"), []byte("\nDISPLAY1 0 0 3 3 1\nDISPLAY2 0 0 3 3 0"), make([]byte, 258)} {
		if _, err := applyAttended(r, b); err != errInputPacket {
			t.Fatalf("invalid %x result %v", b, err)
		}
	}
	if _, err := applyAttended(r, []byte{inputKey, 65, 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := applyAttended(r, []byte{inputButton, 0, 0}); err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err := applyAttended(r, []byte{inputKey, 65, 1}); err == nil {
		t.Fatal("input after revocation")
	}
	if len(to.seen) != 0 {
		t.Fatal("delivered unapproved input", to.seen)
	}
}

func TestAttendedHelperTimeoutOrCloseStopsSharing(t *testing.T) {
	for _, pause := range []bool{false, true} {
		server, client := net.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		c := connectAttended(server, cancel)
		if !pause {
			client.Close()
		}
		start := time.Now()
		if err := c.move(55, 77); err != errAssistance || ctx.Err() == nil || time.Since(start) > 2*time.Second {
			t.Fatalf("unbounded failed pipe: %v", err)
		}
		client.Close()
		c.close()
	}
}

func TestAttendedZeroDeliveryDoesNotRetry(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	ctx, cancel := context.WithCancel(context.Background())
	c := connectAttended(server, cancel)
	defer c.close()
	go func() {
		b := make([]byte, 5)
		if _, err := io.ReadFull(client, b); err == nil {
			client.Write([]byte{assistRefused})
		}
	}()
	sent, err := c.key('A', true)
	if sent || err != errInputRefused || ctx.Err() != nil {
		t.Fatal("lost refusal boundary")
	}
	client.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	if n, _ := client.Read(make([]byte, 1)); n > 0 {
		t.Fatal("refused action was replayed")
	}
}
