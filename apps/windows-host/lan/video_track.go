package main

import (
	"errors"
	"sync/atomic"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type videoTrack struct {
	*webrtc.TrackLocalStaticRTP
	packetizer  rtp.Packetizer
	fraction    int64
	lastWrite   time.Time
	lastFrame   time.Duration
	playoutID   atomic.Uint32
	playoutMode atomic.Uint32
}

const playoutDelayURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

const (
	playoutUnset = iota
	playoutFast
	playoutAudio
	playoutAuto
)

// The 12-bit maximum is in units of 10 ms. Restore the full range when leaving interactive mode.
var playoutPayload = [...][3]byte{playoutFast: {}, playoutAudio: {0, 0, 10}, playoutAuto: {0, 15, 255}}

func (v *videoTrack) Bind(ctx webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	codec, err := v.TrackLocalStaticRTP.Bind(ctx)
	if err == nil {
		var id uint32
		for _, ext := range ctx.HeaderExtensions() {
			if ext.URI == playoutDelayURI && ext.ID > 0 && ext.ID <= 255 {
				id = uint32(ext.ID)
				break
			}
		}
		v.playoutID.Store(id)
	}
	return codec, err
}

func newVideoTrack() (*videoTrack, error) {
	track, err := webrtc.NewTrackLocalStaticRTP(h264Codec, "screen", "romate")
	if err != nil {
		return nil, err
	}
	return &videoTrack{TrackLocalStaticRTP: track,
		// Reserve the padded two-byte-profile extension within the existing 1200-byte RTP budget.
		packetizer: rtp.NewPacketizer(1200-12, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)}, nil
}

// The first RTP timestamp after a display change is the receiver's render boundary.
func (v *videoTrack) write(sample media.Sample) (uint32, error) {
	now := time.Now()
	if !v.lastWrite.IsZero() {
		frame, _ := sample.Metadata.(videoFrameInfo)
		if frame.gap > 0 {
			v.packetizer.SkipSamples(v.ticks(frame.gap))
		} else if gap := now.Sub(v.lastWrite) - v.lastFrame; !frame.encoderTimed && gap > 250*time.Millisecond {
			// Keep the clock advancing while replacing the capture process on display switch.
			v.packetizer.SkipSamples(v.ticks(gap))
		}
	}
	v.lastWrite, v.lastFrame = now, sample.Duration
	packets := v.packetizer.Packetize(sample.Data, v.ticks(sample.Duration))
	if len(packets) == 0 {
		return 0, errors.New("H.264 access unit produced no RTP packets")
	}
	var writes []error
	id, mode := uint8(v.playoutID.Load()), v.playoutMode.Load()
	// Spread large desktop frames over at most half a frame. Short cursor updates
	// go immediately, and a slow socket never accumulates extra pacing delay.
	window := min(sample.Duration/2, 8*time.Millisecond)
	for index, packet := range packets {
		if len(packets) >= 48 && index > 0 && index%16 == 0 {
			time.Sleep(time.Until(now.Add(window * time.Duration(index) / time.Duration(len(packets)))))
		}
		if id != 0 && mode != playoutUnset {
			if id > 14 {
				packet.Extension = true
				packet.ExtensionProfile = rtp.ExtensionProfileTwoByte
			}
			if err := packet.SetExtension(id, playoutPayload[mode][:]); err != nil {
				return 0, err
			}
		}
		if err := v.WriteRTP(packet); err != nil {
			writes = append(writes, err)
		}
	}
	return packets[0].Timestamp, errors.Join(writes...)
}

func (v *videoTrack) ticks(duration time.Duration) uint32 {
	ticks := duration.Nanoseconds()*90000 + v.fraction
	v.fraction = ticks % int64(time.Second)
	return uint32(ticks / int64(time.Second))
}
