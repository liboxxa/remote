package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/time/rate"
)

const (
	inputKey      = 1
	inputButton   = 2
	inputWheel    = 3
	inputText     = 4
	inputRelease  = 5
	inputMoveEnd  = 6
	inputShortcut = 7
	inputTap      = 8
	inputKeyTap   = 9
)

var errInputPacket = errors.New("invalid remote input packet")
var errInputBurst = errors.New("remote input rate exceeded")
var errInputRefused = errors.New("Windows declined the input batch on the normal desktop")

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

type desktopShortcuts interface {
	shortcut(code byte) (int, error)
}

// 生命周期与输入回调共享一个锁，释放后不能再注入事件。
type remoteInput struct {
	ctx                   context.Context
	activity              *atomic.Int64
	captureClock          func() uint64
	nextClickSample       time.Time
	pendingClick          atomic.Pointer[clickSample]
	cursorWake            chan struct{}
	mu                    sync.Mutex
	device                inputDevice
	enabled               bool
	epoch, motionSequence uint32
	keys                  [256]bool
	buttons               [3]bool
	reliableRate          *rate.Limiter
	motionRate            *rate.Limiter
	shortcutRate          *rate.Limiter
}

// Only the input epoch crosses the capture boundary. Neither the key,
// pointer position nor the native system clock is sent back as telemetry.
type clickSample struct {
	epoch  uint32
	tick   uint64
	stamp  uint32
	heldAt time.Time
}

func (r *remoteInput) completedClick() {
	if r.captureClock == nil {
		return
	}
	now := time.Now()
	if now.Before(r.nextClickSample) {
		return
	}
	if tick := r.captureClock(); tick != 0 {
		r.nextClickSample = now.Add(250 * time.Millisecond)
		r.pendingClick.Store(&clickSample{epoch: r.epoch, tick: tick})
	}
}

func (r *remoteInput) pictureReceipt(captureTick uint64, stamp uint32, ready bool, now time.Time) string {
	click := r.pendingClick.Load()
	if click == nil || click.heldAt.IsZero() && captureTick <= click.tick {
		return ""
	}
	// The recovery lock can be busy on the first eligible picture. Keep
	// its original RTP timestamp for one more frame, in the same slot
	// cleared by input suspension or replaced by the next sampled click.
	if !ready && click.heldAt.IsZero() {
		held := *click
		held.stamp, held.heldAt = stamp, now
		r.pendingClick.CompareAndSwap(click, &held)
		return ""
	}
	if !r.pendingClick.CompareAndSwap(click, nil) || !ready {
		return ""
	}
	if !click.heldAt.IsZero() {
		if now.Before(click.heldAt) || now.Sub(click.heldAt) > 100*time.Millisecond {
			return ""
		}
		stamp = click.stamp
	}
	return fmt.Sprintf("picture/%08x/%08x", click.epoch, stamp)
}

func newRemoteInput(ctx context.Context) *remoteInput {
	return &remoteInput{
		ctx:          ctx,
		cursorWake:   make(chan struct{}, 1),
		reliableRate: rate.NewLimiter(160, 48),
		motionRate:   rate.NewLimiter(120, 8),
		shortcutRate: rate.NewLimiter(3, 2),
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

func (r *remoteInput) shortcuts() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.device.(desktopShortcuts)
	return ok && r.enabled && r.ctx.Err() == nil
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
	r.pendingClick.Store(nil)
	select {
	case <-r.cursorWake:
	default:
	}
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

// The sender samples the actual Windows position after this lock is
// released. No coordinates or input actions are queued for replay.
func (r *remoteInput) notifyCursor() {
	select {
	case r.cursorWake <- struct{}{}:
	default:
	}
}

func (r *remoteInput) reliable(data []byte) (err error) {
	r.mu.Lock()
	before := r.epoch
	defer func() {
		if err == nil && before != r.epoch {
			r.notifyCursor()
		}
		r.mu.Unlock()
	}()
	if !r.enabled || r.ctx.Err() != nil {
		return nil
	}
	if len(data) == 0 || len(data) > 257 {
		return errInputPacket
	}
	edges := 1
	if data[0] == inputTap || data[0] == inputKeyTap {
		edges = 2
	}
	if !r.reliableRate.AllowN(time.Now(), edges) {
		return errInputBurst
	}
	// Only whether the controller is actively interacting matters to the
	// encoder. Never pass input contents or coordinates to media adaptation.
	if r.activity != nil && (data[0] >= inputKey && data[0] <= inputText || edges == 2) {
		r.activity.Store(time.Now().UnixMilli())
	}
	switch data[0] {
	case inputTap:
		if len(data) != 10 || data[9] >= byte(len(r.buttons)) || !r.nextEpoch(binary.LittleEndian.Uint32(data[1:5])) {
			return errInputPacket
		}
		at := &inputPoint{binary.LittleEndian.Uint16(data[5:7]), binary.LittleEndian.Uint16(data[7:9])}
		released := false
		err := applyTap(&r.buttons[data[9]], func(down bool) (bool, error) {
			sent, err := r.device.button(data[9], down, at)
			released = sent && !down
			return sent, err
		})
		if err == nil && released {
			r.completedClick()
		}
		return err
	case inputKeyTap:
		if len(data) != 2 || !allowedKey(data[1]) {
			return errInputPacket
		}
		return applyTap(&r.keys[data[1]], func(down bool) (bool, error) {
			return r.device.key(data[1], down)
		})
	case inputShortcut:
		device, ok := r.device.(desktopShortcuts)
		if !ok || len(data) != 2 || (data[1] != 1 && data[1] != 2) {
			return errInputPacket
		}
		if r.keys != [256]bool{} || r.buttons != [3]bool{} || !r.shortcutRate.Allow() {
			return nil
		}
		// Only these two complete actions are defined. A raw Windows key
		// remains invalid in inputKey, including on older connections.
		code := byte('D')
		if data[1] == 2 {
			code = 0x09
		}
		n, err := device.shortcut(code)
		// Record only the unmatched prefix for the normal release retries.
		r.keys[0x5b] = n > 0 && n < 4
		r.keys[code] = n == 2
		return err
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
		sent, err := r.device.button(index, down, &at)
		if !down && sent && err == nil {
			r.completedClick()
		}
		return sent, err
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
	if err := r.device.move(binary.LittleEndian.Uint16(data[8:10]), binary.LittleEndian.Uint16(data[10:12])); err != nil {
		return err
	}
	r.motionSequence = sequence
	r.notifyCursor()
	return nil
}

// Both edges of an already completed gesture arrive together. A lost
// uplink packet can delay the pair but can no longer stretch the hold.
// Preserve ownership of an actual drag or physical key across the tap.
func applyTap(held *bool, apply func(bool) (bool, error)) error {
	if *held {
		return nil
	}
	sent, err := apply(true)
	if !sent {
		return err
	}
	*held = true
	released, upErr := apply(false)
	*held = !released
	if !released && upErr == nil {
		upErr = errors.New("input release was not delivered")
	}
	return errors.Join(err, upErr)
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
