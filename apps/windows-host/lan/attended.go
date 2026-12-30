package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// A local, one-session device. No filenames, process requests, clipboard,
// general Windows messages, or raw Win32 input records cross this pipe.
var errAssistance = errors.New("管理员窗口协助未获本机确认或已结束。请在同一登录用户下重新申请连接。")

func validAssistanceCode(code string) bool {
	if len(code) != 8 {
		return false
	}
	for i := range len(code) {
		if !strings.ContainsRune("0123456789abcdef", rune(code[i])) {
			return false
		}
	}
	return true
}

type assistancePipe interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

const (
	assistPing    byte = 0
	assistDisplay byte = 10
	assistReady   byte = 11
	assistRefused byte = 12
)

type attendedDevice struct {
	mu   sync.Mutex
	pipe assistancePipe
	stop context.CancelFunc
	done chan struct{}
}

func connectAttended(pipe assistancePipe, stop context.CancelFunc) *attendedDevice {
	a := &attendedDevice{pipe: pipe, stop: stop, done: make(chan struct{})}
	go func() {
		pulse := time.NewTicker(time.Second)
		defer pulse.Stop()
		for {
			select {
			case <-a.done:
				return
			case <-pulse.C:
				if _, err := a.exchange([]byte{assistPing}); err != nil {
					return
				}
			}
		}
	}()
	return a
}

// One in-flight event and one result. A failed or ambiguous send ends
// the session. Never retry a click or fall back to an ordinary injector.
func (a *attendedDevice) exchange(data []byte) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pipe == nil {
		return false, errAssistance
	}
	if len(data) > 0 && len(data) <= 257 && a.pipe.SetDeadline(time.Now().Add(850*time.Millisecond)) == nil {
		var b [259]byte
		binary.LittleEndian.PutUint16(b[:], uint16(len(data)))
		copy(b[2:], data)
		n, err := a.pipe.Write(b[:2+len(data)])
		clear(b[:])
		if err == nil && n == len(data)+2 {
			if _, err = io.ReadFull(a.pipe, b[:1]); err == nil {
				switch b[0] {
				case 0, 1:
					return b[0] == 1, nil
				case assistRefused:
					return false, errInputRefused
				}
			}
		}
	}
	a.shutdown()
	return false, errAssistance
}

func (a *attendedDevice) shutdown() {
	if a.pipe != nil {
		close(a.done)
		a.pipe.Close()
		a.pipe = nil
		a.stop()
	}
}

func (a *attendedDevice) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.shutdown()
}

func actionState(down bool) byte {
	if down {
		return 1
	}
	return 0
}

func (a *attendedDevice) key(code byte, down bool) (bool, error) {
	return a.exchange([]byte{inputKey, code, actionState(down)})
}

func (a *attendedDevice) button(index byte, down bool, at *inputPoint) (bool, error) {
	data := []byte{inputButton, index, actionState(down)}
	if at != nil {
		data = binary.LittleEndian.AppendUint16(data, at.x)
		data = binary.LittleEndian.AppendUint16(data, at.y)
	}
	return a.exchange(data)
}

func (a *attendedDevice) move(x, y uint16) error {
	data := binary.LittleEndian.AppendUint16([]byte{inputMoveEnd}, x)
	_, err := a.exchange(binary.LittleEndian.AppendUint16(data, y))
	return err
}

func (a *attendedDevice) wheel(steps int8) error {
	_, err := a.exchange([]byte{inputWheel, byte(steps)})
	return err
}

func (a *attendedDevice) text(text string) error {
	_, err := a.exchange(append([]byte{inputText}, text...))
	return err
}

func (a *attendedDevice) shortcut(code byte) (int, error) {
	action := byte(1)
	if code == 0x09 {
		action = 2
	} else if code != 'D' {
		return 0, errInputPacket
	}
	_, err := a.exchange([]byte{inputShortcut, action})
	if err != nil {
		return 0, err
	}
	return 4, nil
}

func (a *attendedDevice) setDisplay(d captureDisplay) {
	b := d.bounds
	// The receiver validates the monitor name and coordinates again against
	// the current Windows display layout before mapping any pointer.
	_, _ = a.exchange([]byte(fmt.Sprintf("%c%s %d %d %d %d 0", assistDisplay, d.name, b.left, b.top, b.width, b.height)))
}

// The helper independently tracks the presses it actually delivered. If
// the host crashes with a key held, closing its pipe still releases it.
func serveAttended(ctx context.Context, pipe assistancePipe, device inputDevice) error {
	r := newRemoteInput(ctx)
	r.start(device)
	defer r.close()
	if !r.enable() {
		return errAssistance
	}
	guard := rate.NewLimiter(460, 134)
	for {
		var b [257]byte
		if err := pipe.SetDeadline(time.Now().Add(3200 * time.Millisecond)); err != nil {
			return err
		}
		if _, err := io.ReadFull(pipe, b[:2]); err != nil {
			return err
		}
		size := int(binary.LittleEndian.Uint16(b[:]))
		if size < 1 || size > len(b) || !guard.Allow() {
			return errInputPacket
		}
		if _, err := io.ReadFull(pipe, b[:size]); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sent, err := applyAttended(r, b[:size])
		clear(b[:])
		result := actionState(sent)
		if err == errInputRefused && !sent {
			result = assistRefused
		} else if err != nil {
			return err
		}
		if n, err := pipe.Write([]byte{result}); err != nil || n != 1 {
			return errAssistance
		}
	}
}

// Owned only by the single pipe reader. It cannot process a down after a
// local stop, and an up can only affect a key or button owned by this session.
func applyAttended(r *remoteInput, b []byte) (bool, error) {
	if len(b) == 0 || len(b) > 257 || !r.enabled || r.ctx.Err() != nil {
		return false, errInputPacket
	}
	switch b[0] {
	case assistPing:
		if len(b) == 1 {
			return true, nil
		}
	case assistDisplay:
		d, ok := r.device.(interface{ setDisplay(captureDisplay) })
		screens := readDisplays(string(b[1:]))
		if !ok || len(screens) != 1 || r.buttons != [3]bool{} || r.keys != [256]bool{} {
			return false, errInputPacket
		}
		d.setDisplay(screens[0])
		return true, nil
	case inputKey:
		if len(b) != 3 || !allowedKey(b[1]) || b[2] > 1 {
			return false, errInputPacket
		}
		held := &r.keys[b[1]]
		down := b[2] == 1
		if *held == down {
			return false, nil
		}
		sent, err := r.device.key(b[1], down)
		if sent {
			*held = down
		}
		return sent, err
	case inputButton:
		if (len(b) != 3 && len(b) != 7) || b[1] >= 3 || b[2] > 1 || len(b) == 3 && b[2] != 0 {
			return false, errInputPacket
		}
		held := &r.buttons[b[1]]
		down := b[2] == 1
		if *held == down {
			return false, nil
		}
		var pt *inputPoint
		if len(b) == 7 {
			pt = &inputPoint{binary.LittleEndian.Uint16(b[3:]), binary.LittleEndian.Uint16(b[5:])}
		}
		sent, err := r.device.button(b[1], down, pt)
		if sent {
			*held = down
		}
		return sent, err
	case inputMoveEnd:
		if len(b) == 5 {
			err := r.device.move(binary.LittleEndian.Uint16(b[1:]), binary.LittleEndian.Uint16(b[3:]))
			return err == nil, err
		}
	case inputWheel:
		if len(b) == 2 && int8(b[1]) >= -8 && int8(b[1]) <= 8 && b[1] != 0 {
			err := r.device.wheel(int8(b[1]))
			return err == nil, err
		}
	case inputText, inputShortcut:
		err := r.reliable(b)
		return err == nil, err
	}
	return false, errInputPacket
}
