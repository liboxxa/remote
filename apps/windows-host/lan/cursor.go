package main

import (
	"encoding/binary"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	cursorChannel      = "romate-cursor/1"
	cursorShapeChannel = "romate-cursor-shape/1"
)

type cursorSample struct {
	position      [5]byte
	epoch, motion uint32
	versioned     bool
	shape         uintptr
}

type cursorSender interface {
	ReadyState() webrtc.DataChannelState
	BufferedAmount() uint64
	Send([]byte) error
}

func (s *sessionRecovery) publishCursor(channel cursorSender) {
	ticker := time.NewTicker(time.Second / 30)
	defer ticker.Stop()
	// A versioned client can use a prompt cursor sample to finish an
	// input round trip. Keep the normal poll for local mouse changes.
	// Coalesce bursts without a queue of obsolete pointer positions.
	var wake <-chan struct{}
	var due <-chan time.Time
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var previous cursorSample
	var sentAt time.Time
	var confirm bool
	var sequence uint16
	var lastShape uintptr
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		case <-wake:
		case <-due:
			due = nil
		}
		if channel.ReadyState() != webrtc.DataChannelStateOpen {
			return
		}
		now := time.Now()
		if delay := time.Second/60 - now.Sub(sentAt); wake != nil && delay > 0 {
			if due == nil {
				timer.Reset(delay)
				due = timer.C
			}
			continue
		}
		if due != nil {
			timer.Stop()
			due = nil
		}
		sample := s.cursorPosition()
		if sample.versioned && s.input != nil {
			wake = s.input.cursorWake
		}
		if shape := s.cursorShape.Load(); sample.shape != 0 && sample.shape != lastShape &&
			shape != nil && shape.ReadyState() == webrtc.DataChannelStateOpen && shape.BufferedAmount() == 0 {
			pixels := cursorShapePixels(sample.shape)
			if len(pixels) == 0 {
				pixels = []byte{0}
			}
			if shape.Send(pixels) == nil {
				lastShape = sample.shape
			}
		}
		// A lost isolated click report would otherwise wait up to one
		// second. Take one fresh sample on the ordinary poll. Motion or
		// another action already carries the new epoch, and congestion
		// must not create a queue of old confirmations.
		age := now.Sub(sentAt)
		recheck := confirm && age >= 50*time.Millisecond && age <= 150*time.Millisecond
		if channel.BufferedAmount() != 0 || (sample == previous && !recheck && age < time.Second) {
			continue
		}
		if channel.Send(sample.packet(sequence+1)) == nil {
			confirm = sample.versioned && previous.versioned && sample.motion == 0 && sample.epoch != previous.epoch
			sequence++
			previous, sentAt = sample, now
		}
	}
}

func (sample cursorSample) packet(sequence uint16) []byte {
	var packet [15]byte
	binary.LittleEndian.PutUint16(packet[:2], sequence)
	copy(packet[2:7], sample.position[:])
	if !sample.versioned {
		return packet[:7]
	}
	binary.LittleEndian.PutUint32(packet[7:11], sample.epoch)
	binary.LittleEndian.PutUint32(packet[11:15], sample.motion)
	return packet[:]
}

func (s *sessionRecovery) cursorPosition() cursorSample {
	s.mu.Lock()
	defer s.mu.Unlock()
	sample := cursorSample{versioned: s.cursorEpochs}
	if sample.versioned && s.input != nil {
		// Position and input versions are sampled together relative to input injection.
		s.input.mu.Lock()
		defer s.input.mu.Unlock()
		sample.epoch, sample.motion = s.input.epoch, s.input.motionSequence
	}
	if d := s.display; d != nil && d.ready && d.started.IsZero() && s.connected && s.suspended.IsZero() {
		if x, y, shape, ok := physicalCursor(); ok {
			sample.position = cursorPayload(d.displays[d.active].bounds, x, y)
			if sample.position[0] != 0 {
				sample.shape = shape
			}
		}
	}
	return sample
}

func cursorPayload(bounds screenRect, x, y int32) [5]byte {
	var result [5]byte
	dx, dy := int64(x)-int64(bounds.left), int64(y)-int64(bounds.top)
	width, height := int64(bounds.width), int64(bounds.height)
	if width < 2 || height < 2 || dx < 0 || dx >= width || dy < 0 || dy >= height {
		return result
	}
	result[0] = 1
	binary.LittleEndian.PutUint16(result[1:3], uint16(dx*65535/(width-1)))
	binary.LittleEndian.PutUint16(result[3:5], uint16(dy*65535/(height-1)))
	return result
}
