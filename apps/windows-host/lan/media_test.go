package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

func TestCaptureStalledDuringFirstFrame(t *testing.T) {
	if os.Getenv("ROMATE_TEST_PARTIAL_IDR") == "1" {
		os.Stdout.WriteString("RMA1")
		binary.Write(os.Stdout, binary.LittleEndian, []uint32{1280, 720, 256})
		os.Stdout.Write([]byte{0, 0, 1, 0x65})
		time.Sleep(30 * time.Second)
		return
	}
	t.Setenv("ROMATE_TEST_PARTIAL_IDR", "1")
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

func TestLargeFormat60FrameRequiresMatchingCapabilities(t *testing.T) {
	const uhd60 = videoUltraHD | videoUltraHD60
	for _, test := range []struct {
		flags, offered videoModes
		width, height  uint32
		allowed        bool
	}{
		{videoQuadHD, videoQuadHD, 2560, 1440, true},
		{videoQuadHD, videoQuadHD, 2560, 1600, false},
		{videoQuadHD, videoQuadHD | videoQHD1600, 2560, 1600, true},
		{videoQuadHD, videoQuadHD | videoQHD1600, 2560, 1602, false},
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
