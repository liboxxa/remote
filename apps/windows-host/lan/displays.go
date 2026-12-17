package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

const displaySwitchLimit = 20 * time.Second

var displayName = regexp.MustCompile(`^DISPLAY[0-9]{1,4}$`)

type screenRect struct{ left, top, width, height int32 }

type captureDisplay struct {
	name    string
	bounds  screenRect
	primary bool
}

func enumerateDisplays(parent context.Context, encoder string) []captureDisplay {
	ctx, stop := context.WithTimeout(parent, 3*time.Second)
	defer stop()
	output, err := exec.CommandContext(ctx, encoder, "--list-displays").Output()
	if err != nil {
		return nil
	}
	return readDisplays(string(output))
}

func readDisplays(output string) []captureDisplay {
	if len(output) > 2048 {
		return nil
	}
	var displays []captureDisplay
	seen := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 6 || !displayName.MatchString(fields[0]) || seen[fields[0]] ||
			(fields[5] != "0" && fields[5] != "1") {
			return nil
		}
		var coordinates [4]int32
		for i := range coordinates {
			value, err := strconv.ParseInt(fields[i+1], 10, 32)
			if err != nil || value < -32768 || value >= 32768 {
				return nil
			}
			coordinates[i] = int32(value)
		}
		if coordinates[2] < 2 || coordinates[3] < 2 || len(displays) == 16 {
			return nil
		}
		seen[fields[0]] = true
		displays = append(displays, captureDisplay{
			name: fields[0], bounds: screenRect{coordinates[0], coordinates[1], coordinates[2], coordinates[3]},
			primary: fields[5] == "1",
		})
	}
	return displays
}

type displayChannel interface {
	ReadyState() webrtc.DataChannelState
	BufferedAmount() uint64
	SendText(string) error
}

// The session lock protects the capture cursor and the rendered-frame acknowledgement.
type displayState struct {
	displays    []captureDisplay
	list        func(context.Context) []captureDisplay
	client      displayChannel
	outbox      []string
	stopCapture context.CancelFunc
	active      int
	pending     int
	ready       bool
	started     time.Time
	marker      string
	presented   bool
	reopening   bool
}

func (d *displayState) catalog() bool {
	if d.client == nil || !d.ready {
		return false
	}
	var message strings.Builder
	fmt.Fprintf(&message, "display/list/%s", d.displays[d.active].name)
	for _, display := range d.displays {
		fmt.Fprintf(&message, "/%s,%d,%d,%t", display.name, display.bounds.width, display.bounds.height, display.primary)
	}
	return d.send(message.String())
}

func (d *displayState) send(message string) bool {
	// A new transition supersedes any unsent marker and catalog for the previous picture.
	if message == "display/wait" || message == "display/resize" {
		d.outbox = nil
	}
	if n := len(d.outbox); n == 0 || d.outbox[n-1] != message {
		if n >= 4 {
			return false
		}
		d.outbox = append(d.outbox, message)
	}
	return d.flush()
}

func (d *displayState) flush() bool {
	if d.client == nil || d.client.ReadyState() != webrtc.DataChannelStateOpen {
		return false
	}
	for len(d.outbox) > 0 && d.client.BufferedAmount() < 2048 {
		if err := d.client.SendText(d.outbox[0]); err != nil {
			return false
		}
		d.outbox = d.outbox[1:]
	}
	return true
}

func (s *sessionRecovery) displayMessage(channel *webrtc.DataChannel, command string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.display
	if d == nil || !s.supported {
		return
	}
	if command == "1" && d.client == nil {
		d.client = channel
		d.catalog()
		return
	}
	if d.client != channel {
		return
	}
	if marker, ok := strings.CutPrefix(command, "seen/"); ok {
		if d.marker != "" && d.marker == marker && !d.presented {
			if !d.catalog() {
				s.stop()
				return
			}
			d.presented = true
			s.finishPresentation()
		}
		return
	}
	name, ok := strings.CutPrefix(command, "set/")
	if !ok || d.stopCapture == nil || !d.ready || !d.started.IsZero() || !s.connected || !s.suspended.IsZero() {
		return
	}
	for i, display := range d.displays {
		if display.name != name || i == d.active {
			continue
		}
		if !s.pauseDisplay("display/wait", now) {
			return
		}
		d.pending = i
		d.stopCapture()
		return
	}
}

func (s *sessionRecovery) playDisplays(ctx context.Context, makeSource func(string) mediaSource,
	write func(media.Sample) (uint32, error), firstFrame func()) error {
	d := s.display
	for ctx.Err() == nil {
		s.mu.Lock()
		if d.pending >= 0 {
			d.active, d.pending = d.pending, -1
		}
		display := d.displays[d.active]
		reopening := d.reopening
		capture, stop := context.WithCancel(ctx)
		d.stopCapture = stop
		s.mu.Unlock()
		s.input.setDisplay(display)
		if reopening && d.list != nil {
			for {
				found := false
				for _, present := range d.list(capture) {
					if present.name != display.name {
						continue
					}
					if present.bounds != display.bounds {
						stop()
						return errors.New("display geometry changed while recovering capture; reconnect to verify the new screen")
					}
					found = true
					break
				}
				if found {
					break
				}
				// The existing display deadline still applies while a driver
				// resets. Do not start the encoder with an unverified monitor.
				select {
				case <-capture.Done():
					stop()
					return capture.Err()
				case <-time.After(400 * time.Millisecond):
				}
			}
		}
		first := true
		boundaryPending := false
		var lastFrame videoFrameInfo
		err := makeSource(display.name)(capture, func(sample media.Sample) error {
			frame, hasSize := sample.Metadata.(videoFrameInfo)
			resized := hasSize && frame.width != 0 && lastFrame.width != 0 &&
				(frame.width != lastFrame.width || frame.height != lastFrame.height)
			lastFrame = frame
			if resized {
				s.mu.Lock()
				needsAcknowledgement := d.client != nil || s.controls != nil
				if d.pending >= 0 || (needsAcknowledgement && !s.pauseDisplay("display/resize", time.Now())) {
					s.mu.Unlock()
					return context.Canceled
				}
				s.mu.Unlock()
				boundaryPending = true
			}
			stamp, err := write(sample)
			if err == errSkipVideo {
				return nil
			}
			if err != nil || (!first && !boundaryPending) {
				return err
			}
			boundaryPending = false
			s.mu.Lock()
			if d.started.IsZero() {
				d.ready = true
				d.catalog()
			} else if d.pending < 0 {
				d.ready = true
				if d.client == nil && s.controls == nil {
					d.started, d.reopening = time.Time{}, false
				} else {
					d.marker = fmt.Sprintf("%08x", stamp)
					if !d.send("display/frame/" + d.marker) {
						s.stop()
					}
				}
			}
			s.mu.Unlock()
			if first {
				first = false
				firstFrame()
			}
			return nil
		})
		stop()
		s.mu.Lock()
		switching := d.pending >= 0
		d.stopCapture = nil
		s.mu.Unlock()
		if switching {
			continue
		}
		if !errors.Is(err, errCaptureUnavailable) || !s.reopenCapture() {
			return err
		}
		timer := time.NewTimer(400 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

// The session lock serializes a new frame boundary with input synchronization.
func (s *sessionRecovery) pauseDisplay(message string, now time.Time) bool {
	d := s.display
	if s.input.suspend() != nil || !d.send(message) {
		s.stop()
		return false
	}
	if s.controls != nil {
		s.send(s.controls, "paused")
	}
	s.pendingSync, d.marker, d.ready, d.presented = "", "", false, false
	if d.started.IsZero() {
		d.started = now
	}
	return true
}

func (s *sessionRecovery) finishPresentation() {
	d := s.display
	if d.presented && len(d.outbox) == 0 {
		d.marker, d.started, d.reopening, d.presented = "", time.Time{}, false, false
		if s.suspended.IsZero() && s.connected {
			s.syncInput()
		}
	}
}

func (s *sessionRecovery) reopenCapture() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.display
	if s.ctx.Err() != nil || (d.client == nil && s.controls != nil) {
		return false
	}
	if d.started.IsZero() {
		d.started = time.Now()
	}
	if s.input.suspend() != nil {
		return false
	}
	if !d.reopening {
		if d.client != nil {
			if !d.send("display/wait") {
				return false
			}
			d.send("display/recover")
		}
		if s.controls != nil {
			s.send(s.controls, "paused")
		}
	}
	s.pendingSync = ""
	d.marker, d.ready, d.reopening, d.presented = "", false, true, false
	return true
}

func desktopAxis(point uint16, origin, pixels, minimum, span int32) int32 {
	offset := int64(origin-minimum) + (int64(point)*int64(pixels-1)+32767)/65535
	return int32(min(int64(65535), (offset*65536+32768)/int64(span)))
}
