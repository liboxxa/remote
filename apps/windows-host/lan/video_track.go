package main

import (
	"context"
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
	delivery    *deliveryMeter
	ctx         context.Context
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
	return &videoTrack{TrackLocalStaticRTP: track, ctx: context.Background(),
		// Playout delay and transport-cc fit even with two-byte extension IDs.
		packetizer: rtp.NewPacketizer(1200-16, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)}, nil
}

// Keep small cursor updates immediate. Larger pictures drain in short packet
// trains, leaving room for control and audio between trains. The cap bounds
// blocking in the serial encoder loop even after an abrupt link change.
func framePacing(duration time.Duration, packets, kbps int) (int, time.Duration) {
	if kbps <= 0 || kbps >= 45_000 || packets <= 6 {
		if packets < 48 {
			return 0, 0
		}
		return 16, min(duration/2, 8*time.Millisecond)
	}
	batch := min(12, max(6, kbps/1000))
	if kbps < 1200 {
		batch = 4
	}
	window := time.Duration(packets) * 8_800 * time.Millisecond / time.Duration(kbps)
	return batch, min(window, 320*time.Millisecond)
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
	batch, window := framePacing(sample.Duration, len(packets), v.delivery.estimate(now))
	for index, packet := range packets {
		if batch > 0 && index > 0 && index%batch == 0 {
			if wait := time.Until(now.Add(window * time.Duration(index) / time.Duration(len(packets)))); wait > 0 {
				select {
				case <-v.ctx.Done():
					return 0, v.ctx.Err()
				case <-time.After(wait):
				}
			}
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
