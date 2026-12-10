package main

import (
	"encoding/binary"
	"time"

	"github.com/pion/webrtc/v4"
)

const cursorChannel = "romate-cursor/1"

func (s *sessionRecovery) publishCursor(channel *webrtc.DataChannel) {
	ticker := time.NewTicker(time.Second / 30)
	defer ticker.Stop()
	var previous [5]byte
	var sentAt time.Time
	var sequence uint16
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			if channel.ReadyState() != webrtc.DataChannelStateOpen {
				return
			}
			position := s.cursorPosition()
			if channel.BufferedAmount() != 0 || (position == previous && now.Sub(sentAt) < time.Second) {
				continue
			}
			var packet [7]byte
			binary.LittleEndian.PutUint16(packet[:2], sequence+1)
			copy(packet[2:], position[:])
			if channel.Send(packet[:]) == nil {
				sequence++
				previous, sentAt = position, now
			}
		}
	}
}

func (s *sessionRecovery) cursorPosition() [5]byte {
	s.mu.Lock()
	var bounds screenRect
	if d := s.display; d != nil && d.ready && d.started.IsZero() && s.connected && s.suspended.IsZero() {
		bounds = d.displays[d.active].bounds
	}
	s.mu.Unlock()
	if bounds.width < 2 || bounds.height < 2 {
		return [5]byte{}
	}
	x, y, ok := physicalCursor()
	if !ok {
		return [5]byte{}
	}
	return cursorPayload(bounds, x, y)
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
