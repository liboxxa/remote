package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

func TestIdleProfileChangeWakesOnlyItsEncoder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const modes = videoIndependent | videoResize | videoFullHD
		q := newVideoQuality()
		q.settingsFrame(2, 2, modes)
		var first, next bytes.Buffer
		wake := q.attachEncoder(&first)
		defer q.detachEncoder(wake)
		plan := func() {
			q.planEncoder(videoFrameInfo{encoderTimed: true, width: 1920, height: 1080, resolution: 2},
				frameDuration, 100, 2, 2, modes, 2, time.Now())
		}
		check := func(want string) {
			t.Helper()
			time.Sleep(45 * time.Millisecond)
			synctest.Wait()
			if first.String() != want || next.Len() != 0 {
				t.Fatalf("idle notifications %q / %q, want %q for the first stream", first.String(), next.String(), want)
			}
		}
		plan()
		q.command("profile/9/a/2", time.Now())
		q.command("profile/a/a/a", time.Now())
		check("")
		q.command("profile/1/a/1", time.Now())
		q.command("profile/2/a/2", time.Now())
		check("w")
		q.command("profile/1/a/2", time.Now())
		check("w") // Do not keep writing if no frame arrived.
		plan()
		q.command("profile/2/a/1", time.Now())
		plan()
		check("w") // Ordinary motion consumed this edit.
		q.command("profile/2/2/1", time.Now())
		check("ww")
		plan()
		q.command("profile/a/a/a", time.Now())
		check("ww") // Fixed cadence is already running.
		plan()
		q.command("profile/1/a/1", time.Now())
		q.detachEncoder(wake)
		second := q.attachEncoder(&next)
		defer q.detachEncoder(second)
		check("ww") // An old notification cannot follow capture replacement.
	})
}

func TestIdleRefreshWakeHonorsKeyframeCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newVideoQuality()
		q.settingsFrame(2, 2, videoIndependent|videoResize)
		var output bytes.Buffer
		w := q.attachEncoder(&output)
		defer q.detachEncoder(w)
		w.onFrame(true)
		verify := func(want string, requested bool) {
			t.Helper()
			time.Sleep(50 * time.Millisecond)
			synctest.Wait()
			if got := q.takeKeyframe(time.Now()); got != requested || output.String() != want {
				t.Fatalf("wake %q, keyframe %v, want %q / %v", output.String(), got, want, requested)
			}
			w.onFrame(true)
		}
		q.requestKeyframe(time.Now())
		q.command("keyframe", time.Now())
		verify("w", true)
		q.command("keyframe", time.Now())
		q.requestKeyframe(time.Now())
		verify("w", false)
		time.Sleep(time.Second)
		q.command("keyframe", time.Now())
		verify("ww", true)
		time.Sleep(6 * time.Second)
		q.command("stalled/1", time.Now())
		verify("www", true)
		q.command("stalled/1", time.Now())
		verify("www", false)
	})
}

type gatedCommandPipe struct {
	bytes.Buffer
	ready chan struct{}
}

func (p *gatedCommandPipe) Write(data []byte) (int, error) {
	<-p.ready
	return p.Buffer.Write(data)
}

func TestIdleWakeDoesNotWaitBehindAStalledEncoderWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := newVideoQuality()
		q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD)
		pipe := &gatedCommandPipe{ready: make(chan struct{})}
		w := q.attachEncoder(pipe)
		w.onFrame(true)
		go func() {
			if _, err := w.Write([]byte{2, 0x80}); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		q.command("profile/1/a/1", time.Now())
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		q.detachEncoder(w)
		close(pipe.ready)
		synctest.Wait()
		if !bytes.Equal(pipe.Bytes(), []byte{2, 0x80}) {
			t.Fatalf("idle wake queued behind active writer: %x", pipe.Bytes())
		}
	})
}

// Optional end-to-end check of the private pipes. All pixels are synthetic.
// Change the selection just after a quiet frame for the worst idle phase.
func TestIdleNativeProfileRoundTrip(t *testing.T) {
	exe := os.Getenv("REMOTE_TEST_NVENC")
	if exe == "" {
		t.Skip("set REMOTE_TEST_NVENC to test synthetic idle capture")
	}
	ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
	q := newVideoQuality()
	events := make(chan string, 16)
	done := make(chan error, 1)
	emit := func(value string) bool {
		select {
		case events <- value:
			return true
		case <-ctx.Done():
			return false
		}
	}
	status := func(msg string) bool {
		return !strings.HasPrefix(msg, "quality/settings/") || emit(msg)
	}
	source := processEncoder(exe, io.Discard, "--stream-test-idle")(videoIndependent|videoResize, q, status)
	go func() {
		done <- source(ctx, func(sample media.Sample) error {
			// Emit before "quiet" so a coincident periodic IDR cannot
			// satisfy the next request.
			for _, nal := range bytes.Split(sample.Data, []byte{0, 0, 1}) {
				if len(nal) > 0 && nal[0]&31 == 5 {
					emit("idr")
					break
				}
			}
			if frame, ok := sample.Metadata.(videoFrameInfo); ok && frame.gap >= 150*time.Millisecond {
				emit("quiet")
			}
			return ctx.Err()
		})
		close(done)
	}()
	defer func() {
		stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("idle encoder did not stop")
		}
	}()
	await := func(prefix string) {
		t.Helper()
		for {
			select {
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v", prefix, ctx.Err())
			case err := <-done:
				t.Fatalf("idle capture ended: %v", err)
			case msg := <-events:
				if strings.HasPrefix(msg, prefix) {
					return
				}
			}
		}
	}
	var elapsed []time.Duration
	for _, tier := range []string{"1", "2", "1", "2", "1"} {
		await("quiet")
		time.Sleep(10 * time.Millisecond)
		start := time.Now()
		q.command("settings/"+tier+"/a", start)
		await("quality/settings/" + tier + "/a/" + tier + "/2/")
		elapsed = append(elapsed, time.Since(start))
	}
	t.Logf("selection to applied rate: %v", elapsed)
	slices.Sort(elapsed)
	if elapsed[len(elapsed)/2] >= 170*time.Millisecond {
		t.Fatal("profile edits waited on idle pacing")
	}
	await("quiet")
	time.Sleep(10 * time.Millisecond)
	start := time.Now()
	q.requestKeyframe(start)
	await("idr")
	if delay := time.Since(start); delay >= 200*time.Millisecond {
		t.Fatalf("keyframe waited on idle pacing: %v", delay)
	} else {
		t.Logf("refresh request to idle IDR: %v", delay)
	}
}

func TestCaptureBackendFailureKeepsApprovedSession(t *testing.T) {
	if os.Getenv("REMOTE_TEST_ENCODER_FALLBACK") == "1" {
		os.Stdout.WriteString("RMA1")
		binary.Write(os.Stdout, binary.LittleEndian, []uint32{640, 360, 5})
		os.Stdout.Write([]byte{0, 0, 1, 0x65, 1})
		// Simulate the pipe closing before the driver's cleanup completes.
		os.Stdout.Close()
		time.Sleep(40 * time.Millisecond)
		switch {
		case os.Getenv("REMOTE_VIDEO_SOFTWARE") == "1":
			os.Exit(0)
		case os.Getenv("REMOTE_VIDEO_MF") == "1":
			os.Exit(44)
		default:
			os.Exit(43)
		}
	}
	t.Setenv("REMOTE_TEST_ENCODER_FALLBACK", "1")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("REMOTE_VIDEO_MF", "0")
	t.Setenv("REMOTE_VIDEO_SOFTWARE", "0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	encoder := processEncoder(exe, os.Stderr, "-test.run=^TestCaptureBackendFailureKeepsApprovedSession$")
	quality := newVideoQuality()
	for attempt := 1; attempt <= 4; attempt++ {
		frames := 0
		err := encoder(0, quality, nil)(ctx, func(media.Sample) error { frames++; return nil })
		want := errCaptureUnavailable
		if attempt == 3 {
			want = io.EOF
			quality = newVideoQuality() // a new session must retry its best hardware
		}
		if !errors.Is(err, want) || frames != 1 {
			t.Fatalf("capture attempt %d: frames=%d err=%v want=%v", attempt, frames, err, want)
		}
	}
}

func TestEncoderCommandRaceRetainsFailureReason(t *testing.T) {
	if os.Getenv("REMOTE_TEST_CLOSED_COMMANDS") == "1" {
		os.Stdin.Close()
		os.Stdout.WriteString("RMA2")
		binary.Write(os.Stdout, binary.LittleEndian, []uint32{640, 360, 5, qualityHigh})
		os.Stdout.Write([]byte{0, 0, 1, 0x65, 1})
		time.Sleep(50 * time.Millisecond)
		os.Exit(nvencFailureExit)
	}
	t.Setenv("REMOTE_TEST_CLOSED_COMMANDS", "1")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	encoder := processEncoder(exe, os.Stderr, "-test.run=^TestEncoderCommandRaceRetainsFailureReason$")
	quality := newVideoQuality()
	quality.requestKeyframe(time.Now())
	status := func(string) bool { return true }
	err = encoder(0, quality, status)(t.Context(), func(media.Sample) error { return nil })
	if !errors.Is(err, errCaptureUnavailable) || quality.failedBackend != nvencFailureExit {
		t.Fatalf("encoder command masked the hardware failure: %v, backend=%d", err, quality.failedBackend)
	}
	quality = newVideoQuality()
	err = encoder(0, quality, status)(t.Context(), func(media.Sample) error { return io.ErrClosedPipe })
	if !errors.Is(err, io.ErrClosedPipe) || quality.failedBackend != 0 {
		t.Fatalf("transport failure misidentified as encoder failure: %v", err)
	}
}

func TestEmptyDuplicationRetriesWithoutGPUOnlyOnFrameTimeout(t *testing.T) {
	if reason := os.Getenv("REMOTE_TEST_DXGI_UNAVAILABLE"); reason != "" {
		os.Stdout.WriteString("RMA1")
		binary.Write(os.Stdout, binary.LittleEndian, []uint32{640, 360})
		if reason == "empty" {
			os.Exit(45)
		}
		os.Exit(42)
	}
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	encoder := processEncoder(exe, os.Stderr, "-test.run=^TestEmptyDuplicationRetriesWithoutGPUOnlyOnFrameTimeout$")
	for _, reason := range []string{"access-lost", "empty"} {
		t.Setenv("REMOTE_TEST_DXGI_UNAVAILABLE", reason)
		q := newVideoQuality()
		err := encoder(0, q, nil)(t.Context(), func(media.Sample) error {
			t.Fatal("delivered a frame despite an empty capture")
			return nil
		})
		if !errors.Is(err, errCaptureUnavailable) || q.forceGDI != (reason == "empty") {
			t.Errorf("unexpected recovery for %s: GDI=%v err=%v", reason, q.forceGDI, err)
		}
	}
}

func TestCaptureStalledDuringFirstFrame(t *testing.T) {
	if os.Getenv("REMOTE_TEST_PARTIAL_IDR") == "1" {
		os.Stdout.WriteString("RMA1")
		if os.Getenv("REMOTE_VIDEO_GDI") == "1" {
			binary.Write(os.Stdout, binary.LittleEndian, []uint32{1280, 720, 5})
			os.Stdout.Write([]byte{0, 0, 1, 0x65, 1})
			os.Exit(0)
		}
		binary.Write(os.Stdout, binary.LittleEndian, []uint32{1280, 720, 256})
		os.Stdout.Write([]byte{0, 0, 1, 0x65})
		time.Sleep(30 * time.Second)
		return
	}
	t.Setenv("REMOTE_TEST_PARTIAL_IDR", "1")
	t.Setenv("REMOTE_VIDEO_GDI", "0")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	source := processEncoder(executable, os.Stderr, "-test.run=^TestCaptureStalledDuringFirstFrame$")(0, newVideoQuality(), nil)
	err = source(ctx, func(media.Sample) error {
		t.Fatal("incomplete first frame was delivered")
		return nil
	})
	if !errors.Is(err, errCaptureUnavailable) || ctx.Err() != nil {
		t.Fatalf("first frame stall did not trigger capture retry: %v", err)
	}
	frames := 0
	err = source(ctx, func(media.Sample) error { frames++; return nil })
	if !errors.Is(err, io.EOF) || frames != 1 {
		t.Fatalf("retry did not bypass a hanging driver: frames=%d err=%v", frames, err)
	}
}

func TestCaptureTimeoutExcludesTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancelCause(t.Context())
		defer stop(nil)
		written := 0
		deliver, disarm := watchCapture(ctx, stop, func(media.Sample) error {
			time.Sleep(10 * time.Second)
			written++
			return nil
		})
		defer disarm()
		for _, delay := range []time.Duration{7 * time.Second, 4 * time.Second} {
			time.Sleep(delay)
			if err := deliver(media.Sample{}); err != nil || ctx.Err() != nil {
				t.Fatalf("capture interrupted during startup or slow send: %v, %v", err, ctx.Err())
			}
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if !errors.Is(context.Cause(ctx), errCaptureUnavailable) {
			t.Fatalf("stalled capture not detected after delivery: %v", context.Cause(ctx))
		}
		if err := deliver(media.Sample{}); err == nil || written != 2 {
			t.Fatal("late frame reached transport after capture timeout")
		}
	})
}

func TestCaptureCanceledDuringStartup(t *testing.T) {
	ctx, stop := context.WithCancelCause(t.Context())
	deliver, disarm := watchCapture(ctx, stop, func(media.Sample) error {
		t.Fatal("frame delivered after cancellation")
		return nil
	})
	defer disarm()
	stop(nil)
	if err := deliver(media.Sample{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected session cancellation, got %v", err)
	}
}

func TestCaptureRetriesShareOneDisplayDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		session := &sessionRecovery{ctx: ctx, stop: cancel, input: newRemoteInput(ctx),
			display: &displayState{displays: []captureDisplay{{name: "DISPLAY1"}}, pending: -1}}
		session.start()
		start, attempts := time.Now(), 0
		err := session.playDisplays(ctx, func(string) mediaSource {
			attempts++
			return func(capture context.Context, _ func(media.Sample) error) error {
				select {
				case <-time.After(5 * time.Second): // DXGI returned no first frame.
					return errCaptureUnavailable
				case <-capture.Done():
					return capture.Err()
				}
			}
		}, nil, nil)
		limit := 5*time.Second + displaySwitchLimit
		if elapsed := time.Since(start); !errors.Is(err, context.Canceled) || attempts < 2 ||
			elapsed < limit || elapsed > limit+heartbeatEvery {
			t.Fatalf("capture retries = %d, elapsed = %v, err = %v", attempts, elapsed, err)
		}
	})
}

func TestDesktopIdleGapAdvancesRTPClock(t *testing.T) {
	var stream bytes.Buffer
	stream.WriteString("RMA5")
	writeWords := func(words ...uint32) {
		t.Helper()
		if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
	}
	writeWords(1280, 720, 0)
	frame := []byte{0, 0, 0, 1, 0x65, 0x88, 0x84}
	for _, gap := range []uint32{0, 220_000, 0, 10_000_001} {
		writeWords(uint32(len(frame)), qualityHigh, gap)
		stream.Write(frame)
	}
	track, err := newVideoTrack()
	if err != nil {
		t.Fatal(err)
	}
	var timestamps []uint32
	err = readVideoFrames(&stream, 0, func(sample media.Sample, tier, _ int, modes videoModes) error {
		if tier != qualityHigh || modes != 0 {
			t.Fatalf("unexpected video configuration: tier=%d, modes=%d", tier, modes)
		}
		timestamp, err := track.write(sample)
		timestamps = append(timestamps, timestamp)
		return err
	})
	if err == nil || errors.Is(err, io.EOF) || len(timestamps) != 3 {
		t.Fatalf("invalid idle gap was not rejected: frames=%d, error=%v", len(timestamps), err)
	}
	if extra := timestamps[1] - timestamps[0]; extra != 22_799 {
		t.Fatalf("RTP clock during idle = %d, want 22799 ticks", extra)
	}
	if regular := timestamps[2] - timestamps[1]; regular != 3000 {
		t.Fatalf("RTP clock after idle = %d, want 3000 ticks", regular)
	}
}

func TestEncoderGapCountsSlowPipeOnce(t *testing.T) {
	for _, version := range []string{"RMA5", "RMA6", "RMA7"} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				track, err := newVideoTrack()
				if err != nil {
					t.Fatal(err)
				}
				var stamps []uint32
				read := func(gaps ...uint32) {
					var stream bytes.Buffer
					stream.WriteString(version)
					words := []uint32{1280, 720, 0}
					for _, gap := range gaps {
						words = append(words, 4, qualityHigh, gap)
						if version != "RMA5" {
							words = append(words, qualityHigh)
						}
						if version == "RMA7" {
							words = append(words, 2, 1280, 720)
						}
						words = append(words, 0x65010000)
					}
					if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
						t.Fatal(err)
					}
					err := readVideoFrames(&stream, videoIndependent|videoResize, func(sample media.Sample, _, _ int, _ videoModes) error {
						stamp, err := track.write(sample)
						stamps = append(stamps, stamp)
						if len(stamps) == 1 {
							time.Sleep(550 * time.Millisecond) // The next picture is already in the pipe.
						}
						return err
					})
					if !errors.Is(err, io.EOF) {
						t.Fatal(err)
					}
				}
				if version == "RMA5" {
					read(0, 0, 0)
					if stamps[1]-stamps[0] != 49500 {
						t.Fatal("legacy stream lost the host clock fallback")
					}
				} else {
					read(0, 0, 490_000)
					if stamps[2]-stamps[0] != 50099 {
						t.Fatalf("slow pipe advanced RTP by %d ticks, want 50099", stamps[2]-stamps[0])
					}
				}
				time.Sleep(600 * time.Millisecond)
				read(0)
				if stamps[3]-stamps[2] != 54000 {
					t.Fatal("new capture did not preserve time across the restart")
				}
			})
		})
	}
}

func TestUHDFrameRequiresNegotiatedUHD(t *testing.T) {
	var pipe bytes.Buffer
	pipe.WriteString("RMA6")
	if err := binary.Write(&pipe, binary.LittleEndian, []uint32{3840, 2160, uint32(videoUltraHD), 4, qualityHigh, 0, qualityHigh}); err != nil {
		t.Fatal(err)
	}
	pipe.Write([]byte{0, 0, 1, 0x65})
	count := 0
	read := func(_ media.Sample, fps, rate int, modes videoModes) error {
		if fps != qualityHigh || rate != qualityHigh || modes != videoUltraHD|videoIndependent {
			t.Fatalf("unexpected UHD frame rate=%d bitrate=%d modes=%v", fps, rate, modes)
		}
		count++
		return nil
	}
	if err := readVideoFrames(bytes.NewReader(pipe.Bytes()), videoIndependent, read); err == nil || count != 0 {
		t.Fatal("unnegotiated UHD frame was accepted")
	}
	if err := readVideoFrames(&pipe, videoIndependent|videoUltraHD, read); !errors.Is(err, io.EOF) || count != 1 {
		t.Fatalf("negotiated UHD frame failed: read %d, %v", count, err)
	}
}

func TestResolutionFrameRequiresNegotiatedGeometry(t *testing.T) {
	const modes = videoIndependent | videoUltraHD | videoResize
	for _, test := range []struct {
		offered videoModes
		size    uint32
		valid   bool
	}{
		{modes, 2560, true},
		{modes &^ videoResize, 2560, false},
		{modes &^ videoUltraHD, 2560, false},
		{modes, 2562, false},
	} {
		var stream bytes.Buffer
		stream.WriteString("RMA7")
		words := []uint32{3840, 2160, uint32(videoUltraHD), 4, qualityHigh, 0, qualityHigh, 1, test.size, 1440}
		if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
		stream.Write([]byte{0, 0, 1, 0x65})
		var received bool
		err := readVideoFrames(&stream, test.offered, func(sample media.Sample, _, _ int, negotiated videoModes) error {
			if negotiated != modes || sample.Metadata != (videoFrameInfo{resolution: 1, width: 2560, height: 1440}) {
				t.Fatalf("unexpected resized video metadata: %v, modes %v", sample.Metadata, negotiated)
			}
			received = true
			return nil
		})
		if test.valid != received || test.valid != errors.Is(err, io.EOF) {
			t.Fatalf("offer = %v, width = %d: frame received = %t, err = %v", test.offered, test.size, received, err)
		}
	}
}

func TestCaptureClockIsLocalAndOptIn(t *testing.T) {
	const clock = videoCaptureClock
	if clock != 1<<26 {
		t.Fatal("clock bit must match native capture")
	}
	for _, v := range []struct {
		version string
		optIn   bool
		ok      bool
	}{{"RMA7", true, true}, {"RMA7", false, false}, {"RMA6", true, false}} {
		offer := videoResize | videoIndependent
		if v.optIn {
			offer |= clock
		}
		var stream bytes.Buffer
		stream.WriteString(v.version)
		words := []uint32{1280, 720, uint32(clock)}
		for _, ts := range []uint64{0, 0x0123456789abcdef} {
			words = append(words, 4, qualityHigh, 0, qualityHigh, 2, 1280, 720, uint32(ts), uint32(ts>>32), 0x65010000)
		}
		if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
		count := 0
		err := readVideoFrames(&stream, offer, func(sample media.Sample, _, _ int, modes videoModes) error {
			if modes != offer || !bytes.Equal(sample.Data, []byte{0, 0, 1, 0x65}) {
				t.Fatal("capture metadata leaked into video")
			}
			if sample.Metadata.(videoFrameInfo).captureTick != uint64(count)*0x0123456789abcdef {
				t.Fatal("truncated or stale capture tick")
			}
			count++
			return nil
		})
		if v.ok != (count == 2 && errors.Is(err, io.EOF)) || !v.ok && count > 0 {
			t.Fatalf("unexpected capture clock layout for %+v, %d frames: %v", v, count, err)
		}
	}
}

func TestCompactGeometryRequiresLocalOptIn(t *testing.T) {
	const allowed = videoIndependent | videoResize | videoUltraHD | videoCompact
	const fhd = videoIndependent | videoResize | videoFullHD | videoCompact
	for _, test := range []struct {
		offered, flags   videoModes
		sourceW, sourceH uint32
		width, height    uint32
		ok               bool
	}{
		{allowed, videoUltraHD | videoCompact, 3840, 2160, 960, 540, true},
		{allowed &^ videoCompact, videoUltraHD | videoCompact, 3840, 2160, 960, 540, false},
		{allowed, videoUltraHD, 3840, 2160, 960, 540, false},
		{allowed, videoUltraHD | videoCompact, 3840, 2160, 962, 540, false},
		{allowed, videoUltraHD | videoCompact, 1920, 1080, 640, 360, false},
		{fhd, videoFullHD | videoCompact, 1920, 1080, 640, 360, true},
		{fhd, videoFullHD | videoCompact, 1800, 1000, 600, 332, true},
		{fhd, videoFullHD | videoCompact, 1798, 1080, 598, 360, false},
		{fhd, videoFullHD | videoCompact, 1920, 998, 640, 332, false},
		{fhd, videoFullHD | videoCompact, 1920, 1080, 642, 360, false},
		{fhd, videoFullHD, 1920, 1080, 640, 360, false},
		{fhd &^ videoCompact, videoFullHD | videoCompact, 1920, 1080, 640, 360, false},
	} {
		var stream bytes.Buffer
		stream.WriteString("RMA7")
		words := []uint32{test.sourceW, test.sourceH, uint32(test.flags), 4, qualityLow, 0, qualityLow, 3, test.width, test.height}
		if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
		stream.Write([]byte{0, 0, 1, 0x65})
		var received bool
		err := readVideoFrames(&stream, test.offered, func(sample media.Sample, _, _ int, negotiated videoModes) error {
			received = negotiated == test.offered && sample.Metadata.(videoFrameInfo).resolution == 3
			return nil
		})
		if test.ok != received || test.ok != errors.Is(err, io.EOF) {
			t.Fatalf("compact display %+v: received %v, %v", test, received, err)
		}
	}
}

func TestLargeFormat60FrameRequiresMatchingCapabilities(t *testing.T) {
	const uhd60 = videoUltraHD | videoUltraHD60
	const qhd120 = videoQuadHD | videoQuadHD120
	for _, test := range []struct {
		flags, offered videoModes
		width, height  uint32
		allowed        bool
	}{
		{videoQuadHD, videoQuadHD, 2560, 1440, true},
		{videoQuadHD, videoQuadHD, 2560, 1600, false},
		{videoQuadHD, videoQuadHD | videoQHD1600, 2560, 1600, true},
		{videoQuadHD, videoQuadHD | videoQHD1600, 2560, 1602, false},
		{qhd120, qhd120, 2560, 1440, true},
		{qhd120, videoQuadHD, 2560, 1440, false},
		{videoQuadHD120, qhd120, 2560, 1440, false},
		{qhd120, qhd120 | videoQHD1600, 2560, 1600, false},
		{qhd120, qhd120 | videoQHD1600 | videoQHD1600At120, 2560, 1600, true},
		{uhd60, uhd60, 3840, 2160, true},
		{uhd60, videoUltraHD | videoFullHD, 3840, 2160, false},
		{videoUltraHD, uhd60, 3840, 2160, false},
		{videoUltraHD60, uhd60, 3840, 2160, false},
		{videoQuadHD | videoHighRefresh, videoQuadHD | videoHighRefresh, 2560, 1440, false},
		{videoQuadHD, videoQuadHD, 2562, 1440, false},
	} {
		var stream bytes.Buffer
		stream.WriteString("RMA6")
		words := []uint32{test.width, test.height, uint32(test.flags), 4, quality60, 0, qualityHigh}
		if err := binary.Write(&stream, binary.LittleEndian, words); err != nil {
			t.Fatal(err)
		}
		stream.Write([]byte{0, 0, 1, 0x65})
		gotFrame := false
		err := readVideoFrames(&stream, test.offered|videoIndependent, func(frame media.Sample, fps, rate int, modes videoModes) error {
			if fps != quality60 || rate != qualityHigh || modes != test.flags|videoIndependent {
				t.Fatalf("unexpected settings for 60 FPS: fps tier=%d rate tier=%d modes=%v", fps, rate, modes)
			}
			if frame.Duration != time.Second/60 {
				t.Fatalf("60 FPS duration = %v", frame.Duration)
			}
			gotFrame = true
			return nil
		})
		if test.allowed != gotFrame || test.allowed != errors.Is(err, io.EOF) {
			t.Errorf("60 FPS flags=%v offered=%v dimensions=%dx%d: frame=%t err=%v",
				test.flags, test.offered, test.width, test.height, gotFrame, err)
		}
	}
}
