package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pion/webrtc/v4/pkg/media"
)

// Each guard owns the mute state of one endpoint. Closing stdin releases it,
// including when the host is killed. Wait for restoration before switching.
func routedAudioSource(executable string, diagnostics io.Writer) mediaSource {
	return func(ctx context.Context, write func(media.Sample) error) error {
		for ctx.Err() == nil {
			changed, err := captureRoutedEndpoint(ctx, executable, diagnostics, write)
			if !changed {
				return err
			}
		}
		return ctx.Err()
	}
}

func captureRoutedEndpoint(ctx context.Context, executable string, diagnostics io.Writer,
	write func(media.Sample) error) (bool, error) {
	guard := exec.Command(executable, "--guard-output")
	guard.Stderr = diagnostics
	release, err := guard.StdinPipe()
	if err != nil {
		return false, err
	}
	defer release.Close()
	ready, err := guard.StdoutPipe()
	if err != nil {
		return false, err
	}
	defer ready.Close()
	if err := guard.Start(); err != nil {
		return false, err
	}
	startup, cancelStartup := context.WithTimeout(ctx, 5*time.Second)
	stopTimer := context.AfterFunc(startup, func() { ready.Close() })
	line, readErr := bufio.NewReaderSize(ready, 8192).ReadSlice('\n')
	stopTimer()
	cancelStartup()
	id := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
	if readErr != nil || id == "" || !utf8.ValidString(id) || strings.ContainsAny(id, "\r\n\x00") {
		release.Close()
		guard.Wait()
		return false, errors.New("could not mute the default playback device")
	}

	capture, cancel := context.WithCancel(ctx)
	defer cancel()
	guardDone := make(chan error, 1)
	go func() {
		err := guard.Wait()
		cancel()
		guardDone <- err
	}()
	captureErr := processSource(executable, diagnostics, readAudio, "--endpoint", id)(capture, write)
	release.Close()
	guardErr := <-guardDone
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(guardErr, &exit) && exit.ExitCode() == 43 {
		return true, nil
	}
	if guardErr != nil {
		return false, fmt.Errorf("playback device guard: %w", guardErr)
	}
	return false, captureErr
}
