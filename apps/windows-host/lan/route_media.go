package main

import (
	"strings"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TrackLocalStaticRTP fans a packet out to every binding and returns their
// combined errors. A failed preview or a retiring transport must not cancel
// the shared capture. Playout and TWCC IDs are negotiated per peer too.
type routeTrack struct {
	webrtc.TrackLocal
	routes *sessionRoutes
	peer   *sessionPeer
}

type routeBinding struct {
	webrtc.TrackLocalContext
	writer *routeWriter
}

func (b routeBinding) WriteStream() webrtc.TrackLocalWriter { return b.writer }

func (t routeTrack) Bind(ctx webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	w := &routeWriter{TrackLocalWriter: ctx.WriteStream(), routes: t.routes, peer: t.peer}
	if video, ok := t.TrackLocal.(*videoTrack); ok {
		w.video = video
		for _, codec := range ctx.CodecParameters() {
			if strings.EqualFold(codec.MimeType, webrtc.MimeTypeH265) && codec.ClockRate == 90000 && codec.PayloadType >= 35 {
				if level := hevcLevel(codec.SDPFmtpLine); level > w.hevcLevel {
					w.hevcLevel, w.hevc = level, uint8(codec.PayloadType)
				}
			}
			if strings.EqualFold(codec.MimeType, webrtc.MimeTypeAV1) && codec.ClockRate == 90000 && codec.PayloadType >= 35 {
				if level := av1Level(codec.SDPFmtpLine); level > w.av1Level {
					w.av1Level, w.av1 = level, uint8(codec.PayloadType)
				}
			}
			if strings.EqualFold(codec.MimeType, webrtc.MimeTypeH264) && codec.ClockRate == 90000 &&
				codec.PayloadType >= 35 && accepts444(codec.SDPFmtpLine) {
				w.color = uint8(codec.PayloadType)
			}
		}
		for _, ext := range ctx.HeaderExtensions() {
			if ext.URI == playoutDelayURI && ext.ID > 0 && ext.ID <= 255 {
				w.playout = uint8(ext.ID)
				break
			}
		}
	}
	codec, err := t.TrackLocal.Bind(routeBinding{ctx, w})
	if err == nil && w.video != nil {
		t.peer.colorBound.Store(w.color != 0)
		t.peer.av1Bound.Store(int32(w.av1Level))
		t.peer.hevcBound.Store(int32(w.hevcLevel))
	}
	return codec, err
}

type routeWriter struct {
	webrtc.TrackLocalWriter
	routes    *sessionRoutes
	peer      *sessionPeer
	video     *videoTrack
	playout   uint8
	color     uint8
	av1       uint8
	av1Level  int
	hevc      uint8
	hevcLevel int
}

func (w *routeWriter) WriteRTP(original *rtp.Header, payload []byte) (int, error) {
	// Pion reuses the same header for all bindings. Delivery interceptors
	// append their own transport sequence numbers to the working copy.
	h := *original
	if original.Extensions != nil {
		h = original.Clone()
	}
	if w.video != nil && w.video.hevcActive.Load() {
		if w.hevc == 0 {
			return len(payload), nil
		}
		h.PayloadType = w.hevc
	} else if w.video != nil && w.video.av1Active.Load() {
		if w.av1 == 0 {
			return len(payload), nil
		}
		h.PayloadType = w.av1
	} else if w.video != nil && w.video.colorActive.Load() {
		// Never label a High 4:4:4 picture as baseline on an incompatible path.
		if w.color == 0 {
			return len(payload), nil
		}
		h.PayloadType = w.color
	}
	if id := w.playout; id != 0 {
		if mode := w.video.playoutMode.Load(); mode != playoutUnset {
			if id > 14 {
				h.Extension = true
				h.ExtensionProfile = rtp.ExtensionProfileTwoByte
			}
			if err := h.SetExtension(id, playoutPayload[mode][:]); err != nil {
				if w.routes.live.Load() != w.peer {
					return len(payload), nil
				}
				return 0, err
			}
		}
	}
	active := w.routes.live.Load() == w.peer
	n, err := w.TrackLocalWriter.WriteRTP(&h, payload)
	if err != nil && (!active || w.routes.live.Load() != w.peer) {
		return len(payload), nil
	}
	return n, err
}
