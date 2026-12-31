package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

type gateCommands struct{ bytes.Buffer }

func (c *gateCommands) Close() error { return nil }

func TestPreparationEventOnlyReportsBoundedLocalTiming(t *testing.T) {
	q := newVideoQuality()
	for _, tc := range []struct {
		state   string
		elapsed time.Duration
		ms      int64
	}{
		{"deferred", 0, 1},
		{"ready", 3874 * time.Millisecond, 3874},
		{"fallback", 2 * time.Minute, 60000},
	} {
		q.prepared = nil
		if tc.state == "ready" {
			q.prepared = &preparedVideo{executable: "private-path", args: []string{"DISPLAY2"}}
		}
		q.forceGDI = tc.state == "fallback"
		want := hostEvent{Type: "video-prepared", Text: tc.state, PrepareMS: tc.ms}
		if got := q.preparationEvent(tc.elapsed); got != want {
			t.Fatalf("unexpected preparation diagnostic: %#v", got)
		}
	}
}

func testVideoDevice(t *testing.T, ready string) (*mediaProcess, *gateCommands) {
	t.Helper()
	ctx, cancel := context.WithCancelCause(t.Context())
	input := &gateCommands{}
	p := &mediaProcess{ctx: ctx, stop: cancel, input: input, process: &exec.Cmd{},
		stream: io.NopCloser(bytes.NewBufferString(ready))}
	t.Cleanup(p.close)
	return p, input
}

func TestPreparedVideoRequiresGateAndLiveRequest(t *testing.T) {
	for _, greeting := range []string{"", "RDP", "RDP2", "RMA7", "RDP1"} {
		child, input := testVideoDevice(t, greeting)
		request, cancel := context.WithCancel(t.Context())
		ok := child.waitForDevice(request)
		cancel()
		if ok != (greeting == "RDP1") || child.ctx.Err() != nil || input.Len() != 0 {
			t.Fatalf("unexpected greeting decision %q, ok=%t", greeting, ok)
		}
	}
	child, input := testVideoDevice(t, "RDP1")
	request, cancel := context.WithCancel(t.Context())
	cancel()
	if child.waitForDevice(request) || input.Len() != 0 {
		t.Fatal("accepted a cancelled request")
	}
}

func TestPreparedVideoTimeoutUnblocksReader(t *testing.T) {
	child, input := testVideoDevice(t, "")
	reader, writer := io.Pipe()
	defer writer.Close()
	child.stream = reader
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	result := make(chan bool, 1)
	go func() { result <- child.waitForDevice(ctx) }()
	select {
	case ok := <-result:
		if ok || input.Len() != 0 || !errors.Is(context.Cause(child.ctx), context.DeadlineExceeded) {
			t.Fatal("unresponsive device was retained or started")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stuck waiting for graphics device")
	}
}

func TestPreparedVideoOnlyBindsOnceToTheSameDisplay(t *testing.T) {
	const requested = videoFullHD | videoResize | videoAV1Cap | videoAV1Large | videoHEVCCap | videoHEVCLarge
	for _, test := range []struct {
		path, name string
		modes      videoModes
		mask       int
	}{
		{"local", "DISPLAY1", requested, 15},
		{"local", "DISPLAY1", requested &^ (videoAV1Large | videoHEVCLarge), 5},
		{"local", "DISPLAY1", videoFullHD | videoResize, 0},
		{"local", "DISPLAY2", requested, -1},
		{"other", "DISPLAY1", requested, -1},
		{"local", "DISPLAY1", requested &^ videoResize, -1},
		{"local", "DISPLAY1", requested | videoAV1Active, -1},
	} {
		child, input := testVideoDevice(t, "RDP1")
		q := newVideoQuality()
		q.prepared = &preparedVideo{child: child, executable: "local", args: []string{"--stream", "DISPLAY1"}, modes: requested}
		args := []string{"--stream", test.name}
		taken := q.takePrepared(test.path, test.modes, args)
		if q.takePrepared(test.path, test.modes, args) != nil || input.Len() != 0 {
			t.Fatal("device reused or released before an explicit start")
		}
		if test.mask < 0 {
			if taken != nil || child.ctx.Err() == nil {
				t.Fatal("retained the wrong display or format")
			}
		} else if taken != child || !taken.startCapture(test.modes) ||
			!bytes.Equal(input.Bytes(), []byte{'R', 'M', 'G', '1', byte(test.mask)}) {
			t.Fatal("unexpected start or negotiated codec mask")
		}
	}
}

func TestPreparedVideoCancelledBeforeCapture(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		child, input := testVideoDevice(t, "RDP1")
		q := newVideoQuality()
		q.prepared = &preparedVideo{child: child, executable: "local", args: []string{"--stream", "DISPLAY1"}}
		if cancelled {
			child.stop(context.Canceled)
		} else {
			q.discardPrepared()
			q.discardPrepared()
		}
		if q.takePrepared("local", 0, []string{"--stream", "DISPLAY1"}) != nil ||
			child.startCapture(0) || input.Len() != 0 {
			t.Fatal("cancelled device accepted a start")
		}
	}
}

// Opt-in hardware check, generated pixels only. The request ending after
// the answer must not drop the device. Stopping capture must reap it.
func TestPreparedVideoNativePattern(t *testing.T) {
	exe := os.Getenv("REMOTE_TEST_NVENC")
	if exe == "" {
		t.Skip("set REMOTE_TEST_NVENC to exercise device preparation on synthetic text")
	}
	ctx, stop := context.WithTimeout(t.Context(), 16*time.Second)
	defer stop()
	const option = "--stream-test-motion-text"
	const modes = videoFullHD | videoIndependent | videoResize
	for _, release := range []bool{false, true} {
		q := newVideoQuality()
		request, finish := context.WithCancel(ctx)
		begin := time.Now()
		q.prepareVideo(request, ctx, exe, option, modes|videoAV1Cap|videoHEVCCap, "DISPLAY1")
		finish()
		if q.prepared == nil {
			t.Fatal("missing synthetic device")
		}
		defer q.discardPrepared()
		child := q.prepared.child
		ready := time.Now()
		if !release {
			q.discardPrepared()
		} else {
			capture, cancel := context.WithCancel(ctx)
			got := false
			send := processEncoder(exe, io.Discard, option)(modes, q, func(string) bool { return true })
			err := send(capture, func(sample media.Sample) error {
				frame, ok := sample.Metadata.(videoFrameInfo)
				got = ok && !frame.av1Cap && !frame.hevcCap && frame.width == 1920 && frame.height == 1080
				cancel()
				return context.Canceled
			})
			cancel()
			if !errors.Is(err, context.Canceled) || !got || q.prepared != nil || ctx.Err() != nil {
				t.Fatalf("missing negotiated synthetic frame or bad cleanup: %v", err)
			}
		}
		if child.process.ProcessState == nil {
			t.Fatal("device process survived cancellation")
		}
		t.Logf("device ready %s, release=%t, frame or cancellation and cleanup %s", ready.Sub(begin), release, time.Since(ready))
	}
}
