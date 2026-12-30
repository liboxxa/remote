package main

import (
	"bytes"
	"io"
	"testing"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

type sinkRoute struct {
	webrtc.TrackLocalWriter
	last    rtp.Header
	fail    bool
	handoff func()
}

func (s *sinkRoute) WriteRTP(h *rtp.Header, payload []byte) (int, error) {
	s.last = h.Clone()
	if s.handoff != nil {
		s.handoff()
	}
	if s.fail {
		return 0, io.ErrClosedPipe
	}
	return len(payload), h.SetExtension(9, []byte{1, 2})
}

func TestBindingFailureIsLocalToItsRoute(t *testing.T) {
	r := &sessionRoutes{}
	old, next := &sessionPeer{}, &sessionPeer{}
	r.live.Store(old)
	v := &videoTrack{}
	v.playoutMode.Store(playoutAudio)
	a, b := &sinkRoute{}, &sinkRoute{fail: true}
	original := &rtp.Header{}
	first := &routeWriter{TrackLocalWriter: a, routes: r, peer: old, video: v, playout: 4, color: 41, av1: 45}
	second := &routeWriter{TrackLocalWriter: b, routes: r, peer: next, video: v, playout: 19, color: 107, av1: 112}
	payload := []byte{1, 2, 3}
	for _, writer := range []*routeWriter{first, second} {
		if n, err := writer.WriteRTP(original, payload); err != nil || n != len(payload) {
			t.Fatal("preview failure stopped active writer", err)
		}
	}
	if original.Extension || len(original.Extensions) != 0 ||
		!bytes.Equal(a.last.GetExtension(4), playoutPayload[playoutAudio][:]) ||
		!bytes.Equal(b.last.GetExtension(19), playoutPayload[playoutAudio][:]) ||
		b.last.GetExtension(4) != nil || b.last.GetExtension(9) != nil || a.last.GetExtension(19) != nil {
		t.Fatal("RTP extensions escaped their binding")
	}
	v.colorActive.Store(true)
	_, _ = first.WriteRTP(original, payload)
	_, _ = second.WriteRTP(original, payload)
	if a.last.PayloadType != 41 || b.last.PayloadType != 107 || original.PayloadType != 0 {
		t.Fatal("wrong color profile on a second transport")
	}
	v.colorActive.Store(false)
	v.av1Active.Store(true)
	_, _ = first.WriteRTP(original, payload)
	_, _ = second.WriteRTP(original, payload)
	if a.last.PayloadType != 45 || b.last.PayloadType != 112 || original.PayloadType != 0 {
		t.Fatal("AV1 payload type crossed a route boundary")
	}
	second.av1 = 0
	b.last = rtp.Header{}
	_, _ = second.WriteRTP(original, payload)
	if b.last.Extension {
		t.Fatal("AV1 was sent on a baseline-only preview")
	}
	v.av1Active.Store(false)
	v.hevcActive.Store(true)
	first.hevc, second.hevc = 105, 116
	_, _ = first.WriteRTP(original, payload)
	_, _ = second.WriteRTP(original, payload)
	if a.last.PayloadType != 105 || b.last.PayloadType != 116 || original.PayloadType != 0 {
		t.Fatal("HEVC payload type crossed a route boundary")
	}
	second.hevc = 0
	b.last = rtp.Header{}
	_, _ = second.WriteRTP(original, payload)
	if b.last.Extension {
		t.Fatal("HEVC was sent on a baseline-only preview")
	}
	v.hevcActive.Store(false)
	a.fail = true
	if _, err := first.WriteRTP(original, payload); err != io.ErrClosedPipe {
		t.Fatal("masked active route failure")
	}
	a.handoff = func() { r.live.Store(next) }
	if _, err := first.WriteRTP(original, payload); err != nil {
		t.Fatal("late failure after cutover", err)
	}
	if _, err := second.WriteRTP(original, payload); err != io.ErrClosedPipe {
		t.Fatal("failed to switch error ownership")
	}
}
