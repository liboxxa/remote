package main

import (
	"bytes"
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
	payload     videoPayload
	fraction    int64
	lastWrite   time.Time
	lastFrame   time.Duration
	playoutMode atomic.Uint32
	colorActive atomic.Bool
	av1Active   atomic.Bool
	hevcActive  atomic.Bool
	delivery    *deliveryMeter
	nextRoute   atomic.Pointer[deliveryMeter]
	quality     *videoQuality
	// Only the serial capture loop owns the stream sequence adjustment.
	omitted     uint16
	retiredAt   time.Time
	awaitingIDR bool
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

// One RTP clock and sequence space must survive a codec change. Only
// the serial capture loop changes payloaders, always on a new capture.
type videoPayload struct {
	h264    codecs.H264Payloader
	av1     codecs.AV1Payloader
	hevc    codecs.H265Payloader
	main    bool
	h265    bool
	compact bool
}

func (p *videoPayload) useCodec(av1, hevc bool) {
	if p.main != av1 || p.h265 != hevc {
		// Discard cached parameter sets on a format switch. Keep the
		// packetizer itself so timestamps and sequence numbers continue.
		*p = videoPayload{main: av1, h265: hevc, hevc: codecs.H265Payloader{SkipAggregation: true}}
	}
}

func (p *videoPayload) Payload(mtu uint16, data []byte) [][]byte {
	if p.h265 {
		return p.hevc.Payload(mtu, data)
	}
	if p.main {
		return p.av1.Payload(mtu, data)
	}
	if p.compact {
		mtu = compactH264MTU(mtu, data)
	}
	return p.h264.Payload(mtu, data)
}

// A compact desktop update often has three full fragments and a short
// tail. Balance a single non-IDR slice across the same four FU-A packets
// so all three intervals can qualify for the normal delivery estimator.
func compactH264MTU(mtu uint16, data []byte) uint16 {
	if len(data) < 4*minTrainPayload || len(data) > 4*int(mtu) {
		return mtu
	}
	start := []byte{0, 0, 1}
	nal, ok := bytes.CutPrefix(data, start)
	if !ok {
		nal, ok = bytes.CutPrefix(data, []byte{0, 0, 0, 1})
	}
	if !ok || nal[0]&31 != 1 || bytes.Contains(nal, start) {
		return mtu
	}
	body := len(nal) - 1
	if body < 4*minTrainPayload || body <= 3*(int(mtu)-2) || body > 4*(int(mtu)-2) {
		return mtu
	}
	return uint16((body+3)/4 + 2)
}

func newVideoTrack() (*videoTrack, error) {
	track, err := webrtc.NewTrackLocalStaticRTP(h264Codec, "screen", "remote")
	if err != nil {
		return nil, err
	}
	v := &videoTrack{TrackLocalStaticRTP: track, ctx: context.Background()}
	// Playout delay and transport-cc fit even with two-byte extension IDs.
	v.packetizer = rtp.NewPacketizer(1200-16, 0, 0, &v.payload, rtp.NewRandomSequencer(), 90000)
	return v, nil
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
	// A short train must still contain enough packets to measure a fast
	// path when bandwidth returns. Below 500 kbps bound the initial burst.
	if kbps < 500 {
		batch = 4
	}
	bits := 8800
	limit := 320 * time.Millisecond
	if kbps < 3000 {
		// On a thin link a single desktop refresh can take several frame
		// intervals. Include the transport overhead and leave headroom
		// between short trains for SCTP, audio and repairs.
		bits = 10_200
		limit = 1200 * time.Millisecond
	}
	window := time.Duration(packets*bits) * time.Millisecond / time.Duration(kbps)
	return batch, min(window, limit)
}

// A full desktop IDR can be much larger than the previous second of
// changes. After a quiet interval, use its first real RTP packets to test
// the old estimate. No synthetic traffic or extra queue on the audio path.
type framePacer struct {
	meter                 *deliveryMeter
	start, next, deadline time.Time
	batch, packets, rate  int
	window                time.Duration
	probing, recheckSlow  bool
}

func newFramePacer(meter *deliveryMeter, now time.Time, duration time.Duration, packets int, compact bool) framePacer {
	rate, measured, _ := meter.pacingSample(now)
	batch, window := framePacing(duration, packets, rate)
	probing := packets >= 64 && rate >= 3000 && rate < 40_000 && now.Sub(measured) > 350*time.Millisecond
	if probing {
		batch = 6
	}
	// After a narrow path recovers, the first six packets of a small
	// moving picture can all arrive in one or two timestamp buckets.
	// Space three pairs inside the existing pacing window so the receiver
	// can measure the return of capacity without sending extra bytes.
	// Keep sampling until the compact tier is actually left. Even a fast
	// first estimate needs independent confirmation before a resize.
	short := compact && packets >= 4 && packets < 6 && rate >= 250
	recheckSlow := (short || packets >= 6 && packets <= 32 && rate >= 500 && rate < 3000) &&
		now.Sub(measured) > 350*time.Millisecond
	return framePacer{meter: meter, start: now, next: now, deadline: now.Add(3600 * time.Millisecond),
		batch: batch, packets: packets, rate: rate, window: window, probing: probing, recheckSlow: recheckSlow}
}

func (p *framePacer) wait(index int, now time.Time) time.Duration {
	if p.recheckSlow {
		stride := 2
		if p.packets < 6 {
			stride = 1
		}
		if index == stride || index == 2*stride {
			return p.start.Add(time.Duration(index/stride) * 1700 * time.Microsecond).Sub(now)
		}
	}
	if p.batch == 0 || index == 0 || index%p.batch != 0 || !now.Before(p.deadline) {
		return 0
	}
	if p.packets < 64 || p.rate == 0 {
		return p.start.Add(p.window * time.Duration(index) / time.Duration(p.packets)).Sub(now)
	}
	rate, _, sent := p.meter.pacingSample(now)
	if p.probing && (!sent.Before(p.start) || now.Sub(p.start) >= 320*time.Millisecond) {
		p.probing = false
	}
	// A slow observation can arrive halfway through a large refresh.
	// Never catch up by flooding the remainder of that same picture.
	if rate > 0 && rate < 3000 && rate < p.rate {
		p.rate = rate
		p.probing = false
		p.next = now
	}
	step := p.window * time.Duration(p.batch) / time.Duration(p.packets)
	if p.probing {
		step = 40 * time.Millisecond
	} else if p.rate < 3000 {
		step = min(time.Duration(p.batch*10200)*time.Millisecond/time.Duration(p.rate),
			3600*time.Millisecond*time.Duration(p.batch)/time.Duration(p.packets))
	}
	p.next = p.next.Add(step)
	if p.next.Before(now) {
		p.next = now
	}
	return min(p.next.Sub(now), p.deadline.Sub(now))
}

func (v *videoTrack) meter() *deliveryMeter {
	if next := v.nextRoute.Load(); next != nil {
		return next
	}
	return v.delivery
}

// Re-check after every feedback advance, including mid-IDR. A receiver
// that stops reporting or changes network cannot block the send loop.
func (p *framePacer) boundFlight(ctx context.Context) error {
	// A string of medium P pictures can exceed the same flight allowance
	// as one IDR. Leave only cursor-sized updates off this wait path.
	if p.packets < 6 || p.meter == nil {
		return nil
	}
	for {
		now := time.Now()
		if !now.Before(p.deadline) {
			return nil
		}
		advance := p.meter.waitForReport(now, p.packets)
		if advance == nil {
			return nil
		}
		select {
		case <-advance:
		case <-time.After(min(120*time.Millisecond, p.deadline.Sub(now))):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// If a large picture has become unusable in flight, stop filling the route
// with its tail. Require a confirmed, fresh capacity measurement and an
// encoder capable of replacing it at a smaller size in the same capture.
func (v *videoTrack) retireLargeFrame(frame videoFrameInfo, remaining int, now time.Time) bool {
	if v.quality == nil || !frame.encoderTimed || frame.resolution == 3 || frame.width == 0 ||
		remaining < 24 || now.Sub(v.retiredAt) < 8*time.Second {
		return false
	}
	rate, measured := v.meter().latest(now)
	if rate == 0 || rate > 1200 || now.Sub(measured) > 900*time.Millisecond || remaining*9600 < rate*550 {
		return false
	}
	q := v.quality
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.modes.largeCompact() || q.rateChoice != 'a' || q.resolution != 'a' || q.fpsChoice != 'a' {
		return false
	}
	q.reduceForRecovery(now)
	q.compact, q.keyframe = true, true
	v.retiredAt, v.awaitingIDR = now, true
	v.omitted += uint16(remaining)
	return true
}

func startsRefresh(data []byte, frame videoFrameInfo) bool {
	if len(data) == 0 {
		return false
	}
	if frame.av1Active {
		// N marks the beginning of a new AV1 coded video sequence.
		return data[0]&0x88 == 0x08
	}
	if frame.hevcActive {
		// RFC 7798 single NAL or start of a fragmented IDR. No
		// aggregation or decoding order number is used by this sender.
		if len(data) < 3 {
			return false
		}
		kind := (data[0] >> 1) & 63
		if kind == 49 && data[2]&0x80 != 0 {
			kind = data[2] & 63
		}
		return kind == 19 || kind == 20
	}
	return data[0]&31 == 5 || data[0]&31 == 28 && len(data) > 1 && data[1]&0x9f == 0x85
}

// A P picture can reference the incomplete picture. Discard it and any
// already queued full-size refresh. If a driver rejects the requested size,
// allow an independent picture at the old size after a short grace period.
func (v *videoTrack) acceptRefresh(packets []*rtp.Packet, frame videoFrameInfo, now time.Time) bool {
	if !v.awaitingIDR {
		return true
	}
	if !frame.encoderTimed || frame.resolution == 3 || now.Sub(v.retiredAt) >= 450*time.Millisecond {
		for _, packet := range packets {
			if startsRefresh(packet.Payload, frame) {
				v.awaitingIDR = false
				return true
			}
		}
	}
	v.omitted += uint16(len(packets))
	v.quality.requestKeyframe(now)
	return false
}

// The first RTP timestamp after a display change is the receiver's render boundary.
func (v *videoTrack) write(sample media.Sample) (uint32, error) {
	now := time.Now()
	frame, _ := sample.Metadata.(videoFrameInfo)
	if !v.lastWrite.IsZero() {
		if frame.gap > 0 {
			v.packetizer.SkipSamples(v.ticks(frame.gap))
		} else if gap := now.Sub(v.lastWrite) - v.lastFrame; !frame.encoderTimed && gap > 250*time.Millisecond {
			// Keep the clock advancing while replacing the capture process on display switch.
			v.packetizer.SkipSamples(v.ticks(gap))
		}
	}
	v.lastWrite, v.lastFrame = now, sample.Duration
	v.payload.useCodec(frame.av1Active, frame.hevcActive)
	v.payload.compact = frame.resolution == 3
	packets := v.packetizer.Packetize(sample.Data, v.ticks(sample.Duration))
	if len(packets) == 0 {
		return 0, errors.New("video access unit produced no RTP packets")
	}
	if !v.acceptRefresh(packets, frame, now) {
		// A live but unresponsive driver can keep emitting dependent
		// pictures indefinitely. Use the same visible, input-suspended
		// recovery as a lost capture, and still require an IDR on reopen.
		if now.Sub(v.retiredAt) >= 2500*time.Millisecond {
			return 0, errCaptureUnavailable
		}
		return 0, errSkipVideo
	}
	var writes []error
	v.colorActive.Store(frame.colorActive)
	v.av1Active.Store(frame.av1Active)
	v.hevcActive.Store(frame.hevcActive)
	pacer := newFramePacer(v.meter(), now, sample.Duration, len(packets), v.payload.compact)
	if pacer.meter != nil && len(packets) > repairGroupSize {
		pacer.meter.noteRepairEnd(&packets[len(packets)-1].Header, v.omitted)
	}
	for index, packet := range packets {
		if index%6 == 0 {
			if err := pacer.boundFlight(v.ctx); err != nil {
				return 0, err
			}
		}
		if wait := pacer.wait(index, time.Now()); wait > 0 {
			select {
			case <-v.ctx.Done():
				return 0, v.ctx.Err()
			case <-time.After(wait):
			}
		}
		if index%6 == 0 && v.retireLargeFrame(frame, len(packets)-index, time.Now()) {
			return 0, errSkipVideo
		}
		// Packetize reserved the entire frame. Keep the next wire sequence
		// contiguous so NACK cannot request data that was never transmitted.
		packet.SequenceNumber -= v.omitted
		if err := v.WriteRTP(packet); err != nil {
			writes = append(writes, err)
		}
	}
	if v.quality != nil && frame.encoderTimed && frame.resolution == 2 && frame.width > 2560 && len(packets) >= 32 {
		if end := time.Now(); end.Sub(now) >= 90*time.Millisecond && len(writes) == 0 {
			v.quality.sentLargePicture(now, end)
		}
	}
	return packets[0].Timestamp, errors.Join(writes...)
}

func (v *videoTrack) ticks(duration time.Duration) uint32 {
	ticks := duration.Nanoseconds()*90000 + v.fraction
	v.fraction = ticks % int64(time.Second)
	return uint32(ticks / int64(time.Second))
}
