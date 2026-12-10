package main

import (
	"errors"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type videoTrack struct {
	*webrtc.TrackLocalStaticRTP
	packetizer rtp.Packetizer
	fraction   int64
	lastWrite  time.Time
	lastFrame  time.Duration
}

func newVideoTrack() (*videoTrack, error) {
	track, err := webrtc.NewTrackLocalStaticRTP(h264Codec, "screen", "romate")
	if err != nil {
		return nil, err
	}
	return &videoTrack{TrackLocalStaticRTP: track,
		packetizer: rtp.NewPacketizer(1200, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)}, nil
}

// The first RTP timestamp after a display change is the receiver's render boundary.
func (v *videoTrack) write(sample media.Sample) (uint32, error) {
	now := time.Now()
	if !v.lastWrite.IsZero() {
		// A hardware encoder can leave a gap when switching outputs. Keep video time
		// advancing with the Opus clock across that gap.
		if gap := now.Sub(v.lastWrite) - v.lastFrame; gap > 250*time.Millisecond {
			v.packetizer.SkipSamples(uint32(gap.Nanoseconds() * 90000 / int64(time.Second)))
		}
	}
	v.lastWrite, v.lastFrame = now, sample.Duration
	ticks := sample.Duration.Nanoseconds()*90000 + v.fraction
	v.fraction = ticks % int64(time.Second)
	packets := v.packetizer.Packetize(sample.Data, uint32(ticks/int64(time.Second)))
	if len(packets) == 0 {
		return 0, errors.New("H.264 access unit produced no RTP packets")
	}
	var writes []error
	for _, packet := range packets {
		if err := v.WriteRTP(packet); err != nil {
			writes = append(writes, err)
		}
	}
	return packets[0].Timestamp, errors.Join(writes...)
}
