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

type sessionSources struct {
	clipboard    *desktopClipboard
	files        *desktopFiles
	video, audio mediaSource
}

func processSource(executable string, diagnostics io.Writer, read func(io.Reader, func(media.Sample) error) error,
	args ...string) mediaSource {
	return func(ctx context.Context, write func(media.Sample) error) error {
		childCtx, stop := context.WithCancel(ctx)
		defer stop()
		process := exec.CommandContext(childCtx, executable, args...)
		process.Stderr = diagnostics
		stream, err := process.StdoutPipe()
		if err != nil {
			return err
		}
		if err := process.Start(); err != nil {
			return err
		}
		readErr := read(stream, write)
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
	var header [12]byte
	if _, err := io.ReadFull(input, header[:]); err != nil {
		return fmt.Errorf("read media header: %w", err)
	}
	width := binary.LittleEndian.Uint32(header[4:8])
	height := binary.LittleEndian.Uint32(header[8:12])
	if string(header[:4]) != "RMA1" || width < 2 || width > 1280 || width%2 != 0 ||
		height < 2 || height > 720 || height%2 != 0 {
		return errors.New("invalid media header")
	}
	var length [4]byte
	for {
		if _, err := io.ReadFull(input, length[:]); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint32(length[:])
		if size == 0 || size > maxFrameBytes {
			return errors.New("invalid H.264 access-unit length")
		}
		frame := make([]byte, size)
		if _, err := io.ReadFull(input, frame); err != nil {
			return fmt.Errorf("read H.264 access unit: %w", err)
		}
		if err := write(media.Sample{Data: frame, Duration: frameDuration}); err != nil {
			return err
		}
	}
}
