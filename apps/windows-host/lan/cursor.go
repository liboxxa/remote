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

func (s *sessionRecovery) publishCursor(channel *webrtc.DataChannel) {
	ticker := time.NewTicker(time.Second / 30)
	defer ticker.Stop()
	var previous cursorSample
	var sentAt time.Time
	var sequence uint16
	var lastShape uintptr
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			if channel.ReadyState() != webrtc.DataChannelStateOpen {
				return
			}
			sample := s.cursorPosition()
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
			if channel.BufferedAmount() != 0 || (sample == previous && now.Sub(sentAt) < time.Second) {
				continue
			}
			if channel.Send(sample.packet(sequence+1)) == nil {
				sequence++
				previous, sentAt = sample, now
			}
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
