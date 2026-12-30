package main

import (
	"strconv"
	"time"
)

// A fast decoder can offer the wider NVENC range. Level 5.1/5.2/6.0
// Baseline stops at 240 Mbps. High 4:4:4 has a higher profile bound.
func (m videoModes) maximumKbps() int {
	if m&(videoIndependent|videoWideRate) == videoIndependent|videoWideRate {
		if m&videoColorActive != 0 {
			if m.supports(quality120) {
				return 500_000
			}
			if m.supports(quality60) {
				return 300_000
			}
			return 150_000
		}
		if m.supports(quality60) {
			return 240_000
		}
		return 150_000
	}
	return m.tierKbps()
}

func (m videoModes) tierKbps() int {
	switch {
	case m&videoIndependent == 0:
		return 0
	case m&videoUltraHD120 != 0:
		return 80000
	case m&(videoUltraHD60|videoHEVCActive) == videoUltraHD60|videoHEVCActive:
		return 40000
	case m&videoUltraHD60 != 0:
		return 50000
	case m&videoUltraHD != 0:
		return 36000
	case m&videoQuadHD120 != 0:
		return 48000
	case m&videoQuadHD != 0:
		return 32000
	case m&videoHighRefresh != 0:
		return 26000
	case m&videoFullHD != 0:
		return 16000
	}
	return 4000
}

func (q *videoQuality) limitStatus() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	maximum := q.modes.maximumKbps()
	return "quality/limit/" + strconv.Itoa(min(q.limitKbps, maximum)) + "/" + strconv.Itoa(maximum)
}

// These fields describe what the host is asking the encoder to do. They
// never replace the user's selection or the encoder's applied settings.
func (q *videoQuality) guardStatus() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	reason, kbps, limited := 0, q.budget.limitKbps(), 0
	if q.stallCap != nil {
		reason = 1
		if q.cadenceOnly {
			reason = 2
		}
	}
	if q.budget.guard.active || q.budget.playout.ceiling() != 0 {
		limited = 1
	}
	if kbps >= q.modes.tierKbps() || q.limitKbps != 0 && kbps >= q.limitKbps {
		kbps = 0
	}
	return "quality/guard/" + strconv.Itoa(reason) + "/" + strconv.Itoa(kbps) + "/" + strconv.Itoa(limited)
}

func limitCode(kbps int) byte {
	switch {
	case kbps <= 0 || kbps >= 80000:
		return 0
	case kbps > 16000:
		return byte(64 + (kbps-16000)/1000)
	default:
		return byte(max(1, kbps/250))
	}
}

// Capacity comes from transport feedback. Accumulated video bytes tell us
// whether a high playout delay could still be caused by sustained overload.
type videoBudget struct {
	kbps, peak, previousPeak, bytes int
	wideKbps                        int
	size                            uint32
	limit                           byte
	changed, since, peakAt          time.Time
	measured, slowSince             time.Time
	recoveredAt, narrowAt           time.Time
	narrowKbps                      int
	guard                           detailGuard
	playout                         playoutPressure
}

// A large picture can overshoot a narrow ceiling
// even at maximum quantization. A new, confirmed transport collapse or
// matching receiver pressure allows a temporary size and cadence limit.
// Never infer low capacity from how few bytes an idle desktop produces.
type detailGuard struct {
	active, half, severe bool
	pressure, loaded     time.Time
	cadence, size, exit  time.Time
}

// Consume a non-overlapping send window and report whether it was light.
func (b *videoBudget) observeLoad(now time.Time, delay routeDelay, loss, rtt, buffer, nacks int) bool {
	g := &b.guard
	if loss >= 35 || buffer >= 180 || nacks >= 12 && buffer >= 50 {
		g.pressure = now
	}
	// A connection that starts narrow has no previous high rate to fall
	// from. Detect a full uplink before packet loss or playout delay grows.
	// High baseline RTT and a single expensive IDR are not sufficient.
	age, bits := now.Sub(b.since), int64(b.bytes)*8
	if age >= 750*time.Millisecond {
		b.since, b.bytes = now, 0
	}
	if b.kbps <= 0 || age < 750*time.Millisecond || age > 3*time.Second {
		g.loaded = time.Time{}
		return false
	}
	capacity := int64(b.kbps) * age.Milliseconds()
	if b.kbps <= 2000 && now.Sub(b.measured) <= time.Second &&
		delay.valid && rtt >= delay.rtt+75 && bits*100 >= capacity*85 {
		if gap := now.Sub(g.loaded); gap >= qualityCadence && gap <= 2200*time.Millisecond {
			g.pressure = now
		}
		g.loaded = now
	} else {
		g.loaded = time.Time{}
	}
	return bits*2 < capacity
}

// Repeated frames with one estimate cannot show sustained recovery.
func recoveredDetail(since *time.Time, enough bool, measured time.Time) bool {
	if !enough {
		*since = time.Time{}
	} else if since.IsZero() {
		*since = measured
	} else if measured.Sub(*since) >= 500*time.Millisecond {
		*since = time.Time{}
		return true
	}
	return false
}

func (q *videoQuality) protectDetail(now time.Time, previous int) {
	b := &q.budget
	g := &b.guard
	automatic := q.rateChoice == 'a' && q.fpsChoice == 'a' && q.resolution == 'a' && q.modes&videoResize != 0
	demanding := automatic || q.rateChoice >= '2' && q.rateChoice <= '4' ||
		q.resolution != 'a' && q.fpsChoice >= '3' && q.fpsChoice <= '5'
	if !demanding || b.kbps == 0 || q.modes&videoIndependent == 0 {
		*g = detailGuard{}
		return
	}
	if now.Sub(b.measured) > time.Second {
		g.cadence, g.size, g.exit = time.Time{}, time.Time{}, time.Time{}
		return
	}
	if b.kbps <= 2000 && (previous >= 4*b.kbps || now.Sub(g.pressure) <= 2500*time.Millisecond || q.stallCap != nil) {
		g.active = true
	}
	if !g.active {
		return
	}
	// A change of size generates a keyframe. Do not bounce between two
	// sizes when transport estimates straddle a threshold. Bursts of
	// scrolling text can still overload 1 Mbps at 720p even at maximum QP.
	g.severe = g.severe || b.kbps <= 700
	g.half = g.half || b.kbps <= 1100
	if recoveredDetail(&g.cadence, g.severe && b.kbps >= 950, b.measured) {
		g.severe = false
	}
	if recoveredDetail(&g.size, g.half && b.kbps >= 1450, b.measured) {
		g.half = false
	}
	if recoveredDetail(&g.exit, b.kbps >= 2600, b.measured) {
		*g = detailGuard{}
	}
}

// The paired encoder understands a one-byte prefix followed by seven
// bits, in whole Mbps. A plain ceiling command clears any previous boost.
func appendCeiling(dst []byte, limit byte, wideMbps int) []byte {
	if wideMbps > 0 && wideMbps <= 500 {
		return append(dst, byte(1+wideMbps/128), 0x80|byte(wideMbps%128))
	}
	return append(dst, 0x80|limit)
}

// Only a user-specified ceiling above the top tier may spend extra
// bandwidth. Require clean decoder reports and locally matched fast TWCC
// samples. Raising is incremental. A single bad report cancels the lift.
func (q *videoQuality) advanceWideRate(now time.Time, loss, rtt, buffer, nacks, dropped, load int) {
	b, m := &q.budget, q.delivery
	previous := b.wideKbps
	b.wideKbps = 0
	if q.modes&videoWideRate == 0 || q.limitKbps <= q.modes.tierKbps() || m == nil || b.playout.ceiling() != 0 ||
		q.stallCap != nil || q.stableWindows < 2 || rtt < 0 || rtt > 45 || loss > 1 || buffer < 0 ||
		buffer > 75 || nacks < 0 || nacks > 1 || dropped < 0 || dropped > 5 || load < 0 || load > 700 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.kbps <= q.modes.tierKbps() || now.Sub(m.updated) > time.Second || now.Sub(m.fastReport) > time.Second {
		return
	}
	m.wideUntil = now.Add(2400 * time.Millisecond)
	ceiling := min(m.kbps*4/5, q.limitKbps, q.modes.maximumKbps())
	from := max(q.modes.tierKbps(), previous)
	b.wideKbps = min(ceiling, from+max(10_000, from/3))
}

func (q *videoQuality) wideRate(modes videoModes, rate, fps, resolution int, now time.Time) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if modes&videoWideRate == 0 || q.stallCap != nil || q.budget.playout.ceiling() != 0 || q.stableWindows < 2 || resolution != 2 ||
		q.budget.wideKbps == 0 || now.Sub(q.lastFeedback) >= 2400*time.Millisecond ||
		pictureRate(modes, rate, resolution) != modes.tierKbps() {
		return 0
	}
	// One access unit is bounded at one MiB. Leave room for IDRs and
	// the VBV transient on reconfiguration (at most 5 Mbit/frame).
	kbps := min(q.limitKbps, q.budget.wideKbps, modes.maximumKbps(), qualityFPS[fps]*5000)
	if kbps <= modes.tierKbps() || q.delivery.pacingRate(now) < kbps {
		return 0
	}
	return kbps / 1000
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
	previousRate := b.kbps
	b.kbps, b.measured = q.delivery.latest(now)
	if q.modes&videoIndependent != 0 {
		b.playout.checkTransport(q.delivery, now)
	}
	q.protectDetail(now, previousRate)
	// Packet-train estimates can climb through several intermediate
	// values. Keep one fresh low observation across that short ramp.
	if b.kbps < 8000 {
		b.recoveredAt = time.Time{}
		if b.kbps > 0 && b.kbps <= 2500 && now.Sub(b.measured) < time.Second {
			b.narrowAt, b.narrowKbps = b.measured, b.kbps
		}
	} else if b.narrowKbps > 0 && b.kbps >= 4*b.narrowKbps && now.Sub(b.measured) < time.Second &&
		b.measured.Sub(b.narrowAt) <= 6*time.Second {
		b.recoveredAt, b.narrowKbps = b.measured, 0
	}
	// On a bandwidth cliff, complete-frame reports can stop arriving.
	// The rolling packet-train estimate already requires confirmation.
	// A refresh taking more than a second after a fourfold drop can
	// starve even the heartbeat if we wait for another decoded picture.
	if q.modes&videoIndependent != 0 && previousRate >= 4*b.kbps &&
		b.slowRefresh(int(b.size), 1000) && now.Sub(b.measured) <= time.Second {
		q.reduceForRecovery(now)
	}
	// Half of a 4K desktop is still a 1080p IDR. On a sub-Mbps uplink
	// even that can take longer to drain than the interval between clicks.
	// Enter only on confirmed capacity. Keep the intermediate half-size
	// step on the way back and do not change a manual selection.
	if !q.modes.largeCompact() || q.resolution != 'a' || q.rateChoice != 'a' || q.fpsChoice != 'a' {
		q.compact = false
	} else if q.compact {
		q.spatial = autoVideoTier{}
		if b.kbps == 0 || b.kbps >= 1750 && now.Sub(b.measured) < time.Second {
			q.compact = false
		}
	} else if b.kbps > 0 && b.kbps <= 1200 && now.Sub(b.measured) < time.Second &&
		(b.kbps <= 750 || q.modes&videoUltraHD != 0) {
		q.compact = true
		q.reduceForRecovery(now)
	}
	// The capacity estimator can hold a sample while the desktop is idle.
	// Only a later, independent observation can confirm a sustained slowdown.
	if !b.slowRefresh(int(b.size), 650) || q.resolution != 'a' || q.fpsChoice != 'a' || q.rateChoice != 'a' {
		b.slowSince = time.Time{}
	} else if b.slowSince.IsZero() {
		b.slowSince = b.measured
	}
	flight := q.controlFlight(now)
	playout := b.playout.ceiling()
	if b.kbps == 0 && playout == 0 {
		b.limit = 0
		return limitCode(q.limitKbps)
	}
	// Leave capacity for repairs, the audio track and data channels. Use
	// the same compact units as the private encoder pipe, never network input.
	kbps := b.kbps * 4 / 5
	if playout > 0 && (kbps == 0 || playout < kbps) {
		kbps = playout
	}
	// A path can drain an individual train quickly and still take a long
	// time to return its receipt. Budget large moving pictures against
	// usable flight credit as well. Without this, the serial writer stalls
	// the capture pipe and the receiver compensates with a growing buffer.
	// Match the 35 ms fast receipt threshold used by flightWindow. Even a
	// 43 ms path can stall a 26 Mbps stream on a 72 KiB unconfirmed tail.
	if b.kbps >= 3000 && q.delay.valid && q.delay.rtt >= 35 && q.lastFeedback.Add(3*time.Second).After(now) &&
		max(b.peak, b.previousPeak) >= 32*1024 {
		// Reserve time for transport feedback batching, and 12% for
		// headers and deviation between pictures. Preserve text at high RTT.
		flightRate := flight * 8 * 88 / (100 * (q.delay.rtt + 24))
		kbps = min(kbps, max(1500, flightRate))
	}
	// Avoid reconfiguring the live encoder on every small fluctuation.
	old := b.limitKbps()
	if b.guard.active && !b.guard.exit.IsZero() && old > 0 {
		kbps = min(kbps, old)
	}
	if old == 0 || playout != 0 && old > playout || kbps*10 <= old*7 ||
		now.Sub(b.changed) >= 2*time.Second && (kbps*10 <= old*9 || kbps*10 >= old*12) {
		b.limit = limitCode(kbps)
		b.changed = now
	}
	if manual := limitCode(q.limitKbps); manual > 0 && (b.limit == 0 || manual < b.limit) {
		return manual
	}
	return b.limit
}

// Only large sources can retire an oversized picture mid-flight on a
// capacity estimate alone. FHD uses the separate detail guard.
func (m videoModes) largeCompact() bool {
	return m&videoCompact != 0 && m&(videoQuadHD|videoUltraHD) != 0
}

func (b *videoBudget) limitKbps() int {
	if b.limit > 64 {
		return (int(b.limit) - 48) * 1000
	}
	return int(b.limit) * 250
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

// An UHD source sent at half width occupies 1080p. Paying the full UHD
// bitrate at this size creates needlessly large bursts and decoder load.
// Size and ceiling go to the encoder in the same command.
func (q *videoQuality) scaledLimit(limit byte, modes videoModes, rate, size int) byte {
	if modes&videoResize == 0 || size == 2 || rate == 0 || modes&(videoUltraHD|videoQuadHD) == 0 {
		return limit
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.rateChoice == 'a' {
		if scaled := limitCode(pictureRate(modes, rate, size)); scaled > 0 && (limit == 0 || scaled < limit) {
			return scaled
		}
	}
	return limit
}

func pictureRate(modes videoModes, tier, size int) int {
	// Mirror streamQuality / effectiveQuality in nvenc_probe.cpp in kbps.
	rates := [...]int{1000, 2200, 4000, 14000, 8000}
	switch {
	case modes&videoResize != 0 && tier > 0 && size != 2 && modes&(videoUltraHD|videoQuadHD) != 0:
		switch {
		case size == 3:
			rates = [...]int{250, 500, 1000, 3000, 2000}
		case size == 1 && modes&videoUltraHD != 0:
			rates = [...]int{3000, 6000, 22000, 48000, 32000}
		case size == 0 && modes&videoUltraHD == 0:
			rates = [...]int{1000, 2250, 6000, 16000, 10000}
		default:
			rates = [...]int{1000, 3250, 11000, 26000, 16000}
		}
	case modes&videoUltraHD != 0:
		rates = [...]int{4000, 9000, 36000, 80000, 50000}
		if modes&videoHEVCActive != 0 {
			rates[quality60] = 40000
		}
	case modes&videoQuadHD != 0:
		rates = [...]int{3000, 6000, 22000, 48000, 32000}
	case modes&(videoFullHD|videoHighRefresh) != 0:
		rates = [...]int{1000, 2200, 11000, 26000, 16000}
	}
	if modes&videoResize != 0 && size != 2 {
		rates[0] = max(180, rates[0]/[4]int{8, 3, 1, 16}[size])
	}
	return rates[tier]
}

func (b *videoBudget) canRaiseRate(modes videoModes, tier, size int) bool {
	return b.kbps == 0 || b.kbps*4/5 > pictureRate(modes, tier, size)
}
