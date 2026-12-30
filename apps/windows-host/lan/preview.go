package main

import (
	"bytes"
	"encoding/hex"
	"image"
	"image/jpeg"
	"time"

	"github.com/pion/webrtc/v4"
)

// A pull-only second view. It has no input, audio or clipboard authority.
// The only selectable target is an already approved physical display.
const (
	previewChannel = "romate-preview/1"
	previewBlock   = 12 * 1024
	previewParts   = 4
)

type previewSource func(captureDisplay, int) *image.RGBA

type displayPreview struct {
	capture previewSource
	next    time.Time
	busy    bool
}

func (p *displayPreview) bind(s *sessionRecovery, channel *routeStream) {
	channel.OnOpen(func() { _ = channel.SendText("ready/1") })
	channel.OnMessage(func(msg webrtc.DataChannelMessage) {
		if !msg.IsString || len(msg.Data) < 21 || len(msg.Data) > 24 {
			return
		}
		command := string(msg.Data)
		if command[:4] != "get/" || command[12] != '/' || !displayName.MatchString(command[13:]) {
			return
		}
		var token [4]byte
		if _, err := hex.Decode(token[:], msg.Data[4:12]); err != nil {
			return
		}
		p.request(s, channel, token, command[13:], time.Now())
	})
}

// The video feedback is consumed under the video lock only. Reject an
// unmeasured long route, a stalled primary picture or stale link evidence.
func (q *videoQuality) previewSize(now time.Time) int {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.available || q.compact || q.stableWindows == 0 || !q.delay.valid || now.Sub(q.lastFeedback) > 3*time.Second ||
		q.delay.rtt > 180 || q.delay.buffer > 100 || q.stallCap != nil || q.keyframe || q.budget.playout.ceiling() > 0 {
		return 0
	}
	rate, at := q.delivery.latest(now)
	if (rate > 0 && rate < 5000) || (q.delay.rtt > 30 && (rate == 0 || now.Sub(at) > 4*time.Second)) {
		return 0
	}
	if q.delay.rtt > 65 || rate < 12000 || now.UnixMilli()-q.lastInteraction.Load() < 1200 {
		return 480
	}
	return 896
}

// Call with the session lock. A capture interrupted by layout change,
// recovery, file traffic or route migration cannot publish a late frame.
func (s *sessionRecovery) previewDisplay(name string, now time.Time) (captureDisplay, int) {
	d := s.display
	if s.ctx.Err() != nil || s.preview == nil || !s.supported || !s.connected || s.restarting ||
		s.videoBlocked.Load() || !s.pickerUntil.IsZero() || !s.suspended.IsZero() || now.Sub(s.lastReply) > 2*time.Second ||
		d == nil || !d.ready || d.stopCapture == nil || d.client == nil || !d.started.IsZero() || d.pending >= 0 || d.reopening {
		return captureDisplay{}, 0
	}
	if s.files != nil {
		s.files.desktop.mu.Lock()
		busy := s.files.transfer != nil
		s.files.desktop.mu.Unlock()
		if busy {
			return captureDisplay{}, 0
		}
	}
	for i, display := range d.displays {
		if i != d.active && display.name == name {
			return display, s.quality.previewSize(now)
		}
	}
	return captureDisplay{}, 0
}

func (p *displayPreview) request(s *sessionRecovery, channel *routeStream, token [4]byte, name string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.busy || now.Before(p.next) || channel.BufferedAmount() != 0 {
		return
	}
	p.next = now.Add(450 * time.Millisecond)
	display, edge := s.previewDisplay(name, now)
	if edge == 0 {
		return
	}
	if edge < 600 {
		p.next = now.Add(900 * time.Millisecond)
	}
	p.busy = true
	raw := channel.current.Load()
	go func() {
		defer func() { s.mu.Lock(); p.busy = false; s.mu.Unlock() }()
		data := encodePreview(p.capture(display, edge))
		if len(data) == 0 {
			return
		}
		for index, total := 0, (len(data)+previewBlock-1)/previewBlock; index < total; index++ {
			if index > 0 {
				select {
				case <-s.ctx.Done():
					return
				case <-time.After(24 * time.Millisecond):
				}
			}
			at := time.Now()
			s.mu.Lock()
			current, budget := s.previewDisplay(name, at)
			ok := budget != 0 && current == display && at.Sub(now) < 650*time.Millisecond &&
				channel.current.Load() == raw && raw.ReadyState() == webrtc.DataChannelStateOpen && raw.BufferedAmount() <= previewBlock
			s.mu.Unlock()
			if !ok {
				return
			}
			block := data[index*previewBlock : min((index+1)*previewBlock, len(data))]
			payload := make([]byte, 6+len(block))
			copy(payload, token[:])
			payload[4], payload[5] = byte(index), byte(total)
			copy(payload[6:], block)
			if raw.Send(payload) != nil {
				return
			}
		}
	}()
}

func encodePreview(picture *image.RGBA) []byte {
	if picture == nil || picture.Bounds().Empty() || picture.Rect.Min != (image.Point{}) ||
		picture.Bounds().Dx() > 896 || picture.Bounds().Dy() > 896 {
		return nil
	}
	for _, quality := range []int{72, 48, 42, 34} {
		var b bytes.Buffer
		if jpeg.Encode(&b, picture, &jpeg.Options{Quality: quality}) != nil {
			return nil
		}
		if b.Len() <= previewBlock*previewParts {
			return b.Bytes()
		}
		if quality == 48 || quality == 42 {
			// A photograph or a noisy video can exceed the entire allowance.
			// Step down the preview only. Never grow the SCTP queue to fit it.
			half := image.NewRGBA(image.Rect(0, 0, max(1, picture.Rect.Dx()/2), max(1, picture.Rect.Dy()/2)))
			for y := 0; y < half.Rect.Dy(); y++ {
				for x := 0; x < half.Rect.Dx(); x++ {
					half.SetRGBA(x, y, picture.RGBAAt(x*2, y*2))
				}
			}
			picture = half
		}
	}
	return nil
}
