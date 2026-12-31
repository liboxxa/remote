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
	displays                           []captureDisplay
	list                               func(context.Context) []captureDisplay
	client                             displayChannel
	outbox                             []string
	stopCapture                        context.CancelFunc
	active                             int
	pending                            int
	ready                              bool
	started                            time.Time
	marker                             string
	presented                          bool
	reopening                          bool
	scaleSupported                     bool
	scaleMarker                        string
	scaleAt                            time.Time
	colorCap, colorWanted, colorFailed bool
	colorPublished                     bool
	av1Cap, av1Wanted, av1Failed       bool
	av1Published                       bool
	hevcCap, hevcWanted, hevcFailed    bool
	hevcPublished                      bool
	colorChanged                       time.Time
}

// RMA7 validates each tier against one capture geometry. A pinned size
// also needs an exact guard transition or an issued profile command. A
// new encoder always starts with encoderTimed=false, even at the same size.
func (s *sessionRecovery) canScale(frame, previous videoFrameInfo) bool {
	d := s.display
	if !d.scaleSupported || d.client == nil || !d.ready || !d.started.IsZero() ||
		!s.connected || s.restarting || !s.suspended.IsZero() || s.quality == nil || !frame.encoderTimed ||
		frame.resolution == previous.resolution || d.client.ReadyState() != webrtc.DataChannelStateOpen {
		return false
	}
	s.quality.mu.Lock()
	defer s.quality.mu.Unlock()
	q := s.quality
	r := q.guardScale
	return q.resolution == 'a' || r.selection == q.resolution &&
		r.from == previous.resolution && r.to == frame.resolution
}

func (d *displayState) clearScale() {
	d.scaleMarker, d.scaleAt = "", time.Time{}
}

func (d *displayState) confirmScale(marker string) {
	if marker != "" && marker == d.scaleMarker {
		d.clearScale()
	}
}

func (d *displayState) trackScale(stamp uint32, now time.Time) bool {
	if d.scaleAt.IsZero() {
		d.scaleAt = now
	}
	d.scaleMarker = fmt.Sprintf("%08x", stamp)
	if n := len(d.outbox); n > 0 && strings.HasPrefix(d.outbox[n-1], "display/scale/") {
		d.outbox = d.outbox[:n-1]
	}
	return d.send("display/scale/" + d.scaleMarker)
}

// A stalled decoder must not leave a stale picture interactive. Escalate
// to the ordinary presentation barrier, retaining the original deadline.
func (s *sessionRecovery) checkScale(now time.Time) bool {
	d := s.display
	if d.scaleAt.IsZero() || now.Sub(d.scaleAt) < 2*time.Second {
		return true
	}
	marker := d.scaleMarker
	if !s.pauseDisplay("display/resize", d.scaleAt) {
		return false
	}
	d.marker, d.ready = marker, true
	return d.send("display/frame/" + marker)
}

func (d *displayState) publishFormat(name string, supported, wanted, failed bool, published *bool) bool {
	if !supported && !*published {
		return true
	}
	state := "ready"
	switch {
	case !supported:
		state = "off"
	case failed:
		state = "fallback"
	case wanted:
		state = "active"
	}
	if !d.send("display/" + name + "/" + state) {
		return false
	}
	*published = supported
	return true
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
	if !d.send(message.String()) {
		return false
	}
	if !d.publishFormat("av1", d.av1Cap, d.av1Wanted, d.av1Failed, &d.av1Published) ||
		!d.publishFormat("hevc", d.hevcCap, d.hevcWanted, d.hevcFailed, &d.hevcPublished) {
		return false
	}
	if !d.colorCap {
		// Never send a new command to a legacy controller. Once the
		// switch was shown, revoke it on a less capable capture source.
		return !d.colorPublished || d.send("display/color/off")
	}
	d.colorPublished = true
	if d.colorFailed {
		return d.send("display/color/fallback")
	}
	if d.colorWanted {
		return d.send("display/color/444")
	}
	return d.send("display/color/420")
}

func (d *displayState) send(message string) bool {
	// A new transition supersedes any unsent marker and catalog for the previous picture.
	if message == "display/wait" || message == "display/resize" {
		d.outbox = nil
	}
	if n := len(d.outbox); n == 0 || d.outbox[n-1] != message {
		// Wait, recovery, frame, catalog and three format messages can
		// be queued together on a temporarily congested control channel.
		if n >= 8 {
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

func (s *sessionRecovery) displayMessage(channel *routeStream, command string, now time.Time) {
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
	if command == "scale/1" {
		d.scaleSupported = true
		return
	}
	switch command {
	case "color/444", "color/420", "av1/on", "av1/off", "hevc/on", "hevc/off":
		color, av1, hevc := command == "color/444", command == "av1/on", command == "hevc/on"
		canSwitch := d.colorCap && !d.colorFailed && d.colorWanted != color
		if strings.HasPrefix(command, "av1/") {
			canSwitch = d.av1Cap && !d.av1Failed && d.av1Wanted != av1
		} else if strings.HasPrefix(command, "hevc/") {
			canSwitch = d.hevcCap && !d.hevcFailed && d.hevcWanted != hevc
		}
		if !canSwitch || d.stopCapture == nil ||
			!d.ready || !d.started.IsZero() || !s.connected || !s.suspended.IsZero() ||
			!s.pickerUntil.IsZero() || s.restarting || now.Sub(d.colorChanged) < 2*time.Second {
			if d.ready && d.started.IsZero() {
				d.catalog()
			}
			return
		}
		if s.pauseDisplay("display/wait", now) {
			d.colorWanted, d.av1Wanted, d.hevcWanted = color, av1, hevc
			d.colorChanged, d.pending = now, d.active
			d.stopCapture()
		}
		return
	}
	if marker, ok := strings.CutPrefix(command, "seen/"); ok {
		d.confirmScale(marker)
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
		d.colorFailed = false
		d.av1Failed = false
		d.hevcFailed = false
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
		scalePending := false
		var lastFrame videoFrameInfo
		err := makeSource(display.name)(capture, func(sample media.Sample) error {
			frame, hasSize := sample.Metadata.(videoFrameInfo)
			resized := hasSize && frame.width != 0 && lastFrame.width != 0 &&
				(frame.width != lastFrame.width || frame.height != lastFrame.height)
			if resized {
				s.mu.Lock()
				needsAcknowledgement := d.client != nil || s.controls != nil
				scalePending = s.canScale(frame, lastFrame)
				if d.pending >= 0 || (needsAcknowledgement && !scalePending && !s.pauseDisplay("display/resize", time.Now())) {
					s.mu.Unlock()
					return context.Canceled
				}
				s.mu.Unlock()
				boundaryPending = true
			}
			lastFrame = frame
			stamp, err := write(sample)
			if err == errSkipVideo {
				return nil
			}
			if err != nil || (!first && !boundaryPending) {
				return err
			}
			boundaryPending = false
			s.mu.Lock()
			if first {
				d.colorFailed = d.colorFailed || (d.colorWanted && !frame.colorActive)
				d.colorCap, d.colorWanted = frame.colorCap, frame.colorActive
				d.av1Failed = d.av1Failed || (d.av1Wanted && !frame.av1Active)
				d.av1Cap, d.av1Wanted = frame.av1Cap, frame.av1Active
				d.hevcFailed = d.hevcFailed || (d.hevcWanted && !frame.hevcActive)
				d.hevcCap, d.hevcWanted = frame.hevcCap, frame.hevcActive
			}
			if scalePending && d.started.IsZero() {
				if !d.trackScale(stamp, time.Now()) {
					s.stop()
				}
			} else if d.started.IsZero() {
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
			scalePending = false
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
		if !switching && (d.colorWanted || d.av1Wanted || d.hevcWanted) && ctx.Err() == nil {
			d.fallback()
			err = errCaptureUnavailable
		}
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

func (d *displayState) fallback() {
	d.colorFailed = d.colorFailed || d.colorWanted
	d.av1Failed = d.av1Failed || d.av1Wanted
	d.hevcFailed = d.hevcFailed || d.hevcWanted
	d.colorWanted, d.av1Wanted, d.hevcWanted = false, false, false
}

// If a nominally capable decoder never presents this format, return to
// baseline within the original bounded switch interval. Do not open input
// until the replacement baseline frame is confirmed.
func (s *sessionRecovery) checkColor(now time.Time) bool {
	d := s.display
	if (!d.colorWanted && !d.av1Wanted && !d.hevcWanted) || d.started.IsZero() || now.Sub(d.started) < 3500*time.Millisecond ||
		d.presented || d.stopCapture == nil || d.pending >= 0 {
		return true
	}
	if !s.pauseDisplay("display/wait", now) {
		return false
	}
	d.fallback()
	d.pending = d.active
	d.stopCapture()
	return true
}

// The session lock serializes a new frame boundary with input synchronization.
func (s *sessionRecovery) pauseDisplay(message string, now time.Time) bool {
	d := s.display
	d.clearScale()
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
	d.clearScale()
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
