package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

const (
	frameDuration          = time.Second / 30
	maxFrameBytes          = 1024 * 1024
	captureUnavailableExit = 42
	nvencFailureExit       = 43
	mfHardwareFailureExit  = 44
	desktopTimeoutExit     = 45
)

var errCaptureUnavailable = errors.New("desktop capture temporarily unavailable")
var errEncoderCommand = errors.New("send encoder command")

type mediaSource func(context.Context, func(media.Sample) error) error
type videoEncoder func(videoModes, *videoQuality, func(string) bool) mediaSource
type videoFrameInfo struct {
	gap                       time.Duration
	captureTick               uint64
	resolution, width, height uint32
	encoderTimed              bool
	colorCap, colorActive     bool
	av1Cap, av1Active         bool
	hevcCap, hevcActive       bool
}

type sessionSources struct {
	proxy                     string
	maintenance               *updateMaintenance
	clipboard                 *desktopClipboard
	files                     *desktopFiles
	video, audio, routedAudio mediaSource
	encoder                   videoEncoder
	displayEncoder            func(string) videoEncoder
	prepareEncoder            func(context.Context, context.Context, *videoQuality, videoModes, string)
	preview                   previewSource
	displays                  func(context.Context) []captureDisplay
	rememberedAccess          string
	adminCode                 string
}

func processSource(executable string, diagnostics io.Writer, read func(io.Reader, func(media.Sample) error) error,
	args ...string) mediaSource {
	return processMedia(executable, diagnostics, nil, 0, func(input io.Reader, _ io.Writer, write func(media.Sample) error) error {
		return read(input, write)
	}, args...)
}

func processEncoder(executable string, diagnostics io.Writer, options ...string) videoEncoder {
	return func(offered videoModes, quality *videoQuality, status func(string) bool) mediaSource {
		if offered&videoResize != 0 {
			offered |= videoCompact
		}
		return processMedia(executable, diagnostics, quality, offered, func(input io.Reader, commands io.Writer, write func(media.Sample) error) error {
			if offered&videoIndependent != 0 {
				w := quality.attachEncoder(commands)
				defer quality.detachEncoder(w)
				commands = w
			}
			if offered&videoIndependent != 0 && quality.initialLow() {
				if _, err := io.WriteString(commands, "AFK"); err != nil {
					return fmt.Errorf("%w: %w", errEncoderCommand, err)
				}
			}
			requested, requestedRate, requestedResolution := qualityHigh, qualityHigh, 2
			sentStatus, sentResolution, sentLimit, sentGuard := "", "", "", ""
			var requestedLimit byte
			var requestedWide int
			var sentRevision, sentSizeRevision uint64
			idlePacing := true
			stable := false
			return readVideoFrames(input, offered, func(sample media.Sample, applied, appliedRate int, modes videoModes) error {
				if err := write(sample); err != nil {
					return err
				}
				if applied < 0 {
					return nil
				}
				var storage [8]byte
				command := storage[:0]
				var pendingStatus string
				var revision uint64
				var automatic bool
				var resolutionStatus string
				var resize *guardedResize
				if appliedRate >= 0 {
					frame, _ := sample.Metadata.(videoFrameInfo)
					p := quality.planEncoder(frame, sample.Duration, len(sample.Data), applied, appliedRate,
						modes, requestedResolution, time.Now())
					pendingStatus, resolutionStatus = p.settings, p.dimensions
					revision, automatic = p.revision, p.automatic
					if p.rate != requestedRate {
						command = append(command, byte('A'+p.rate))
						requestedRate = p.rate
					}
					if p.fps != requested {
						cadence := byte('F' + p.fps)
						if p.fps == quality144 {
							cadence = 'P' // K through N belong to resolution
						}
						command = append(command, cadence)
						requested = p.fps
					}
					if p.wide != requestedWide || (p.wide == 0 && p.limit != requestedLimit) {
						command = appendCeiling(command, p.limit, p.wide)
						requestedLimit, requestedWide = p.limit, p.wide
					}
					if modes&videoResize != 0 && p.size != requestedResolution {
						command = append(command, byte('K'+p.size))
						requestedResolution, resize = p.size, p.resize
					}
				} else {
					var target int
					pendingStatus, target, revision, automatic = quality.frame(applied, modes)
					if target != requested {
						command = append(command, byte('0'+target))
						requested = target
					}
				}
				if modes&videoResize == 0 && offered&videoResize != 0 {
					resolutionStatus = "quality/resolution/off"
				}
				if automatic != idlePacing {
					pacing := byte('v')
					if automatic {
						pacing = 's'
					}
					command = append(command, pacing)
					idlePacing = automatic
				}
				now := time.Now()
				if steady := modes&videoIndependent != 0 && quality.stableVideo(now); steady != stable {
					period := byte('r')
					if steady {
						period = 'g'
					}
					command = append(command, period)
					stable = steady
				}
				if quality.takeKeyframe(now) {
					command = append(command, 'i')
				}
				if len(command) > 0 {
					if n, err := commands.Write(command); err != nil {
						return fmt.Errorf("%w: %w", errEncoderCommand, err)
					} else if n != len(command) {
						return fmt.Errorf("%w: %w", errEncoderCommand, io.ErrShortWrite)
					}
					quality.issuedResize(resize)
				}
				if (pendingStatus != sentStatus || revision != sentRevision) && status(pendingStatus) {
					sentStatus, sentRevision = pendingStatus, revision
				}
				if (resolutionStatus != sentResolution || resolutionStatus != "" && revision != sentSizeRevision) &&
					status(resolutionStatus) {
					sentResolution, sentSizeRevision = resolutionStatus, revision
				}
				if offered&videoIndependent != 0 {
					if value := quality.limitStatus(); value != sentLimit && status(value) {
						sentLimit = value
					}
					if value := quality.guardStatus(); value != sentGuard && status(value) {
						sentGuard = value
					}
				}
				return nil
			})
		}, options...)
	}
}

// An unchanged desktop emits only one picture every 250 ms. The serial
// writer must still plan and acknowledge a profile against a real frame.
// Let it request that frame without a second producer of profile bytes.
type encoderCommands struct {
	writeMu sync.Mutex
	pipe    io.Writer

	// Protected by videoQuality.mu. Only the current capture owns a timer.
	automatic bool
	pending   *time.Timer
}

func (w *encoderCommands) Write(p []byte) (int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return w.pipe.Write(p)
}

func (q *videoQuality) attachEncoder(pipe io.Writer) *encoderCommands {
	q.mu.Lock()
	defer q.mu.Unlock()
	w := &encoderCommands{pipe: pipe}
	q.commands = w
	return w
}

func (q *videoQuality) detachEncoder(w *encoderCommands) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.commands == w {
		q.commands = nil
	}
	w.onFrame(false)
}

func (w *encoderCommands) onFrame(automatic bool) {
	if w == nil {
		return
	}
	w.automatic = automatic
	if w.pending != nil {
		w.pending.Stop()
		w.pending = nil
	}
}

// Caller holds q.mu. A prompt frame cancels the wake. Coalesce edits
// until the next frame even when a driver stops reading its command pipe.
func (q *videoQuality) wakeEncoder() {
	w := q.commands
	if w == nil || !w.automatic || w.pending != nil {
		return
	}
	var pending *time.Timer
	pending = time.AfterFunc(20*time.Millisecond, func() {
		// Never queue hints behind a stalled pipe or split a wide-rate
		// command. A writer already in flight is handling a real frame.
		if !w.writeMu.TryLock() {
			return
		}
		defer w.writeMu.Unlock()
		q.mu.Lock()
		current := q.commands == w && w.pending == pending
		q.mu.Unlock()
		if current {
			// A hint only. An old encoder ignores it. The normal writer and
			// watchdog retain responsibility for pipe and driver failures.
			_, _ = w.pipe.Write([]byte{'w'})
		}
	})
	w.pending = pending
}

func watchCapture(ctx context.Context, stop context.CancelCauseFunc, write func(media.Sample) error) (func(media.Sample) error, func()) {
	// Allow encoder initialization and DXGI's five-second first-picture wait.
	// After startup even idle desktops deliver a complete frame every 250 ms.
	timer := time.AfterFunc(8*time.Second, func() { stop(errCaptureUnavailable) })
	deliver := func(sample media.Sample) error {
		// A slow transport is not a capture failure. Never reset an expired timer.
		if !timer.Stop() {
			return errCaptureUnavailable
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := write(sample); err != nil {
			return err
		}
		timer.Reset(5 * time.Second)
		return nil
	}
	return deliver, func() { timer.Stop() }
}

type mediaProcess struct {
	ctx     context.Context
	stop    context.CancelCauseFunc
	process *exec.Cmd
	stream  io.ReadCloser
	input   io.WriteCloser
}

func (p *mediaProcess) close() {
	p.stop(nil)
	if p.input != nil {
		p.input.Close()
	}
	p.stream.Close()
	if p.process.Process != nil && p.process.ProcessState == nil {
		_ = p.process.Wait()
	}
}

func launchMedia(ctx context.Context, executable string, diagnostics io.Writer, quality *videoQuality,
	modes videoModes, args ...string) (*mediaProcess, error) {
	childCtx, stop := context.WithCancelCause(ctx)
	process := exec.CommandContext(childCtx, executable, args...)
	process.Stderr = diagnostics
	stream, err := process.StdoutPipe()
	if err != nil {
		stop(nil)
		return nil, err
	}
	child := &mediaProcess{ctx: childCtx, stop: stop, process: process, stream: stream}
	var input io.WriteCloser
	commands := quality != nil
	if commands {
		highRefresh, fullHD := "0", "0"
		if modes&videoHighRefresh != 0 {
			highRefresh = "1"
		}
		if modes&videoFullHD != 0 {
			fullHD = "1"
		}
		process.Env = append(process.Environ(), "REMOTE_VIDEO_HFR="+highRefresh, "REMOTE_VIDEO_FHD="+fullHD, "REMOTE_VIDEO_IDLE=1")
		switch {
		case quality.forceGDI:
			process.Env = append(process.Env, "REMOTE_VIDEO_GDI=1")
		case quality.failedBackend == nvencFailureExit:
			process.Env = append(process.Env, "REMOTE_VIDEO_MF=1")
		case quality.failedBackend == mfHardwareFailureExit:
			process.Env = append(process.Env, "REMOTE_VIDEO_SOFTWARE=1")
		}
		if modes&videoEmbeddedCursor != 0 {
			process.Env = append(process.Env, "REMOTE_VIDEO_CURSOR=1")
		} else {
			process.Env = append(process.Env, "REMOTE_VIDEO_CURSOR=0")
		}
		if modes&videoIndependent != 0 {
			process.Env = append(process.Env, "REMOTE_VIDEO_SETTINGS=1")
		} else {
			process.Env = append(process.Env, "REMOTE_VIDEO_SETTINGS=0")
		}
		uhd := "0"
		if modes&videoUltraHD != 0 {
			uhd = "1"
		}
		process.Env = append(process.Env, "REMOTE_VIDEO_UHD="+uhd)
		quadHD, ultraHD60 := "0", "0"
		if modes&videoQuadHD != 0 {
			quadHD = "1"
		}
		if modes&videoUltraHD60 != 0 {
			ultraHD60 = "1"
		}
		process.Env = append(process.Env, "REMOTE_VIDEO_QHD="+quadHD, "REMOTE_VIDEO_UHD60="+ultraHD60)
		uhd120 := "0"
		if modes&videoUltraHD120 != 0 {
			uhd120 = "1"
		}
		process.Env = append(process.Env, "REMOTE_VIDEO_UHD120="+uhd120)
		qhd1600 := "0"
		if modes&videoQHD1600 != 0 {
			qhd1600 = "1"
		}
		process.Env = append(process.Env, "REMOTE_VIDEO_QHD1600="+qhd1600)
		qhd120, qhd1600At120 := "0", "0"
		if modes&videoQuadHD120 != 0 {
			qhd120 = "1"
		}
		if modes&videoQHD1600At120 != 0 {
			qhd1600At120 = "1"
		}
		process.Env = append(process.Env, "REMOTE_VIDEO_QHD120="+qhd120, "REMOTE_VIDEO_QHD1600_120="+qhd1600At120)
		for _, mode := range []struct {
			name string
			flag videoModes
		}{
			{"HFR144", video144}, {"QHD144", videoQuadHD144}, {"QHD1600_144", videoQHD1600At144}, {"UHD144", videoUltraHD144},
			{"COLOR_CAP", videoColorCap}, {"COLOR", videoColorActive},
			{"AV1_CAP", videoAV1Cap}, {"AV1", videoAV1Active}, {"AV1_LARGE", videoAV1Large},
			{"HEVC_CAP", videoHEVCCap}, {"HEVC", videoHEVCActive}, {"HEVC_LARGE", videoHEVCLarge},
			{"WIDE_RATE", videoWideRate},
			{"CAPTURE_CLOCK", videoCaptureClock},
		} {
			value := "0"
			if modes&mode.flag != 0 {
				value = "1"
			}
			process.Env = append(process.Env, "REMOTE_VIDEO_"+mode.name+"="+value)
		}
		if modes&videoResize != 0 {
			process.Env = append(process.Env, "REMOTE_VIDEO_RESOLUTION=1", "REMOTE_VIDEO_COMPACT=1")
		} else {
			process.Env = append(process.Env, "REMOTE_VIDEO_RESOLUTION=0", "REMOTE_VIDEO_COMPACT=0")
		}
		input, err = process.StdinPipe()
		if err != nil {
			child.close()
			return nil, err
		}
		child.input = input
	}
	if err := process.Start(); err != nil {
		child.close()
		return nil, err
	}
	return child, nil
}

func processMedia(executable string, diagnostics io.Writer, quality *videoQuality, modes videoModes,
	read func(io.Reader, io.Writer, func(media.Sample) error) error, args ...string) mediaSource {
	return func(ctx context.Context, write func(media.Sample) error) error {
		commands := quality != nil
		child := quality.takePrepared(executable, modes, args)
		if child == nil {
			var err error
			child, err = launchMedia(ctx, executable, diagnostics, quality, modes, args...)
			if err != nil {
				return err
			}
		} else {
			// The prepared child's original parent covers the whole session.
			// The selected display has its own, shorter capture lifetime.
			cancel := context.AfterFunc(ctx, func() { child.stop(nil) })
			defer cancel()
			if ctx.Err() != nil || !child.startCapture(modes) {
				child.close()
				return errCaptureUnavailable
			}
		}
		defer child.close()
		childCtx, stop := child.ctx, child.stop
		process, stream, input := child.process, child.stream, child.input
		deliver := write
		started := false
		if commands {
			var disarm func()
			deliver, disarm = watchCapture(childCtx, stop, func(sample media.Sample) error {
				started = true
				return write(sample)
			})
			defer disarm()
		}
		readErr := read(stream, input, deliver)
		pipeEnded := errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) ||
			errors.Is(readErr, errEncoderCommand)
		if commands && pipeEnded {
			// Either encoder pipe can close before the driver has unwound.
			// Killing here would replace the reason for exit with status 1.
			input.Close()
			grace := time.AfterFunc(500*time.Millisecond, func() { stop(nil) })
			defer grace.Stop()
		} else {
			stop(nil)
		}
		waitErr := process.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if modes&(videoColorActive|videoAV1Active|videoHEVCActive) != 0 && (pipeEnded || errors.Is(context.Cause(childCtx), errCaptureUnavailable)) {
			// Let the display controller retry the compatible encoder on the
			// same adapter before moving down to a different hardware backend.
			return errCaptureUnavailable
		}
		if errors.Is(context.Cause(childCtx), errCaptureUnavailable) {
			// A hung driver cannot provide an exit code. Retry an established
			// stream once, but don't loop through the same blocked initialization.
			now := time.Now()
			if !started || now.Sub(quality.lastHang) < time.Minute {
				quality.forceGDI = true
				quality.startConservatively()
			}
			quality.lastHang = now
			return errCaptureUnavailable
		}
		var exited *exec.ExitError
		if commands && pipeEnded && errors.As(waitErr, &exited) {
			switch code := exited.ExitCode(); code {
			case captureUnavailableExit:
				return errCaptureUnavailable
			case desktopTimeoutExit:
				if !started && !quality.forceGDI {
					quality.forceGDI = true
					quality.startConservatively()
					return errCaptureUnavailable
				}
			case nvencFailureExit, mfHardwareFailureExit:
				// Only move down the ladder. A new session gets a fresh probe.
				if code > quality.failedBackend {
					quality.failedBackend = code
					quality.startConservatively()
					return errCaptureUnavailable
				}
			}
		}
		if errors.Is(readErr, io.EOF) && waitErr != nil {
			return fmt.Errorf("encoder process exited: %w", waitErr)
		}
		return readErr
	}
}

// 先验证管道头和访问单元长度，再为来自编码器的 Annex B 帧分配空间。
func readVideo(input io.Reader, write func(media.Sample) error) error {
	return readVideoFrames(input, 0, func(sample media.Sample, _, _ int, _ videoModes) error { return write(sample) })
}

func readVideoFrames(input io.Reader, offered videoModes, write func(media.Sample, int, int, videoModes) error) error {
	var header [12]byte
	if _, err := io.ReadFull(input, header[:]); err != nil {
		return fmt.Errorf("read media header: %w", err)
	}
	width := binary.LittleEndian.Uint32(header[4:8])
	height := binary.LittleEndian.Uint32(header[8:12])
	version := string(header[:4])
	var modes videoModes
	maxWidth, maxHeight := uint32(1280), uint32(720)
	switch version {
	case "RMA1", "RMA2":
	case "RMA3":
		modes = videoHighRefresh
	case "RMA4", "RMA5", "RMA6", "RMA7":
		var options [4]byte
		if _, err := io.ReadFull(input, options[:]); err != nil {
			return fmt.Errorf("read media capabilities: %w", err)
		}
		modes = videoModes(binary.LittleEndian.Uint32(options[:]))
		large := modes & (videoQuadHD | videoUltraHD)
		compactSource := large != 0 && (width >= 2400 || height >= 1400) ||
			modes&videoFullHD != 0 && width >= 1800 && height >= 1000
		independent := version == "RMA6" || version == "RMA7"
		const known = videoFullHD | videoHighRefresh | videoQuadHD | videoQuadHD120 | videoUltraHD | videoUltraHD60 |
			videoUltraHD120 | videoCompact | video144 | videoColorCap | videoColorActive | videoWideRate |
			videoAV1Cap | videoAV1Active | videoHEVCCap | videoHEVCActive | videoCaptureClock
		mainActive := modes & (videoAV1Active | videoHEVCActive)
		if modes & ^known != 0 ||
			(modes&videoCaptureClock != 0 && version != "RMA7") ||
			(modes&(videoAV1Cap|videoHEVCCap) != 0 && (version != "RMA7" || large == 0 && modes&videoFullHD == 0)) ||
			(large != 0 && modes&videoAV1Cap != 0 && offered&videoAV1Large == 0) ||
			(large != 0 && modes&videoHEVCCap != 0 && offered&videoHEVCLarge == 0) ||
			(modes&videoAV1Active != 0 && modes&videoAV1Cap == 0) ||
			(modes&videoHEVCActive != 0 && modes&videoHEVCCap == 0) ||
			mainActive == videoAV1Active|videoHEVCActive ||
			(mainActive != 0 && modes&(videoColorActive|videoWideRate|video144|videoHighRefresh|videoQuadHD120|videoUltraHD120) != 0) ||
			(modes&videoWideRate != 0 && (version != "RMA7" || large == 0 && modes&videoHighRefresh == 0)) ||
			(modes&videoColorCap != 0 && (version != "RMA7" || modes&(videoFullHD|videoQuadHD|videoUltraHD) == 0)) ||
			(modes&videoColorActive != 0 && (modes&videoColorCap == 0 || modes&(videoUltraHD|video144) == videoUltraHD|video144)) ||
			(modes&video144 != 0 && (!independent || !modes.allows144(offered, height))) ||
			(modes&videoCompact != 0 && (version != "RMA7" || !compactSource)) ||
			(modes&videoQuadHD120 != 0 && modes&videoQuadHD == 0) ||
			(modes&videoUltraHD120 != 0 && modes&videoUltraHD60 == 0) ||
			(large != 0 && (!independent || large == videoQuadHD|videoUltraHD || modes&(videoFullHD|videoHighRefresh) != 0)) ||
			(modes&videoUltraHD60 != 0 && modes&videoUltraHD == 0) {
			return errors.New("invalid encoder capability flags")
		}
		if independent {
			modes |= videoIndependent
		}
		if version == "RMA7" {
			modes |= videoResize
		}
		if version == "RMA4" && modes&videoFullHD == 0 {
			return errors.New("invalid full HD media header")
		}
	default:
		return errors.New("invalid media header")
	}
	if modes & ^offered != 0 {
		return errors.New("media header exceeds receiver capability")
	}
	if modes&(videoFullHD|videoHighRefresh) != 0 {
		maxWidth, maxHeight = 1920, 1080
	}
	if modes&videoQuadHD != 0 {
		maxWidth, maxHeight = 2560, 1440
		if offered&videoQHD1600 != 0 && (modes&videoQuadHD120 == 0 || offered&videoQHD1600At120 != 0) {
			maxHeight = 1600
		}
	}
	if modes&videoUltraHD != 0 {
		maxWidth, maxHeight = 3840, 2160
	}
	if width < 2 || width > maxWidth ||
		width%2 != 0 || height < 2 || height > maxHeight || height%2 != 0 {
		return errors.New("invalid media header")
	}
	var fields [36]byte
	headerSize := 4
	if version != "RMA1" {
		headerSize = 8
	}
	if version == "RMA5" {
		headerSize = 12
	}
	if version == "RMA6" {
		headerSize = 16
	}
	if version == "RMA7" {
		headerSize = 28
		if modes&videoCaptureClock != 0 {
			headerSize += 8
		}
	}
	first := true
	for {
		if _, err := io.ReadFull(input, fields[:headerSize]); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint32(fields[:4])
		if size == 0 || size > maxFrameBytes {
			return errors.New("invalid encoded access-unit length")
		}
		applied, duration := -1, frameDuration
		if version != "RMA1" {
			tier := binary.LittleEndian.Uint32(fields[4:8])
			if !modes.supports(tier) {
				return errors.New("invalid encoder quality tier")
			}
			applied = int(tier)
			duration = time.Second / time.Duration(qualityFPS[applied])
		}
		sample := media.Sample{Duration: duration}
		var picture videoFrameInfo
		if headerSize >= 12 {
			gap := binary.LittleEndian.Uint32(fields[8:12])
			if gap > 10_000_000 {
				return errors.New("invalid encoder idle gap")
			}
			picture.gap = time.Duration(gap) * time.Microsecond
		}
		appliedRate := -1
		if headerSize >= 16 {
			// RMA6/7 account for pipe backpressure in the encoder clock. Only
			// the first picture needs the host to bridge a capture restart.
			picture.encoderTimed = !first
			rate := binary.LittleEndian.Uint32(fields[12:16])
			if rate > quality60 || !modes.supports(rate) {
				return errors.New("invalid encoder bitrate tier")
			}
			appliedRate = int(rate)
		}
		if version == "RMA7" {
			picture.colorCap, picture.colorActive = modes&videoColorCap != 0, modes&videoColorActive != 0
			picture.av1Cap, picture.av1Active = modes&videoAV1Cap != 0, modes&videoAV1Active != 0
			picture.hevcCap, picture.hevcActive = modes&videoHEVCCap != 0, modes&videoHEVCActive != 0
			picture.resolution = binary.LittleEndian.Uint32(fields[16:20])
			picture.width = binary.LittleEndian.Uint32(fields[20:24])
			picture.height = binary.LittleEndian.Uint32(fields[24:28])
			if modes&videoCaptureClock != 0 {
				picture.captureTick = binary.LittleEndian.Uint64(fields[28:36])
			}
			if picture.resolution == 3 && modes&videoCompact == 0 || !picture.matches(width, height) {
				return errors.New("invalid encoder resolution")
			}
		}
		if picture.gap != 0 || picture.encoderTimed || version == "RMA7" {
			sample.Metadata = picture
		}
		sample.Data = make([]byte, size)
		if _, err := io.ReadFull(input, sample.Data); err != nil {
			return fmt.Errorf("read video access unit: %w", err)
		}
		if err := write(sample, applied, appliedRate, modes); err != nil {
			return err
		}
		first = false
	}
}

func (frame videoFrameInfo) matches(width, height uint32) bool {
	if frame.resolution > 3 || frame.width < 2 || frame.height < 2 {
		return false
	}
	switch frame.resolution {
	case 0:
		width, height = (width/2)&^1, (height/2)&^1
	case 1:
		width, height = (width*2/3)&^1, (height*2/3)&^1
	case 3:
		divisor := uint32(3)
		if width >= 3200 || height >= 1800 {
			divisor = 4
		}
		width, height = (width/divisor)&^1, (height/divisor)&^1
	}
	return frame.width == width && frame.height == height
}
