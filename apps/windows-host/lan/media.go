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
type videoEncoder func(bool, *videoQuality, func(string) bool) mediaSource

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
	return processMedia(executable, diagnostics, false, false, func(input io.Reader, _ io.Writer, write func(media.Sample) error) error {
		return read(input, write)
	}, args...)
}

func processEncoder(executable string, diagnostics io.Writer, options ...string) videoEncoder {
	return func(highRefresh bool, quality *videoQuality, status func(string) bool) mediaSource {
		return processMedia(executable, diagnostics, true, highRefresh, func(input io.Reader, commands io.Writer, write func(media.Sample) error) error {
			requested, sentStatus := qualityHigh, ""
			var sentRevision uint64
			return readVideoFrames(input, highRefresh, func(sample media.Sample, applied int, activeHighRefresh bool) error {
				if err := write(sample); err != nil {
					return err
				}
				if applied < 0 {
					return nil
				}
				pendingStatus, target, revision := quality.frame(applied, activeHighRefresh)
				var command [2]byte
				length := 0
				if target != requested {
					command[length] = byte('0' + target)
					length++
					requested = target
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

func processMedia(executable string, diagnostics io.Writer, commands, highRefresh bool,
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
			mode := "0"
			if highRefresh {
				mode = "1"
			}
			process.Env = append(process.Environ(), "ROMATE_VIDEO_HFR="+mode)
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
	return readVideoFrames(input, false, func(sample media.Sample, _ int, _ bool) error { return write(sample) })
}

func readVideoFrames(input io.Reader, allowHighRefresh bool, write func(media.Sample, int, bool) error) error {
	var header [12]byte
	if _, err := io.ReadFull(input, header[:]); err != nil {
		return fmt.Errorf("read media header: %w", err)
	}
	width := binary.LittleEndian.Uint32(header[4:8])
	height := binary.LittleEndian.Uint32(header[8:12])
	version := string(header[:4])
	highRefresh := version == "RMA3" && allowHighRefresh
	maxWidth, maxHeight, maxTier := uint32(1280), uint32(720), uint32(qualityHigh)
	if highRefresh {
		maxWidth, maxHeight, maxTier = 1920, 1080, quality120
	}
	if (version != "RMA1" && version != "RMA2" && !highRefresh) || width < 2 || width > maxWidth ||
		width%2 != 0 || height < 2 || height > maxHeight || height%2 != 0 {
		return errors.New("invalid media header")
	}
	var fields [8]byte
	headerSize := 4
	if version != "RMA1" {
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
			if tier > maxTier {
				return errors.New("invalid encoder quality tier")
			}
			applied = int(tier)
			duration = time.Second / time.Duration(qualityFPS[applied])
		}
		frame := make([]byte, size)
		if _, err := io.ReadFull(input, frame); err != nil {
			return fmt.Errorf("read H.264 access unit: %w", err)
		}
		if err := write(media.Sample{Data: frame, Duration: duration}, applied, highRefresh); err != nil {
			return err
		}
	}
}
