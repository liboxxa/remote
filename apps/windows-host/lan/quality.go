package main

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	qualityAuto    = "a"
	qualityLow     = 0
	qualityHigh    = 2
	quality120     = 3
	quality60      = 4
	quality144     = 5 // cadence only, never a bitrate index
	qualityCadence = 900 * time.Millisecond
)

var qualityFPS = [...]int{15, 24, 30, 120, 60, 144}

type videoModes uint32

const (
	videoFullHD videoModes = 1 << iota
	videoHighRefresh
	videoIndependent
	videoUltraHD
	videoResize
	videoQuadHD
	videoUltraHD60
	videoEmbeddedCursor
	videoQHD1600
	videoUltraHD120
	videoQuadHD120
	videoQHD1600At120
	videoCompact // local RMA7 extension, not a selectable remote tier
	video144     // actual encoder cadence flag, 1080p opt-in on the offer
	videoQuadHD144
	videoQHD1600At144
	videoUltraHD144
	videoColorCap     // H.264 High 4:4:4 supported alongside the baseline track
	videoColorActive  // encoding High 4:4:4 in this capture
	videoWideRate     // opt-in NVENC rate extension, never an automatic default
	videoAV1Cap       // Main 8-bit alongside the baseline H.264 track
	videoAV1Active    // current RMA7 access units are low-overhead AV1
	videoAV1Large     // receiver also tested Main level 5.2 up to 4K60
	videoHEVCCap      // HEVC Main, tier 0, single RTP stream
	videoHEVCActive   // current RMA7 access units are HEVC Annex B
	videoHEVCLarge    // Main level 5.1, up to 4K60
	videoCaptureClock // local capture tick, used only for negotiated click feedback
)

func (m videoModes) allows144(offered videoModes, height uint32) bool {
	switch {
	case m&videoUltraHD != 0:
		return m&videoUltraHD120 != 0 && offered&videoUltraHD144 != 0
	case m&videoQuadHD != 0:
		return m&videoQuadHD120 != 0 && offered&videoQuadHD144 != 0 &&
			(height <= 1440 || offered&videoQHD1600At144 != 0)
	default:
		return m&(videoFullHD|videoHighRefresh) == videoFullHD|videoHighRefresh
	}
}

func (m videoModes) supports(tier uint32) bool {
	switch tier {
	case quality144:
		return m&video144 != 0 && m&videoIndependent != 0
	case quality120:
		return m&(videoHighRefresh|videoUltraHD120|videoQuadHD120) != 0
	case quality60:
		return m&(videoFullHD|videoQuadHD|videoUltraHD60) != 0
	default:
		return tier <= qualityHigh
	}
}

type videoQuality struct {
	lastInteraction atomic.Int64
	viewport        int
	detailUntil     time.Time
	busyDecoder     int
	largePictures   pictureDelays
	// Used only by the serial capture loop, across reopens of this session.
	prepared      *preparedVideo
	failedBackend int
	lastHang      time.Time
	forceGDI      bool

	mu              sync.Mutex
	commands        *encoderCommands
	delivery        *deliveryMeter
	budget          videoBudget
	available       bool
	modes           videoModes
	mode            string
	rateChoice      byte
	fpsChoice       byte
	resolution      byte
	guardScale      guardedResize
	manualScale     *guardedResize
	limitKbps       int
	compact         bool
	target          int
	revision        uint64
	startupReduced  bool
	startingLow     bool
	lastStallRescue time.Time
	retryHighAfter  time.Time
	retryFPSAfter   time.Time
	narrow          bandwidthProbe
	stallCap        *autoVideoTier
	decoderOverruns int
	cadenceOnly     bool
	lastFeedback    time.Time
	delay           routeDelay
	rttAnchor       int
	stableRTTCount  int
	stableWindows   int
	poor, good      int
	fpsTarget       autoVideoTier
	spatial         autoVideoTier
	encoder         encoderWindow
	resizeHold      int
	lastKeyframe    time.Time
	keyframe        bool
}

// Track the lower envelope of both delays. A long propagation time or a
// receiver that deliberately buffers more is not, by itself, congestion.
type routeDelay struct {
	rtt, buffer int
	valid       bool
}

func (d *routeDelay) queued(rtt, buffer int) bool {
	if rtt < 0 || buffer < 0 {
		return false
	}
	if !d.valid {
		*d = routeDelay{rtt, buffer, true}
		return false
	}
	rising := rtt >= d.rtt+75 && buffer >= max(80, d.buffer+45)
	// Follow a permanently changed baseline slowly, drain immediately.
	d.rtt, d.buffer = min(rtt, d.rtt+5), min(buffer, d.buffer+3)
	return rising
}

// A low bitrate at half size can fit a link on which even the first resize
// stops decoding. Keep this backoff independent of decoder and GPU pressure.
type bandwidthProbe struct {
	raised, failed, holdUntil time.Time
	resizeAfter               time.Time
}

func (q *videoQuality) holdNarrowLink(loss, buffer, nacks int) bool {
	p, now := &q.narrow, q.lastFeedback
	if now.Before(p.holdUntil) {
		return true
	}
	if q.spatial.tier != 1 || p.raised.IsZero() || now.Sub(p.raised) > 4*time.Second ||
		loss < 150 || nacks < 12 || buffer < 90 {
		return false
	}
	// Waiting for five more reports does not work when no more complete
	// pictures reach the decoder. Undo this automatic probe immediately.
	wait := 12 * time.Second
	if !p.failed.IsZero() && now.Sub(p.failed) < time.Minute {
		wait = 35 * time.Second
	}
	*p = bandwidthProbe{failed: now, holdUntil: now.Add(wait)}
	q.startingLow = false
	q.target, q.poor, q.good = qualityLow, 0, 0
	q.fpsTarget, q.spatial = autoVideoTier{tier: qualityLow}, autoVideoTier{tier: qualityLow}
	q.stableWindows = 0
	return true
}

func (q *videoQuality) resetPathFeedback() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.resetFeedback()
}

func (q *videoQuality) resetFeedback() {
	// Re-estimate the route on fresh reports. Preserve selections and
	// cooldowns caused by local encoding or decoding limits.
	q.narrow = bandwidthProbe{}
	q.delivery.reset()
	q.compact = false
	q.busyDecoder = 0
	q.largePictures = pictureDelays{}
	q.budget = videoBudget{}
	q.guardScale = guardedResize{}
	q.manualScale = nil
	q.lastFeedback = time.Time{}
	q.stableWindows = 0
}

// A healthy network can still be carrying a fraction of the requested FPS.
// Measure encoder lateness against media time, excluding intentional idle gaps.
type encoderWindow struct {
	elapsed, late time.Duration
	delays        int
}

func (w *encoderWindow) frame(duration, gap time.Duration) {
	if duration <= 0 || duration+gap >= 200*time.Millisecond {
		return
	}
	w.elapsed += duration + gap
	w.late += gap
	if gap > 0 {
		w.delays++
	}
}

func (w encoderWindow) limited() bool {
	return w.elapsed >= 500*time.Millisecond && w.delays >= 3 && 4*w.late > w.elapsed
}

type autoVideoTier struct {
	tier       int
	poor, good int
}

func (a *autoVideoTier) observe(pressure, healthy bool, down, up, high int) {
	switch {
	case pressure:
		a.poor, a.good = a.poor+1, 0
		if a.poor == down {
			if a.tier == quality120 {
				a.tier = quality60
			} else if a.tier == quality60 {
				a.tier = qualityHigh
			} else {
				a.tier = max(qualityLow, a.tier-1)
			}
			a.poor = 0
		}
	case healthy:
		a.poor, a.good = 0, a.good+1
		if a.good >= up {
			if a.tier == quality60 && high == quality120 {
				a.tier = quality120
			} else if a.tier == qualityHigh && (high == quality60 || high == quality120) {
				a.tier = quality60
			} else if a.tier < qualityHigh {
				a.tier++
			}
			a.good = 0
		}
	default:
		// An inconclusive sample costs one healthy window. Alternating
		// repairs cannot earn an upgrade, and real pressure still clears it.
		a.poor, a.good = 0, max(0, a.good-1)
	}
}

func newVideoQuality() *videoQuality {
	return &videoQuality{mode: qualityAuto, rateChoice: 'a', fpsChoice: 'a', resolution: 'a', target: qualityHigh,
		fpsTarget: autoVideoTier{tier: qualityHigh}, spatial: autoVideoTier{tier: qualityHigh}}
}

func (q *videoQuality) startConservatively() {
	q.mu.Lock()
	defer q.mu.Unlock()
	// Legacy encoders use target directly for a manual selection. Their
	// control message will not be sent again on a same-session ICE restart.
	if q.modes&videoIndependent == 0 && q.mode != qualityAuto {
		return
	}
	q.startingLow = true
	q.stableWindows = 0
	q.decoderOverruns = 0
	q.target, q.poor, q.good = qualityLow, 0, 0
	q.fpsTarget, q.spatial = autoVideoTier{}, autoVideoTier{}
	q.encoder = encoderWindow{}
}

// Caller holds q.mu. Reduce automatic settings together so that the next
// refresh is small. Explicit user selections are applied independently.
func (q *videoQuality) reduceForRecovery(now time.Time) {
	q.startingLow = true
	q.stableWindows, q.stableRTTCount = 0, 0
	q.target, q.poor, q.good = qualityLow, 0, 0
	q.fpsTarget, q.spatial = autoVideoTier{}, autoVideoTier{}
	q.encoder = encoderWindow{}
	q.narrow.raised = time.Time{}
	if until := now.Add(6 * time.Second); q.narrow.holdUntil.Before(until) {
		q.narrow.holdUntil = until
	}
}

func (q *videoQuality) initialLow() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rateChoice == 'a' && q.fpsChoice == 'a' && q.resolution == 'a' &&
		q.target == qualityLow && q.fpsTarget.tier == qualityLow && q.spatial.tier == qualityLow
}

// Validate the whole profile before changing any selector. Retries can
// re-announce the choices without clearing decoder or link evidence.
func (q *videoQuality) selectProfile(rate, fps, size byte, manual bool) {
	changed := false
	if q.rateChoice != rate || q.fpsChoice != fps {
		q.rateChoice, q.fpsChoice = rate, fps
		q.poor, q.good = 0, 0
		q.fpsTarget.poor, q.fpsTarget.good = 0, 0
		changed = true
	}
	if q.resolution != size {
		q.resolution = size
		q.guardScale, q.manualScale = guardedResize{}, nil
		if manual && size != 'a' {
			q.manualScale = &guardedResize{selection: size}
		}
		q.spatial.poor, q.spatial.good = 0, 0
		q.encoder, q.resizeHold = encoderWindow{}, 0
		changed = true
	}
	if changed {
		q.wakeEncoder()
		q.budget.playout.resetWindows()
		q.narrow = bandwidthProbe{}
		q.largePictures = pictureDelays{}
		q.decoderOverruns = 0
	}
}

func (q *videoQuality) command(command string, now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.available {
		return
	}
	if value, ok := strings.CutPrefix(command, "viewport/"); ok {
		n, err := strconv.Atoi(value)
		if err == nil && n >= 64 && n <= 8192 && n%64 == 0 && strconv.Itoa(n) == value {
			if q.viewport != 0 && n > q.viewport {
				q.detailUntil = now.Add(7 * time.Second)
				q.largePictures = pictureDelays{}
			}
			q.viewport = n
		}
		return
	}
	if value, ok := strings.CutPrefix(command, "limit/"); ok {
		kbps, err := strconv.Atoi(value)
		if err == nil && strconv.Itoa(kbps) == value && q.modes&videoIndependent != 0 &&
			kbps >= 0 && kbps <= q.modes.maximumKbps() && kbps%250 == 0 && (kbps <= 16000 || kbps%1000 == 0) {
			if q.limitKbps != kbps {
				q.wakeEncoder()
				q.budget.playout.resetWindows()
				q.budget.wideKbps = 0
				q.limitKbps = kbps
			}
		}
		return
	}
	if value, ok := strings.CutPrefix(command, "profile/"); ok {
		if q.modes&(videoIndependent|videoResize) == videoIndependent|videoResize &&
			len(value) == 5 && value[1] == '/' && value[3] == '/' &&
			q.modes.validChoice(value[0]) && q.modes.validFPS(value[2]) &&
			strings.IndexByte("a012", value[4]) >= 0 {
			q.selectProfile(value[0], value[2], value[4], true)
			q.revision++
		}
		return
	}
	if choice, ok := strings.CutPrefix(command, "resolution/"); ok {
		if q.modes&videoResize != 0 && len(choice) == 1 && strings.Contains("a012", choice) {
			q.selectProfile(q.rateChoice, q.fpsChoice, choice[0], false)
		}
		return
	}
	if command == "keyframe" {
		q.requestKeyframeLocked(now)
		return
	}
	stalled := (command == "stalled" || command == "stalled/1") && now.Sub(q.lastStallRescue) >= 5*time.Second
	if q.modes&videoIndependent != 0 && ((command == "startup" && !q.startupReduced) || stalled) {
		q.wakeEncoder()
		q.startupReduced = true
		q.stableWindows = 0
		// Don't cycle straight back into a second freeze on the same device.
		if command == "stalled/1" && !q.lastStallRescue.IsZero() && now.Sub(q.lastStallRescue) < time.Minute {
			q.retryHighAfter = now.Add(40 * time.Second)
		}
		q.lastStallRescue = now
		q.budget.playout.repaired, q.budget.playout.steady = 0, 0
		// A pinned high cadence can overwhelm the decoder even on a clean
		// LAN. Try 30 FPS first, keeping text detail.
		// Another stall at the reduced cadence still takes the full rescue.
		q.cadenceOnly = command == "stalled/1" && q.stallCap == nil &&
			q.decoderOverruns >= 2 && now.Sub(q.lastFeedback) < 3*time.Second &&
			(q.fpsChoice == '3' || q.fpsChoice == '4' || q.fpsChoice == '5')
		q.decoderOverruns = 0
		if q.cadenceOnly {
			q.stallCap = &autoVideoTier{tier: qualityHigh}
			if !now.Before(q.retryHighAfter) {
				q.retryHighAfter = now.Add(15 * time.Second)
			}
			q.keyframe = true
			return
		}
		if stalled {
			q.startingLow = false
		}
		q.poor, q.good = 0, 0
		q.stableRTTCount = 0
		q.encoder = encoderWindow{}
		if command == "stalled/1" && (q.rateChoice != 'a' || q.fpsChoice != 'a' || now.Before(q.retryHighAfter)) {
			// This receiver supplies decode feedback even with manual selections.
			q.stallCap = &autoVideoTier{tier: qualityLow}
		}
		if q.rateChoice == 'a' {
			q.target = qualityLow
		}
		if q.fpsChoice == 'a' {
			q.fpsTarget = autoVideoTier{tier: qualityLow}
		}
		if q.resolution == 'a' {
			q.spatial = autoVideoTier{tier: qualityLow}
		}
		q.keyframe = true
		return
	}
	if choices, ok := strings.CutPrefix(command, "settings/"); ok {
		if q.modes&videoIndependent == 0 || len(choices) != 3 || choices[1] != '/' ||
			!q.modes.validChoice(choices[0]) || !q.modes.validFPS(choices[2]) {
			return
		}
		q.selectProfile(choices[0], choices[2], q.resolution, false)
		q.revision++
		return
	}
	if mode, ok := strings.CutPrefix(command, "set/"); ok {
		if q.modes&videoIndependent != 0 {
			return
		}
		switch mode {
		case qualityAuto:
			if q.target == quality120 {
				q.target = qualityHigh
			}
		case "0", "1", "2", "3", "4":
			tier := uint32(mode[0] - '0')
			if !q.modes.supports(tier) {
				return
			}
			q.target = int(tier)
		default:
			return
		}
		if mode != q.mode {
			q.mode, q.poor, q.good = mode, 0, 0
		}
		q.revision++
		return
	}
	automaticResolution := q.modes&videoResize != 0 && q.resolution == 'a'
	if q.mode != qualityAuto || now.Sub(q.lastFeedback) < qualityCadence {
		return
	}
	fields, ok := strings.CutPrefix(command, "net/")
	if !ok {
		return
	}
	samples := strings.Split(fields, "/")
	if len(samples) < 4 || len(samples) > 7 || (len(samples) == 7 && samples[6] != "s") {
		return
	}
	loss, errLoss := strconv.Atoi(samples[0])
	rtt, errRTT := strconv.Atoi(samples[1])
	buffer, errBuffer := strconv.Atoi(samples[2])
	nacks, errNACK := strconv.Atoi(samples[3])
	if errLoss != nil || errRTT != nil || errBuffer != nil || errNACK != nil || loss < 0 || loss > 1000 ||
		rtt < -1 || rtt > 5000 || buffer < -1 || buffer > 5000 || nacks < -1 || nacks > 999 {
		return
	}
	dropped := -1
	if len(samples) >= 5 {
		var err error
		dropped, err = strconv.Atoi(samples[4])
		if err != nil || dropped < -1 || dropped > 1000 {
			return
		}
	}
	load := -1
	if len(samples) >= 6 {
		var err error
		load, err = strconv.Atoi(samples[5])
		if err != nil || load < -1 || load > 1000 || q.modes&videoIndependent == 0 {
			return
		}
	}
	freshFeedback := now.Sub(q.lastFeedback) <= 3*time.Second
	if !freshFeedback {
		q.delay = routeDelay{}
		q.busyDecoder = 0
		q.encoder = encoderWindow{}
		q.decoderOverruns = 0
		q.stableRTTCount = 0
		q.stableWindows = 0
		q.poor, q.good = 0, 0
		q.fpsTarget.poor, q.fpsTarget.good = 0, 0
		q.spatial.poor, q.spatial.good = 0, 0
		if q.stallCap != nil {
			q.stallCap.poor, q.stallCap.good = 0, 0
		}
	}
	q.lastFeedback = now
	if q.modes&videoIndependent != 0 {
		q.budget.playout.observe(now, loss, rtt, buffer, nacks, dropped, load, freshFeedback)
		q.delivery.limitPlayout(now, q.budget.playout.ceiling())
		light := q.budget.observeLoad(now, q.delay, loss, rtt, buffer, nacks)
		q.delivery.remoteRelay(len(samples) == 7, now)
		q.delivery.decodedCleanly(now, len(samples) == 6 && loss == 0 && rtt >= 0 && rtt <= 65 &&
			buffer >= 0 && buffer <= 80 && nacks == 0 && dropped >= 0 && dropped <= 10 && load >= 0 && load < 600 &&
			q.stallCap == nil && !q.budget.guard.active && q.budget.playout.ceiling() == 0)
		if load >= 900 && dropped >= 250 && loss <= 3 && rtt >= 0 && rtt <= 80 &&
			buffer >= 0 && buffer <= 100 && nacks >= 0 && nacks < 12 {
			q.decoderOverruns = min(2, q.decoderOverruns+1)
		} else {
			q.decoderOverruns = 0
		}
		// Decode feedback is also useful for fully pinned streams. Avoid
		// periodic large IDRs only while the receiver confirms clean progress.
		clean := rtt <= 120 && buffer <= 75 ||
			loss == 0 && nacks == 0 && rtt <= 500 && buffer <= 600
		if clean && loss <= 3 && nacks >= 0 && nacks <= 4 && rtt >= 0 &&
			buffer >= 0 && dropped >= 0 && dropped <= 10 && !q.keyframe {
			q.stableWindows = min(3, q.stableWindows+1)
		} else {
			q.stableWindows = 0
		}
		q.advanceWideRate(now, loss, rtt, buffer, nacks, dropped, load)
		if q.stallCap != nil || q.rateChoice == 'a' || q.fpsChoice == 'a' || automaticResolution {
			q.adjustIndependent(loss, rtt, buffer, nacks, dropped, load, automaticResolution, light)
		} else {
			// Pinning all three tiers should not disable negotiated repair.
			// A pinned stream will not shed load on the first bad report,
			// so stop parity before a resize or sustained pressure is needed.
			queued := q.delay.queued(rtt, buffer)
			busy := !light || queued || q.budget.guard.active || q.budget.playout.poor != 0 ||
				dropped < 0 || dropped > 10 || load < 0 || load >= 700 ||
				nacks < 0 || nacks >= 12 || buffer > 100 || loss > 20
			q.delivery.protectPictures(now, loss, rtt, buffer, nacks, busy)
		}
		q.encoder = encoderWindow{}
		return
	}
	switch {
	case loss >= 35 || nacks >= 6 || buffer >= 180 || dropped >= 40 || (rtt >= 350 && buffer >= 75):
		q.poor++
		q.good = 0
		if q.poor == 2 {
			if q.target == quality60 {
				q.target = qualityHigh
			} else if q.target > qualityLow {
				q.target--
			}
			q.poor = 0
		}
	case loss <= 8 && nacks <= 1 && dropped <= 10 && rtt >= 0 && rtt < 200 && buffer >= 0 && buffer <= 100:
		q.good++
		q.poor = 0
		if q.good == 8 {
			if q.target < qualityHigh {
				q.target++
			} else if q.target == qualityHigh && q.modes.supports(quality60) {
				q.target = quality60
			}
			q.good = 0
		}
	default:
		q.poor, q.good = 0, 0
	}
}

func (q *videoQuality) adjustIndependent(loss, rtt, buffer, nacks, dropped, load int, automaticResolution, light bool) {
	fullyAutomatic := automaticResolution && q.rateChoice == 'a' && q.fpsChoice == 'a'
	if fullyAutomatic && q.holdNarrowLink(loss, buffer, nacks) {
		return
	}
	// Distance raises baseline RTT. Only accept a long RTT for upgrades after
	// several decoded samples at similar delay without loss or buffer growth.
	if rtt < 200 || dropped < 0 || dropped > 10 || loss > 8 || nacks < 0 || nacks > 1 || buffer < 0 || buffer > 100 {
		q.stableRTTCount = 0
	} else if q.stableRTTCount == 0 || rtt < q.rttAnchor-40 || rtt > q.rttAnchor+40 {
		q.rttAnchor, q.stableRTTCount = rtt, 1
	} else {
		q.stableRTTCount = min(q.stableRTTCount+1, 4)
	}
	stableLongPath := q.stableRTTCount == 4
	// Timely retransmissions can hide nearly all packet loss in the receiver's cumulative counter.
	repairPressure := nacks >= 20 && buffer >= 30 || nacks >= 40 && buffer >= 15
	queued := q.delay.queued(rtt, buffer)
	q.delivery.protectPictures(q.lastFeedback, loss, rtt, buffer, nacks, queued)
	light = light && fullyAutomatic && loss == 0 && nacks == 0 && dropped >= 0 && dropped <= 10
	network := repairPressure || loss >= 35 || (nacks >= 6 && loss >= 12) || !light && (buffer >= 180 || (!stableLongPath && rtt >= 350 && buffer >= 75))
	healthy := !queued && loss <= 8 && nacks <= 1 && rtt >= 0 && (rtt < 200 || stableLongPath) && buffer >= 0 && buffer <= 100
	// Repairs that complete quickly shouldn't strand automatic mode at
	// 15 FPS. Only restore the ordinary 30 FPS / clear tiers on this
	// evidence. Faster tiers still require a clean route.
	steady := !queued && !network && q.budget.playout.steady == steadyWindows
	repaired := steady || !queued && !network && q.budget.playout.repaired == 3
	smooth := repaired && q.budget.playout.ceiling() == 0
	high := qualityHigh
	if q.modes.supports(quality60) {
		high = quality60
		if q.modes.supports(quality120) {
			high = quality120
		}
	}
	// In recovery a QHD encoder can jump from 6 to 22 Mbps at the clear
	// tier. Probe the larger picture at the lower rate before that jump.
	previous := q.spatial.tier
	detail := qualityHigh
	if fullyAutomatic {
		detail = q.visibleTier()
	}
	rebuilding := automaticResolution && previous < detail && !q.startingLow && q.resizeHold == 0
	up, spatialUp := 8, 10
	if q.startingLow {
		// The first playout buffer can be slow to drain even on a clean LAN.
		warming := q.target == qualityLow && q.poor == 0 && rtt >= 0 && rtt <= 30 &&
			loss == 0 && nacks == 0 && dropped == 0 && buffer < 220
		if (network && !warming) || queued || dropped >= 40 || q.target >= qualityHigh {
			q.startingLow = false
		} else if healthy && dropped <= 10 {
			// These reports are only generated after decoding. Restore LAN quality promptly
			// while a path that loses its first large picture stays on a decodable stream.
			if rtt <= 30 && buffer <= 50 {
				up, spatialUp = 2, 2
			} else {
				// Probe spatial detail before increasing rate and frame cadence on a WAN.
				up, spatialUp = 6, 4
			}
		}
	}
	// Busy but smooth decoders keep their current picture. Only back off
	// on actual drops; raising FPS risks doubling the decoder's workload.
	limited := q.encoder.limited()
	decoderPressure := dropped >= 40 || load >= 920 && dropped >= 20
	headroom := dropped <= 10 && load < 700 && !limited
	// A return from a constrained route is more informative than a
	// quiet desktop. Rebuild detail one step at a time, only with fresh
	// delivery estimates and clean, decoded windows between the IDRs.
	if fullyAutomatic && previous < qualityHigh && healthy && headroom && dropped >= 0 && load >= 0 &&
		!q.budget.recoveredAt.IsZero() && q.lastFeedback.Sub(q.budget.recoveredAt) <= 16*time.Second &&
		q.lastFeedback.Sub(q.budget.measured) <= 3*time.Second && !q.budget.slowRefresh(previous, 150) {
		spatialUp = min(spatialUp, 3)
	}
	oldFPS := q.fpsTarget.tier
	if fullyAutomatic && q.lastFeedback.Before(q.detailUntil) && healthy && headroom &&
		q.budget.kbps >= 12000 && q.lastFeedback.Sub(q.budget.measured) < 3*time.Second {
		spatialUp = min(2, spatialUp)
	}
	// Do not leave an active user at 15 FPS just because a clean network
	// can carry UHD. Compare actual decoder cost only after fresh input,
	// transport measurements and decoded reports agree. A quiet desktop and
	// any manually selected quality, resolution or cadence are unaffected.
	inputTime := q.lastInteraction.Load()
	age := q.lastFeedback.UnixMilli() - inputTime
	interactive := fullyAutomatic && q.modes&videoUltraHD != 0 && inputTime != 0 && age >= 0 && age <= 2500 &&
		q.budget.kbps >= 18000 && q.lastFeedback.Sub(q.budget.measured) <= 2400*time.Millisecond &&
		healthy && rtt <= 80 && !limited && dropped >= 0 && load >= 0
	if interactive && previous == qualityHigh && oldFPS < qualityHigh && (load >= 720 || decoderPressure) {
		q.busyDecoder++
	} else {
		q.busyDecoder = max(0, q.busyDecoder-1)
	}
	relieve := interactive && q.busyDecoder >= 3
	fpsUp := up
	if interactive && oldFPS < qualityHigh && load <= 490 && headroom {
		fpsUp = min(fpsUp, 3)
	}
	fpsLimited := limited && (!automaticResolution || q.spatial.tier == qualityLow)
	// Let the recovering decoder establish detail before doubling its
	// cadence. Never force a downgrade or override a manual choice here.
	fpsCeiling := high
	if fullyAutomatic && previous < detail && (q.lastFeedback.Sub(q.budget.narrowAt) <= 6*time.Second ||
		q.lastFeedback.Sub(q.budget.recoveredAt) <= 16*time.Second) {
		fpsCeiling = qualityHigh
	}
	q.fpsTarget.observe(network || decoderPressure || fpsLimited,
		(healthy || smooth && q.fpsTarget.tier < qualityHigh) && headroom && !q.lastFeedback.Before(q.retryFPSAfter), 2, fpsUp, fpsCeiling)
	if (decoderPressure || fpsLimited) && q.fpsTarget.tier != oldFPS {
		q.retryFPSAfter = q.lastFeedback.Add(15 * time.Second)
	}
	if automaticResolution {
		severe := repairPressure || loss >= 55 || !light && buffer >= 220 || (loss >= 25 && nacks >= 12)
		decoderLimited := dropped >= 65 && (q.fpsChoice != 'a' || q.fpsTarget.tier == qualityLow)
		recovered := steady || !queued && loss <= 8 && nacks < 12 && rtt >= 0 && (rtt < 250 || stableLongPath) && buffer >= 0 && buffer < 190 && dropped < 40
		// A clean recovery window counts twice. Retain the slower thresholds
		// when retransmissions are still draining or the path is distant.
		clean := spatialUp == 10 && healthy && rtt <= 80 && buffer <= 80 && dropped >= 0 && dropped <= 10
		// Roll back a failed resize quickly. An established stream needs
		// sustained evidence that the next refresh would block the link.
		failedProbe := !q.narrow.raised.IsZero() &&
			q.lastFeedback.Sub(q.narrow.raised) <= 4*time.Second &&
			q.budget.slowRefresh(previous, 500) && buffer >= 180 && (queued || loss >= 5 && nacks >= 4)
		overrun := fullyAutomatic && previous > 0 && (failedProbe || q.budget.overloaded(previous, q.lastFeedback))
		if relieve {
			q.spatial = autoVideoTier{tier: qualityHigh - 1}
			q.retryFPSAfter = q.lastFeedback.Add(2 * time.Second)
			q.resizeHold, q.busyDecoder = 20, 0
		} else if overrun {
			q.spatial = autoVideoTier{tier: previous - 1}
			q.narrow.resizeAfter = q.lastFeedback.Add(10 * time.Second)
			q.startingLow = false
		} else {
			canRaise := !fullyAutomatic || !q.lastFeedback.Before(q.narrow.resizeAfter) && q.budget.canResize(previous)
			q.adjustResolution(severe || decoderLimited || limited, recovered && load < 700 && q.resizeHold == 0 && canRaise, clean, spatialUp)
		}
		q.spatial.tier = min(q.spatial.tier, detail)
		if fullyAutomatic && q.spatial.tier > previous {
			q.narrow.raised = q.lastFeedback
		} else if q.spatial.tier < previous {
			q.narrow.raised = time.Time{}
		}
		if limited && q.spatial.tier < previous {
			// Give a slower encoder time to sustain motion at the smaller size
			// before probing the same expensive resolution again.
			q.resizeHold = 20
		} else if q.resizeHold > 0 {
			q.resizeHold--
		}
	}
	// A resize already forces an IDR. Don't lift a rescue cap or increase
	// automatic bitrate in the same window as that large recovery picture.
	resizing := q.spatial.tier > previous && (!q.startingLow || q.modes&(videoQuadHD|videoUltraHD) != 0)
	if !resizing || network {
		rate := autoVideoTier{tier: q.target, poor: q.poor, good: q.good}
		// On a clean path a busy decoder may be able to display sharper text
		// at the same pixel rate. Probe only up to clear, at the slower cadence.
		rateUp := up
		sharpen := q.startingLow && rate.tier < qualityHigh && !limited && dropped == 0 &&
			load >= 700 && load < 900 && rtt <= 80 && buffer <= 50 && loss <= 2
		if sharpen {
			rateUp = 8
		}
		// Reduce bytes before dropping cadence or resizing. A single spike
		// must be corroborated by both heavy repairs and real packet loss.
		if loss >= 100 && nacks >= 20 && (buffer >= 200 || buffer == -1 && dropped == -1) {
			rate.poor = 1
		}
		canRaise := !rebuilding || rate.tier != 1
		if q.rateChoice == 'a' {
			size := q.spatial.tier
			if q.resolution != 'a' {
				size = int(q.resolution - '0')
			}
			canRaise = canRaise && q.budget.canRaiseRate(q.modes, rate.tier, size)
		}
		rate.observe(network || queued, (healthy || smooth && rate.tier < qualityHigh) && (headroom || sharpen) && canRaise, 2, rateUp, high)
		q.target, q.poor, q.good = rate.tier, rate.poor, rate.good
	}
	if cap := q.stallCap; cap != nil {
		ceiling := high
		if q.modes.supports(quality120) {
			ceiling = quality120
		}
		waitForSize := rebuilding && cap.tier == 1 && q.rateChoice >= '2' && q.rateChoice <= '4'
		waitForRetry := cap.tier == qualityHigh && q.lastFeedback.Before(q.retryHighAfter)
		if !resizing || network || dropped >= 40 {
			// stalled/1 can precede the net report from the very same sample.
			// That window cannot measure decoding at the new cadence.
			fresh := !q.cadenceOnly || q.lastFeedback.Sub(q.lastStallRescue) >= qualityCadence
			// Successful small repairs need not lock a recovered decoder at
			// 15 fps. Still require several fresh decoded, low-delay reports.
			stableRepairs := !queued && q.stableWindows == 3 && loss == 0 && nacks >= 0 && nacks <= 4 &&
				rtt >= 0 && rtt <= 120 && buffer >= 0 && buffer <= 75 && dropped >= 0 && load >= 0
			// Recover cadence up to 30 FPS while the encoder is still budgeted,
			// but not in the same report that raises the picture size.
			playout := &q.budget.playout
			recovering := playout.level == 0 || playout.probe != 0 || cap.tier < qualityHigh
			pressure := network || fresh && decoderPressure
			if pressure || !playout.raised.Equal(q.lastFeedback) {
				cap.observe(pressure, (healthy || repaired || stableRepairs) && headroom && !waitForSize && !waitForRetry && recovering, 2, 4, ceiling)
			}
		}
		if cap.tier < qualityHigh {
			q.cadenceOnly = false
		}
		if (cap.tier == ceiling && !q.lastFeedback.Before(q.retryHighAfter)) || !q.modes.supports(uint32(cap.tier)) {
			q.stallCap = nil
		}
	}
}

func (q *videoQuality) adjustResolution(pressure, recovered, clean bool, up int) {
	switch {
	case pressure:
		q.spatial.good, q.spatial.poor = 0, q.spatial.poor+1
		if q.spatial.poor == 5 {
			q.spatial.tier = max(qualityLow, q.spatial.tier-1)
			q.spatial.poor = 0
		}
	case recovered:
		q.spatial.poor, q.spatial.good = max(0, q.spatial.poor-2), q.spatial.good+1
		if clean {
			q.spatial.good++
		}
		if q.spatial.good >= up {
			q.spatial.tier = min(qualityHigh, q.spatial.tier+1)
			q.spatial.good = 0
		}
	default:
		q.spatial.poor = max(0, q.spatial.poor-1)
		q.spatial.good = max(0, q.spatial.good-1)
	}
}

func (q *videoQuality) frame(applied int, modes videoModes) (string, int, uint64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.available = true
	q.modes = modes
	if !modes.supports(uint32(q.target)) {
		q.mode, q.target = qualityAuto, qualityHigh
		q.poor, q.good = 0, 0
		q.revision++
	}
	status := "quality/" + q.mode + "/" + strconv.Itoa(applied)
	switch modes {
	case videoHighRefresh:
		status += "/3"
	case videoFullHD:
		status += "/4"
	case videoHighRefresh | videoFullHD:
		status += "/34"
	}
	return status, q.target, q.revision, q.mode == qualityAuto
}

func (m videoModes) validChoice(choice byte) bool {
	return choice == 'a' || (choice >= '0' && choice <= '4' && m.supports(uint32(choice-'0')))
}

func (m videoModes) validFPS(choice byte) bool {
	return m.validChoice(choice) || choice == '5' && m.supports(quality144)
}

type encoderPlan struct {
	settings, dimensions  string
	rate, fps, size, wide int
	limit                 byte
	revision              uint64
	automatic             bool
	resize                *guardedResize
}

// One snapshot for the entire pipe write. A control callback may arrive
// between frames but cannot mix an old bitrate with a new size or cadence.
// Never hold this lock during an encoder, network or status write.
func (q *videoQuality) planEncoder(frame videoFrameInfo, duration time.Duration, bytes, applied, appliedRate int,
	modes videoModes, previous int, now time.Time) encoderPlan {
	q.mu.Lock()
	defer q.mu.Unlock()
	var p encoderPlan
	p.limit = q.encoderLimit(frame, bytes, now)
	p.settings, p.rate, p.fps, p.revision, p.automatic = q.settingsFrame(applied, appliedRate, modes)
	q.commands.onFrame(p.automatic)
	p.dimensions, p.size = q.resolutionFrame(frame, duration)
	p.limit = q.scaledLimit(p.limit, modes, p.rate, p.size)
	p.wide = q.wideRate(modes, p.rate, p.fps, p.size, now)
	if edit := q.manualScale; edit != nil {
		if modes&videoResize != 0 && frame.encoderTimed && int(frame.resolution) == previous &&
			previous != p.size && edit.selection == '0'+byte(p.size) {
			edit.from, edit.to = frame.resolution, uint32(p.size)
			p.resize = edit
		} else {
			q.manualScale = nil
		}
	}
	return p
}

func (q *videoQuality) issuedResize(edit *guardedResize) {
	if edit == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	// Pointer identity also rejects a switch away and back while blocked
	// in Write. The next frame must still match the exact issued tier.
	if q.manualScale == edit {
		q.guardScale, q.manualScale = *edit, nil
	}
}

// The frame planning helpers run under q.mu in planEncoder.
func (q *videoQuality) settingsFrame(applied, appliedRate int, modes videoModes) (string, int, int, uint64, bool) {
	q.available, q.modes = true, modes
	if q.limitKbps > modes.maximumKbps() {
		q.limitKbps = modes.maximumKbps()
		q.budget.wideKbps = 0
	}
	if !q.modes.validChoice(q.rateChoice) {
		q.rateChoice = 'a'
	}
	if !q.modes.validFPS(q.fpsChoice) {
		q.fpsChoice = 'a'
	}
	if !modes.supports(uint32(q.target)) {
		q.target, q.poor, q.good = qualityHigh, 0, 0
	}
	if !modes.supports(uint32(q.fpsTarget.tier)) {
		q.fpsTarget = autoVideoTier{tier: qualityHigh}
	}
	rate, fps := q.target, q.fpsTarget.tier
	if q.rateChoice != 'a' {
		rate = int(q.rateChoice - '0')
	}
	if q.fpsChoice != 'a' {
		fps = int(q.fpsChoice - '0')
	}
	if cap := q.stallCap; cap != nil {
		rateLimit := cap.tier
		largeHighRefresh := modes&(videoQuadHD|videoUltraHD) != 0 && qualityFPS[fps] > 30
		if cap.tier == qualityHigh && (largeHighRefresh || q.lastFeedback.Before(q.retryHighAfter)) {
			// A QHD/4K clear frame at 30 FPS has twice the budget of one at
			// 60 FPS. Probe 30 FPS at balanced bitrate before restoring both.
			rateLimit = 1
		}
		if !(q.cadenceOnly && cap.tier == qualityHigh) && qualityFPS[rate] > qualityFPS[rateLimit] {
			rate = rateLimit
		}
		if qualityFPS[fps] > qualityFPS[cap.tier] {
			fps = cap.tier
		}
	}
	if q.budget.guard.active {
		top := quality60
		if modes&videoResize == 0 || !modes.supports(quality60) || q.budget.guard.severe {
			top = qualityHigh
		}
		if qualityFPS[fps] > qualityFPS[top] {
			fps = top
		}
	}
	if q.budget.playout.ceiling() != 0 && qualityFPS[fps] > 30 {
		fps = qualityHigh
	}
	status := "quality/settings/" + string(q.rateChoice) + "/" + string(q.fpsChoice) + "/" +
		strconv.Itoa(appliedRate) + "/" + strconv.Itoa(applied) + "/"
	if modes.supports(quality120) {
		status += "3"
	}
	if modes.supports(quality60) {
		status += "4"
	}
	if modes.supports(quality144) {
		status += "5"
	}
	return status, rate, fps, q.revision, q.fpsChoice == 'a'
}

// The media clock can advance normally while multiple large pictures
// each occupy the sender for several frame intervals. Measure the actual
// serial writer, never time spent waiting for changes on an idle desktop.
type pictureDelays struct {
	first, until time.Time
	elapsed      time.Duration
	late, rate   int
}

func (q *videoQuality) sentLargePicture(start, end time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	p := &q.largePictures
	age := end.UnixMilli() - q.lastInteraction.Load()
	if q.modes&(videoUltraHD|videoIndependent|videoResize) != videoUltraHD|videoIndependent|videoResize ||
		q.rateChoice != 'a' || q.fpsChoice != 'a' || q.resolution != 'a' || q.spatial.tier != 2 ||
		age < 0 || age > 2200 || q.budget.kbps < 3000 || end.Sub(q.budget.measured) > 2*time.Second ||
		end.Before(q.detailUntil) || q.lastInteraction.Load() == 0 {
		return
	}
	if p.first.IsZero() || end.Sub(p.first) > 2*time.Second {
		*p = pictureDelays{first: start}
	}
	p.elapsed += end.Sub(start)
	p.late++
	// One resize IDR, even a very slow one, cannot lower the resolution.
	if p.late >= 3 && p.elapsed >= 460*time.Millisecond {
		p.until, p.rate = end.Add(40*time.Second), q.budget.kbps
	}
}

// Full UHD when zoomed in or filling a large surface. Keep an oversampling
// margin for subsampled text. Capability and manual choices do not change.
func (q *videoQuality) visibleTier() int {
	if p := &q.largePictures; !p.until.IsZero() {
		age := q.lastFeedback.UnixMilli() - q.lastInteraction.Load()
		if q.lastFeedback.Before(p.until) && age <= 4000 && q.budget.kbps < p.rate*2 {
			if q.viewport == 0 || q.viewport > 1280 {
				return 1
			}
			return 0
		}
		*p = pictureDelays{}
	}
	if q.viewport > 0 {
		if q.modes&videoUltraHD != 0 {
			if q.viewport <= 1280 {
				return 0
			}
			if q.viewport <= 1920 {
				return 1
			}
		}
		if q.modes&videoQuadHD != 0 && q.viewport <= 1152 {
			return 1
		}
	}
	return 2
}

// A pinned size may move under a temporary transport guard. A new
// selection starts with no transition and can only be armed by a complete
// profile write. Both require the exact applied source and requested tier.
type guardedResize struct {
	selection byte
	from, to  uint32
}

func (r *guardedResize) observe(selection byte, frame videoFrameInfo, target uint32) {
	if selection == 'a' || !frame.encoderTimed || selection != r.selection {
		*r = guardedResize{selection, target, target}
	} else if target != r.to {
		r.from = target
		if r.to == frame.resolution {
			r.from = r.to
		}
		r.to = target
	} else if frame.resolution == target {
		r.from = target
	}
}

func (q *videoQuality) resolutionFrame(frame videoFrameInfo, duration time.Duration) (string, int) {
	if !frame.encoderTimed {
		q.encoder = encoderWindow{}
	} else if (q.resolution == 'a' || q.fpsChoice == 'a') && q.encoder.elapsed < 3*time.Second {
		q.encoder.frame(duration, frame.gap)
	}
	if q.modes&videoResize == 0 {
		q.guardScale = guardedResize{}
		return "", 2
	}
	target := min(q.target, 2)
	if q.modes&videoIndependent != 0 {
		if q.resolution == 'a' && q.rateChoice == 'a' && q.fpsChoice == 'a' && q.viewport > 0 {
			q.spatial.tier = min(q.spatial.tier, q.visibleTier())
		}
		target = q.spatial.tier
	}
	if q.resolution != 'a' {
		target = int(q.resolution - '0')
	} else if q.compact && q.modes&videoCompact != 0 && q.rateChoice == 'a' && q.fpsChoice == 'a' {
		target = 3
	}
	if guard := q.budget.guard; guard.active && target != 3 {
		switch {
		case q.modes&videoCompact != 0 && (guard.severe || q.modes&videoUltraHD != 0 ||
			guard.half && q.modes&videoQuadHD != 0):
			// Half of a 4K source is still 1080p. An FHD source, however,
			// should only go below 540p under severe sustained pressure.
			target = 3
		case q.modes&(videoQuadHD|videoUltraHD) != 0 || guard.half:
			target = 0
		default:
			target = min(1, target)
		}
	}
	target = q.budget.playout.size(q.modes, target)
	q.guardScale.observe(q.resolution, frame, uint32(target))
	// Old receivers understand automatic low plus exact decoded dimensions.
	applied := frame.resolution
	if applied == 3 {
		applied = 0
	}
	return "quality/resolution/" + string(q.resolution) + "/" + strconv.Itoa(int(applied)) + "/" +
		strconv.Itoa(int(frame.width)) + "/" + strconv.Itoa(int(frame.height)), target
}

func (q *videoQuality) requestKeyframe(now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.requestKeyframeLocked(now)
}

func (q *videoQuality) requestKeyframeLocked(now time.Time) {
	q.stableWindows = 0
	if now.Sub(q.lastKeyframe) >= time.Second {
		q.keyframe = true
		// RTCP PLI, recovery and manual refresh share one request. On
		// a quiet desktop do not wait a full idle interval to issue it.
		q.wakeEncoder()
	}
}

func (q *videoQuality) stableVideo(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stableWindows == 3 && now.Sub(q.lastFeedback) < 2800*time.Millisecond
}

func (q *videoQuality) takeKeyframe(now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.keyframe {
		return false
	}
	q.keyframe = false
	q.lastKeyframe = now
	return true
}
