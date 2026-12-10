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
	frameDuration = time.Second / 30
	maxFrameBytes = 1024 * 1024
)

type mediaSource func(context.Context, func(media.Sample) error) error
type videoEncoder func(videoModes, *videoQuality, func(string) bool) mediaSource
type videoFrameGap time.Duration

type sessionSources struct {
	clipboard      *desktopClipboard
	files          *desktopFiles
	video, audio   mediaSource
	encoder        videoEncoder
	displayEncoder func(string) videoEncoder
	displays       func(context.Context) []captureDisplay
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
			requested, sentStatus := qualityHigh, ""
			var sentRevision uint64
			idlePacing := true
			return readVideoFrames(input, offered, func(sample media.Sample, applied int, modes videoModes) error {
				if err := write(sample); err != nil {
					return err
				}
				if applied < 0 {
					return nil
				}
				pendingStatus, target, revision, automatic := quality.frame(applied, modes)
				var command [3]byte
				length := 0
				if target != requested {
					command[length] = byte('0' + target)
					length++
					requested = target
				}
				if automatic != idlePacing {
					command[length] = 'v'
					if automatic {
						command[length] = 's'
					}
					length++
					idlePacing = automatic
				}
				if quality.takeKeyframe(time.Now()) {
					command[length] = 'i'
					length++
				}
				if length > 0 {
					if _, err := commands.Write(command[:length]); err != nil {
						return fmt.Errorf("send encoder command: %w", err)
					}
				}
				if (pendingStatus != sentStatus || revision != sentRevision) && status(pendingStatus) {
					sentStatus, sentRevision = pendingStatus, revision
				}
				return nil
			})
		}, options...)
	}
}

func processMedia(executable string, diagnostics io.Writer, commands bool, modes videoModes,
	read func(io.Reader, io.Writer, func(media.Sample) error) error, args ...string) mediaSource {
	return func(ctx context.Context, write func(media.Sample) error) error {
		childCtx, stop := context.WithCancel(ctx)
		defer stop()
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
			input, err = process.StdinPipe()
			if err != nil {
				return err
			}
			defer input.Close()
		}
		if err := process.Start(); err != nil {
			return err
		}
		readErr := read(stream, input, write)
		stop()
		waitErr := process.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(readErr, io.EOF) && waitErr != nil {
			return fmt.Errorf("encoder process exited: %w", waitErr)
		}
		return readErr
	}
}

// 先验证管道头和访问单元长度，再为来自编码器的 Annex B 帧分配空间。
func readVideo(input io.Reader, write func(media.Sample) error) error {
	return readVideoFrames(input, 0, func(sample media.Sample, _ int, _ videoModes) error { return write(sample) })
}

func readVideoFrames(input io.Reader, offered videoModes, write func(media.Sample, int, videoModes) error) error {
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
	case "RMA4", "RMA5":
		var options [4]byte
		if _, err := io.ReadFull(input, options[:]); err != nil {
			return fmt.Errorf("read media capabilities: %w", err)
		}
		modes = videoModes(binary.LittleEndian.Uint32(options[:]))
		if version == "RMA4" && modes&videoFullHD == 0 {
			return errors.New("invalid full HD media header")
		}
	default:
		return errors.New("invalid media header")
	}
	if modes & ^offered != 0 {
		return errors.New("media header exceeds receiver capability")
	}
	if modes != 0 {
		maxWidth, maxHeight = 1920, 1080
	}
	if width < 2 || width > maxWidth ||
		width%2 != 0 || height < 2 || height > maxHeight || height%2 != 0 {
		return errors.New("invalid media header")
	}
	var fields [12]byte
	headerSize := 4
	if version != "RMA1" {
		headerSize = 8
	}
	if version == "RMA5" {
		headerSize = len(fields)
	}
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
		if version == "RMA5" {
			gap := binary.LittleEndian.Uint32(fields[8:12])
			if gap > 10_000_000 {
				return errors.New("invalid encoder idle gap")
			}
			if gap > 0 {
				sample.Metadata = videoFrameGap(time.Duration(gap) * time.Microsecond)
			}
		}
		sample.Data = make([]byte, size)
		if _, err := io.ReadFull(input, sample.Data); err != nil {
			return fmt.Errorf("read H.264 access unit: %w", err)
		}
		if err := write(sample, applied, modes); err != nil {
			return err
		}
	}
}
