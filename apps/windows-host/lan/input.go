package main

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/time/rate"
)

const (
	inputKey     = 1
	inputButton  = 2
	inputWheel   = 3
	inputText    = 4
	inputRelease = 5
	inputMoveEnd = 6
)

var errInputPacket = errors.New("invalid remote input packet")

type inputPoint struct{ x, y uint16 }

type inputDevice interface {
	key(code byte, down bool) (bool, error)
	button(button byte, down bool, at *inputPoint) (bool, error)
	move(x, y uint16) error
	wheel(steps int8) error
	text(text string) error
	close()
}

type inputFactory func(context.Context, context.CancelFunc) (inputDevice, error)

// 生命周期与输入回调共享一个锁，释放后不能再注入事件。
type remoteInput struct {
	ctx                   context.Context
	mu                    sync.Mutex
	device                inputDevice
	enabled               bool
	epoch, motionSequence uint32
	keys                  [256]bool
	buttons               [3]bool
	reliableRate          *rate.Limiter
	motionRate            *rate.Limiter
}

func newRemoteInput(ctx context.Context) *remoteInput {
	return &remoteInput{
		ctx:          ctx,
		reliableRate: rate.NewLimiter(160, 48),
		motionRate:   rate.NewLimiter(120, 8),
	}
}

func (r *remoteInput) start(device inputDevice) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.device = device
}

func (r *remoteInput) setDisplay(display captureDisplay) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if device, ok := r.device.(interface{ setDisplay(captureDisplay) }); ok {
		device.setDisplay(display)
	}
}

func (r *remoteInput) enable() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = r.device != nil && r.ctx.Err() == nil
	return r.enabled
}

func (r *remoteInput) focusProbe() (func(context.Context) bool, uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.enabled && r.ctx.Err() == nil {
		if d, ok := r.device.(interface {
			editableFocusProbe() func(context.Context) bool
		}); ok {
			return d.editableFocusProbe(), r.epoch
		}
	}
	return nil, r.epoch
}

func (r *remoteInput) suspend() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = false
	if d, ok := r.device.(privacyProvider); ok && d.privacyScreen() != nil {
		// A resize or ICE restart pauses input without ending the approved
		// session. Keep an existing screen covered and discard stale opens.
		d.privacyScreen().want.CompareAndSwap(privacyOpen, 0)
	}
	if r.device != nil {
		return r.release()
	}
	return nil
}

func (r *remoteInput) resumeAt(epoch uint32) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.epoch, r.motionSequence = epoch, 0
	r.enabled = r.device != nil && r.ctx.Err() == nil
	return r.enabled
}

func (r *remoteInput) reliable(data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled || r.ctx.Err() != nil {
		return nil
	}
	if len(data) == 0 || !r.reliableRate.Allow() {
		return errInputPacket
	}
	switch data[0] {
	case inputKey:
		if len(data) != 3 || !allowedKey(data[1]) || data[2] > 1 {
			return errInputPacket
		}
		code, down := data[1], data[2] == 1
		return updateHeld(&r.keys[code], down, func() (bool, error) {
			return r.device.key(code, down)
		})
	case inputButton, inputWheel:
		return r.pointerAction(data)
	case inputText:
		text := data[1:]
		if len(text) == 0 || len(text) > 256 || !utf8.Valid(text) {
			return errInputPacket
		}
		for _, char := range string(text) {
			if unicode.IsControl(char) {
				return errInputPacket
			}
		}
		return r.device.text(string(text))
	case inputRelease:
		if len(data) != 5 || !r.nextEpoch(binary.LittleEndian.Uint32(data[1:])) {
			return errInputPacket
		}
		return r.release()
	case inputMoveEnd:
		if len(data) != 9 || !r.nextEpoch(binary.LittleEndian.Uint32(data[1:5])) {
			return errInputPacket
		}
		return r.device.move(binary.LittleEndian.Uint16(data[5:7]), binary.LittleEndian.Uint16(data[7:9]))
	default:
		return errInputPacket
	}
}

func (r *remoteInput) pointerAction(data []byte) error {
	button := data[0] == inputButton
	if (button && (len(data) != 11 || data[9] >= byte(len(r.buttons)) || data[10] > 1)) ||
		(!button && (len(data) != 10 || int8(data[9]) == 0 || int8(data[9]) < -8 || int8(data[9]) > 8)) {
		return errInputPacket
	}
	if !r.nextEpoch(binary.LittleEndian.Uint32(data[1:5])) {
		return errInputPacket
	}
	at := inputPoint{binary.LittleEndian.Uint16(data[5:7]), binary.LittleEndian.Uint16(data[7:9])}
	if !button {
		if err := r.device.move(at.x, at.y); err != nil {
			return err
		}
		return r.device.wheel(int8(data[9]))
	}
	index, down := data[9], data[10] == 1
	return updateHeld(&r.buttons[index], down, func() (bool, error) {
		return r.device.button(index, down, &at)
	})
}

func (r *remoteInput) nextEpoch(epoch uint32) bool {
	if epoch != r.epoch+1 {
		return false
	}
	r.epoch, r.motionSequence = epoch, 0
	return true
}

func (r *remoteInput) motion(data []byte) error {
	if len(data) != 12 || !r.motionRate.Allow() {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled || r.ctx.Err() != nil || binary.LittleEndian.Uint32(data[:4]) != r.epoch {
		return nil
	}
	sequence := binary.LittleEndian.Uint32(data[4:8])
	if sequence <= r.motionSequence {
		return nil
	}
	r.motionSequence = sequence
	return r.device.move(binary.LittleEndian.Uint16(data[8:10]), binary.LittleEndian.Uint16(data[10:12]))
}

func updateHeld(held *bool, down bool, apply func() (bool, error)) error {
	if *held == down {
		return nil
	}
	sent, err := apply()
	if sent {
		*held = down
	}
	return err
}

func (r *remoteInput) release() error {
	var failures []error
	for i := range r.buttons {
		if err := updateHeld(&r.buttons[i], false, func() (bool, error) {
			return r.device.button(byte(i), false, nil)
		}); err != nil {
			failures = append(failures, err)
		}
	}
	for i := range r.keys {
		if err := updateHeld(&r.keys[i], false, func() (bool, error) {
			return r.device.key(byte(i), false)
		}); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (r *remoteInput) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = false
	if r.device == nil {
		return nil
	}
	// 桌面切换期间可能暂时无法送达释放事件。只在原有权限可用时重试。
	var err error
	for attempt := range 5 {
		if attempt > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		if err = r.release(); err == nil {
			break
		}
	}
	r.device.close()
	r.device = nil
	return err
}

func allowedKey(code byte) bool {
	switch code {
	case 0x08, 0x09, 0x0d, 0x1b, 0x20, 0x21, 0x22, 0x23, 0x24,
		0x25, 0x26, 0x27, 0x28, 0x2d, 0x2e,
		0xba, 0xbb, 0xbc, 0xbd, 0xbe, 0xbf, 0xc0, 0xdb, 0xdc, 0xdd, 0xde:
		return true
	}
	return (code >= 0x30 && code <= 0x39) || (code >= 0x41 && code <= 0x5a) ||
		(code >= 0x70 && code <= 0x7b) || (code >= 0xa0 && code <= 0xa5)
}
