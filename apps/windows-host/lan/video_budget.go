package main

import "time"

// Capacity comes from transport feedback. Accumulated video bytes tell us
// whether a high playout delay could still be caused by sustained overload.
type videoBudget struct {
	kbps, peak, previousPeak, bytes int
	size                            uint32
	limit                           byte
	changed, since, peakAt          time.Time
	measured, slowSince             time.Time
}

func (q *videoQuality) encoderLimit(frame videoFrameInfo, bytes int, now time.Time) byte {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := &q.budget
	if b.since.IsZero() || now.Sub(b.since) > 3*time.Second {
		b.bytes, b.since = 0, now
	}
	b.bytes += bytes
	// Keep the preceding window too. A slightly smaller periodic refresh
	// must not make the next tiny inter-frame look like a cheap resize.
	if b.size != frame.resolution || !frame.encoderTimed || now.Sub(b.peakAt) > 40*time.Second {
		b.slowSince = time.Time{}
		b.size, b.peak, b.previousPeak, b.peakAt = frame.resolution, 0, 0, now
	} else if now.Sub(b.peakAt) >= 20*time.Second {
		b.previousPeak, b.peak, b.peakAt = b.peak, 0, now
	}
	b.peak = max(b.peak, bytes)
	b.kbps, b.measured = q.delivery.latest(now)
	// The capacity estimator can hold a sample while the desktop is idle.
	// Only a later, independent observation can confirm a sustained slowdown.
	if !b.slowRefresh(int(b.size), 650) || q.resolution != 'a' || q.fpsChoice != 'a' || q.rateChoice != 'a' {
		b.slowSince = time.Time{}
	} else if b.slowSince.IsZero() {
		b.slowSince = b.measured
	}
	if q.rateChoice != 'a' || b.kbps == 0 {
		b.limit = 0
		return 0
	}
	// Leave capacity for repairs, the audio track and data channels. Use
	// the same compact units as the private encoder pipe, never network input.
	kbps := b.kbps * 4 / 5
	// Avoid reconfiguring the live encoder on every small fluctuation.
	old := b.limitKbps()
	if old == 0 || kbps*10 <= old*7 ||
		now.Sub(b.changed) >= 2*time.Second && (kbps*10 <= old*9 || kbps*10 >= old*12) {
		switch {
		case kbps >= 80_000:
			b.limit = 0
		case kbps > 16_000:
			b.limit = byte(64 + (kbps-16_000)/1000)
		default:
			b.limit = byte(max(1, kbps/250))
		}
		b.changed = now
	}
	return b.limit
}

func (b *videoBudget) limitKbps() int {
	if b.limit > 64 {
		return (int(b.limit) - 48) * 1000
	}
	return int(b.limit) * 250
}

func (b *videoBudget) light(now time.Time) bool {
	elapsed := now.Sub(b.since)
	if elapsed < 750*time.Millisecond {
		return false
	}
	bytes := b.bytes
	b.since, b.bytes = now, 0
	return elapsed <= 3*time.Second && b.kbps > 0 &&
		int64(bytes)*8*2 < int64(b.kbps)*elapsed.Milliseconds()
}

// A resize generates an IDR. Estimate its wire time by area using an actual
// recent large picture, rather than equating a still image with a fast path.
func (b *videoBudget) canResize(tier int) bool {
	if b.kbps == 0 || int(b.size) != tier || tier >= 2 {
		return true
	}
	// The ladder is 1/2, 2/3, 1. Prioritize the first step for text.
	peak := int64(max(b.peak, b.previousPeak))
	if tier == 0 {
		return peak*8*16 <= int64(b.kbps)*9*440
	}
	return peak*8*9 <= int64(b.kbps)*4*340
}

func (b *videoBudget) slowRefresh(tier int, millis int64) bool {
	return b.kbps > 0 && int(b.size) == tier &&
		int64(max(b.peak, b.previousPeak))*8 > int64(b.kbps)*millis
}

func (b *videoBudget) overloaded(tier int, now time.Time) bool {
	return int(b.size) == tier && !b.slowSince.IsZero() &&
		b.measured.Sub(b.slowSince) >= 2*time.Second && now.Sub(b.measured) < 3*time.Second
}

func (b *videoBudget) canRaiseRate(modes videoModes, tier, size int) bool {
	if b.kbps == 0 {
		return true
	}
	// Mirror streamQuality / effectiveQuality in nvenc_probe.cpp in kbps.
	rates := [...]int{1000, 2200, 4000, 14000, 8000}
	switch {
	case modes&videoUltraHD != 0:
		rates = [...]int{4000, 9000, 36000, 80000, 50000}
	case modes&videoQuadHD != 0:
		rates = [...]int{3000, 6000, 22000, 48000, 32000}
	case modes&(videoFullHD|videoHighRefresh) != 0:
		rates = [...]int{1000, 2200, 11000, 26000, 16000}
	}
	if modes&videoResize != 0 && size < 2 {
		rates[0] = max(180, rates[0]/[2]int{8, 3}[size])
	}
	return b.kbps*4/5 > rates[tier]
}
