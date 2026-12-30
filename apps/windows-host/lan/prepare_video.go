package main

import (
	"context"
	"io"
	"os"
	"slices"
	"time"
)

// A single device belongs to exactly one approved first display. No
// process is kept between sessions or inherited by a subsequent switch.
type preparedVideo struct {
	child      *mediaProcess
	executable string
	args       []string
	modes      videoModes
}

const prepareDeviceLimit = 6 * time.Second

// This event goes to the local host UI only. Exclude display names,
// paths and driver errors, even when the graphics device could not start.
func (q *videoQuality) preparationEvent(elapsed time.Duration) hostEvent {
	state := "deferred"
	if q.prepared != nil {
		state = "ready"
	} else if q.forceGDI {
		state = "fallback"
	}
	return hostEvent{Type: "video-prepared", Text: state, PrepareMS: min(60000, max(1, elapsed.Milliseconds()))}
}

func (q *videoQuality) prepareVideo(request, lifetime context.Context, executable, option string, modes videoModes, name string) {
	if !displayName.MatchString(name) || request.Err() != nil || lifetime.Err() != nil ||
		q.prepared != nil || q.forceGDI || q.failedBackend != 0 {
		return
	}
	var prepare, stream []string
	switch option {
	case "--stream":
		// An older encoder rejects the new switch without opening capture.
		prepare, stream = []string{"--prepare-stream", name}, []string{option, name}
	case "--stream-test-motion-text":
		// The fixture uses a synthetic surface in both phases.
		prepare, stream = []string{option, "--prepare"}, []string{option}
	default:
		return
	}
	if modes&videoResize != 0 {
		modes |= videoCompact
	}
	ctx, cancel := context.WithTimeout(request, prepareDeviceLimit)
	defer cancel()
	child, err := launchMedia(lifetime, executable, os.Stderr, q, modes, prepare...)
	if err != nil {
		return
	}
	if !child.waitForDevice(ctx) {
		child.close()
		if ctx.Err() == context.DeadlineExceeded && request.Err() == nil && lifetime.Err() == nil {
			// Do not wait through the same driver hang after connecting.
			q.forceGDI = true
			q.startConservatively()
		}
		return
	}
	q.prepared = &preparedVideo{child: child, executable: executable, args: stream, modes: modes}
}

// The request is cancelled as soon as the answer is delivered. Only
// the established session lifetime may own a prepared device after that.
func (p *mediaProcess) waitForDevice(ctx context.Context) bool {
	abort := context.AfterFunc(ctx, func() {
		p.stop(ctx.Err())
		p.stream.Close()
	})
	defer abort()
	var ready [4]byte
	_, err := io.ReadFull(p.stream, ready[:])
	return err == nil && string(ready[:]) == "RDP1" && abort() && ctx.Err() == nil && p.ctx.Err() == nil
}

func (q *videoQuality) discardPrepared() {
	if q != nil && q.prepared != nil {
		q.prepared.child.close()
		q.prepared = nil
	}
}

func (q *videoQuality) takePrepared(executable string, modes videoModes, args []string) *mediaProcess {
	if q == nil || q.prepared == nil {
		return nil
	}
	p := q.prepared
	q.prepared = nil
	// Binding the negotiated payload may *remove* optional codec levels.
	// Every other setting, display and executable must still be identical.
	const optional = videoAV1Cap | videoAV1Large | videoHEVCCap | videoHEVCLarge
	if p.executable != executable || !slices.Equal(p.args, args) || q.forceGDI || q.failedBackend != 0 ||
		p.modes&^optional != modes&^optional || modes&^p.modes != 0 || p.child.ctx.Err() != nil {
		p.child.close()
		return nil
	}
	return p.child
}

func (p *mediaProcess) startCapture(modes videoModes) bool {
	if p.ctx.Err() != nil {
		return false
	}
	var mask byte
	for bit, flag := range [...]videoModes{videoAV1Cap, videoAV1Large, videoHEVCCap, videoHEVCLarge} {
		if modes&flag != 0 {
			mask |= 1 << bit
		}
	}
	n, err := p.input.Write([]byte{'R', 'M', 'G', '1', mask})
	return n == 5 && err == nil
}
