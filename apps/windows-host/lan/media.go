package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

const (
	frameDuration          = time.Second / 30
	maxFrameBytes          = 1024 * 1024
	captureUnavailableExit = 42
)

var errCaptureUnavailable = errors.New("desktop capture temporarily unavailable")

type mediaSource func(context.Context, func(media.Sample) error) error
type videoEncoder func(videoModes, *videoQuality, func(string) bool) mediaSource
type videoFrameInfo struct {
	gap                       time.Duration
	resolution, width, height uint32
	encoderTimed              bool
}

type sessionSources struct {
	maintenance               *updateMaintenance
	clipboard                 *desktopClipboard
	files                     *desktopFiles
	video, audio, routedAudio mediaSource
	encoder                   videoEncoder
	displayEncoder            func(string) videoEncoder
	displays                  func(context.Context) []captureDisplay
	rememberedAccess          string
}

func processSource(executable string, diagnostics io.Writer, read func(io.Reader, func(media.Sample) error) error,
	args ...string) mediaSource {
	return processMedia(executable, diagnostics, false, 0, func(input io.Reader, _ io.Writer, write func(media.Sample) error) error {
		return read(input, write)
	}, args...)
}

func processEncoder(executable string, diagnostics io.Writer, options ...string) videoEncoder {
	return func(offered videoModes, quality *videoQuality, status func(string) bool) mediaSource {
		return processMedia(executable, diagnostics, true, offered, func(input io.Reader, commands io.Writer, write func(media.Sample) error) error {
			if offered&videoIndependent != 0 && quality.initialLow() {
				if _, err := io.WriteString(commands, "AFK"); err != nil {
					return err
				}
			}
			requested, requestedRate, requestedResolution := qualityHigh, qualityHigh, 2
			sentStatus, sentResolution := "", ""
			var sentRevision uint64
			idlePacing := true
			return readVideoFrames(input, offered, func(sample media.Sample, applied, appliedRate int, modes videoModes) error {
				if err := write(sample); err != nil {
					return err
				}
				if applied < 0 {
					return nil
				}
				var storage [5]byte
				command := storage[:0]
				var pendingStatus string
				var revision uint64
				var automatic bool
				var resolutionStatus string
				if appliedRate >= 0 {
					var rate, fps int
					pendingStatus, rate, fps, revision, automatic = quality.settingsFrame(applied, appliedRate, modes)
					if rate != requestedRate {
						command = append(command, byte('A'+rate))
						requestedRate = rate
					}
					if fps != requested {
						command = append(command, byte('F'+fps))
						requested = fps
					}
				} else {
					var target int
					pendingStatus, target, revision, automatic = quality.frame(applied, modes)
					if target != requested {
						command = append(command, byte('0'+target))
						requested = target
					}
				}
				if modes&videoResize != 0 {
					var resolution int
					resolutionStatus, resolution = quality.resolutionFrame(sample.Metadata.(videoFrameInfo), sample.Duration)
					if resolution != requestedResolution {
						command = append(command, byte('K'+resolution))
						requestedResolution = resolution
					}
				} else if offered&videoResize != 0 {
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
				if quality.takeKeyframe(time.Now()) {
					command = append(command, 'i')
				}
				if len(command) > 0 {
					if _, err := commands.Write(command); err != nil {
						return fmt.Errorf("send encoder command: %w", err)
					}
				}
				if (pendingStatus != sentStatus || revision != sentRevision) && status(pendingStatus) {
					sentStatus, sentRevision = pendingStatus, revision
				}
				if resolutionStatus != sentResolution && status(resolutionStatus) {
					sentResolution = resolutionStatus
				}
				return nil
			})
		}, options...)
	}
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

func processMedia(executable string, diagnostics io.Writer, commands bool, modes videoModes,
	read func(io.Reader, io.Writer, func(media.Sample) error) error, args ...string) mediaSource {
	return func(ctx context.Context, write func(media.Sample) error) error {
		childCtx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		process := exec.CommandContext(childCtx, executable, args...)
		process.Stderr = diagnostics
		stream, err := process.StdoutPipe()
		if err != nil {
			return err
		}
		defer stream.Close()
		var input io.WriteCloser
		if commands {
			highRefresh, fullHD := "0", "0"
			if modes&videoHighRefresh != 0 {
				highRefresh = "1"
			}
			if modes&videoFullHD != 0 {
				fullHD = "1"
			}
			process.Env = append(process.Environ(), "ROMATE_VIDEO_HFR="+highRefresh, "ROMATE_VIDEO_FHD="+fullHD, "ROMATE_VIDEO_IDLE=1")
			if modes&videoEmbeddedCursor != 0 {
				process.Env = append(process.Env, "ROMATE_VIDEO_CURSOR=1")
			} else {
				process.Env = append(process.Env, "ROMATE_VIDEO_CURSOR=0")
			}
			if modes&videoIndependent != 0 {
				process.Env = append(process.Env, "ROMATE_VIDEO_SETTINGS=1")
			} else {
				process.Env = append(process.Env, "ROMATE_VIDEO_SETTINGS=0")
			}
			uhd := "0"
			if modes&videoUltraHD != 0 {
				uhd = "1"
			}
			process.Env = append(process.Env, "ROMATE_VIDEO_UHD="+uhd)
			quadHD, ultraHD60 := "0", "0"
			if modes&videoQuadHD != 0 {
				quadHD = "1"
			}
			if modes&videoUltraHD60 != 0 {
				ultraHD60 = "1"
			}
			process.Env = append(process.Env, "ROMATE_VIDEO_QHD="+quadHD, "ROMATE_VIDEO_UHD60="+ultraHD60)
			uhd120 := "0"
			if modes&videoUltraHD120 != 0 {
				uhd120 = "1"
			}
			process.Env = append(process.Env, "ROMATE_VIDEO_UHD120="+uhd120)
			qhd1600 := "0"
			if modes&videoQHD1600 != 0 {
				qhd1600 = "1"
			}
			process.Env = append(process.Env, "ROMATE_VIDEO_QHD1600="+qhd1600)
			if modes&videoResize != 0 {
				process.Env = append(process.Env, "ROMATE_VIDEO_RESOLUTION=1")
			} else {
				process.Env = append(process.Env, "ROMATE_VIDEO_RESOLUTION=0")
			}
			input, err = process.StdinPipe()
			if err != nil {
				return err
			}
			defer input.Close()
		}
		if err := process.Start(); err != nil {
			return err
		}
		deliver := write
		if commands {
			var disarm func()
			deliver, disarm = watchCapture(childCtx, stop, write)
			defer disarm()
		}
		readErr := read(stream, input, deliver)
		stop(nil)
		waitErr := process.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(context.Cause(childCtx), errCaptureUnavailable) {
			return errCaptureUnavailable
		}
		var exited *exec.ExitError
		if commands && errors.Is(readErr, io.EOF) && errors.As(waitErr, &exited) && exited.ExitCode() == captureUnavailableExit {
			return errCaptureUnavailable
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
		independent := version == "RMA6" || version == "RMA7"
		if modes & ^(videoFullHD|videoHighRefresh|videoQuadHD|videoUltraHD|videoUltraHD60|videoUltraHD120) != 0 ||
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
		if offered&videoQHD1600 != 0 {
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
	var fields [28]byte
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
		headerSize = len(fields)
	}
	first := true
	for {
		if _, err := io.ReadFull(input, fields[:headerSize]); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint32(fields[:4])
		if size == 0 || size > maxFrameBytes {
			return errors.New("invalid H.264 access-unit length")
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
			if !modes.supports(rate) {
				return errors.New("invalid encoder bitrate tier")
			}
			appliedRate = int(rate)
		}
		if version == "RMA7" {
			picture.resolution = binary.LittleEndian.Uint32(fields[16:20])
			picture.width = binary.LittleEndian.Uint32(fields[20:24])
			picture.height = binary.LittleEndian.Uint32(fields[24:28])
			if !picture.matches(width, height) {
				return errors.New("invalid encoder resolution")
			}
		}
		if picture.gap != 0 || picture.encoderTimed || version == "RMA7" {
			sample.Metadata = picture
		}
		sample.Data = make([]byte, size)
		if _, err := io.ReadFull(input, sample.Data); err != nil {
			return fmt.Errorf("read H.264 access unit: %w", err)
		}
		if err := write(sample, applied, appliedRate, modes); err != nil {
			return err
		}
		first = false
	}
}

func (frame videoFrameInfo) matches(width, height uint32) bool {
	if frame.resolution > 2 || frame.width < 2 || frame.height < 2 {
		return false
	}
	switch frame.resolution {
	case 0:
		width, height = (width/2)&^1, (height/2)&^1
	case 1:
		width, height = (width*2/3)&^1, (height*2/3)&^1
	}
	return frame.width == width && frame.height == height
}
