package main

import "time"

// A decoder report takes about a second. Two consecutive transport
// reports with large, locally matched gaps can precede that report.
// Never update the capacity estimate or credit from these gaps.
type lossReports struct {
	at, alarm, strain time.Time
	next              uint16
	through           uint64
	missing           int
}

func (h *lossReports) note(now time.Time, seq uint16, count, missing int, through uint64) {
	if through <= h.through || now.Before(h.at) {
		return
	}
	h.through = through
	// During an explicit increase we can return to the previous bitrate
	// on smaller gaps without a resize or another keyframe.
	if missing >= 3 && missing*5 >= count {
		h.strain = now
	}
	if missing*100 < count*35 {
		return
	}
	if gap := now.Sub(h.at); gap >= 25*time.Millisecond && gap <= 300*time.Millisecond &&
		h.next == seq && h.missing+missing >= 28 {
		h.alarm = now
	}
	h.at, h.next, h.missing = now, seq+uint16(count), missing
}

func (p *playoutPressure) checkTransport(m *deliveryMeter, now time.Time) {
	if m == nil || p.level >= 2 || now.Sub(p.decodedAt) > 3*time.Second {
		return
	}
	m.mu.Lock()
	alarm, strain := m.holes.alarm, m.holes.strain
	m.holes.alarm, m.holes.strain = time.Time{}, time.Time{}
	m.mu.Unlock()
	if now.Sub(alarm) <= 450*time.Millisecond && !alarm.Before(p.decodedAt) {
		p.reduce(now, 2)
	} else if p.level == 1 && p.probe > 0 && strain.After(p.raised) && now.Sub(strain) <= 300*time.Millisecond {
		p.backOff(now)
	} else {
		return
	}
	m.limitPlayout(now, p.ceiling())
}

// A policer can pass each short train at line speed but discard much of
// the next picture. Keep that estimate for probing. Bound the actual send
// rate separately while the decoder reports repairs AND a growing queue.
type playoutPressure struct {
	level, poor, clear, repaired int
	steady, stepAge, probe       int
	raised, retry, decodedAt     time.Time
	rateOnly                     bitrateEvidence
}

// A decoder can be busy on alternate frames even after the network has
// drained. With four pristine reports and spare decoder time now and in
// one of the two preceding reports, improve detail at the smaller size.
// This evidence never increases the pixel rate or clears the guard.
type bitrateEvidence struct {
	quiet            int
	last, beforeLast bool
}

func (e *bitrateEvidence) observe(quiet, spare bool) bool {
	if !quiet {
		*e = bitrateEvidence{}
		return false
	}
	e.quiet = min(4, e.quiet+1)
	ready := e.quiet == 4 && spare && (e.last || e.beforeLast)
	e.beforeLast, e.last = e.last, spare
	return ready
}

func (p *playoutPressure) reduce(now time.Time, level int) {
	p.level = level
	p.probe = 0
	p.resetWindows()
	if !p.raised.IsZero() && now.Sub(p.raised) < 8*time.Second {
		p.retry = now.Add(14 * time.Second)
	}
	p.raised = time.Time{}
}

func (p *playoutPressure) backOff(now time.Time) {
	p.probe = 0
	p.resetWindows()
	p.raised, p.retry = now, now.Add(10*time.Second)
}

// New settings need their own consecutive samples. A change of selection
// must neither trigger a downgrade nor clear an established protection.
func (p *playoutPressure) resetWindows() {
	p.poor, p.clear, p.repaired, p.steady, p.stepAge = 0, 0, 0, 0, 0
	p.rateOnly = bitrateEvidence{}
}

// A stable path can have a persistent background of successful repairs.
// Require a longer run of decoded samples before each step in that case.
const steadyWindows = 8

func (p *playoutPressure) observe(now time.Time, loss, rtt, buffer, nacks, dropped, load int, fresh bool) {
	if !fresh {
		p.resetWindows()
	}
	decoded := dropped >= 0 && dropped <= 10 && load >= 0 && load < 700 && buffer >= 0
	if decoded {
		p.decodedAt = now
	}
	// NACK counts requests, not lost frames. On a short link a small
	// number of successful repairs need not strand a manual selection.
	repaired := decoded && loss <= 3 && rtt >= 0 && rtt <= 120 && buffer <= 30 && nacks >= 0 && nacks <= 8
	if repaired {
		p.repaired = min(3, p.repaired+1)
	} else {
		p.repaired = 0
	}
	if decoded && loss <= 11 && rtt >= 0 && rtt < 200 && buffer <= 100 && nacks >= 0 && nacks <= 8 {
		p.steady = min(steadyWindows, p.steady+1)
	} else {
		p.steady = 0
	}
	// The receiver explicitly reports missing frames under heavy loss.
	// An idle desktop or missing statistics on their own do not count.
	frozen := buffer == -1 && dropped == -1 && loss >= 100 && nacks >= 20
	impaired := frozen || load >= 0 && (buffer >= 200 && (nacks >= 12 || loss >= 35) ||
		loss >= 120 && nacks >= 20)
	collapse := impaired && loss >= 300 && nacks >= 30 && (frozen || buffer >= 400)
	clean := repaired || decoded && loss <= 8 && rtt >= 0 && rtt < 250 && buffer <= 110 && nacks >= 0 && nacks <= 4 ||
		decoded && loss == 0 && nacks == 0 && rtt >= 0 && rtt <= 500 && buffer <= 150
	rateReady := p.rateOnly.observe(p.level == 1 && p.probe < 1500 && loss == 0 && nacks == 0 && dropped == 0 &&
		load >= 0 && rtt >= 0 && rtt <= 120 && buffer >= 0 && buffer <= 60, load <= 500)
	switch {
	case p.level == 1 && p.probe > 0 && !collapse && (impaired || nacks > 8 || loss >= 20 || buffer >= 180):
		// A fast train does not justify a new full-size IDR. If a small
		// bitrate increase brought repairs back, retain the smaller size.
		p.backOff(now)
	case impaired:
		p.clear = 0
		p.poor++
		threshold := 2
		// Two slightly late but otherwise intact pictures can follow a
		// repaired burst. Avoid a costly resize if the next window drains.
		if p.level > 0 || decoded && buffer < 250 && loss <= 8 && nacks <= 30 {
			threshold = 3
		}
		// At least 30% loss together with missing or very late pictures
		// cannot wait for another complete keyframe. Start small immediately.
		if collapse && p.level < 2 {
			p.level = 1
			threshold = 1
		}
		if p.poor < threshold {
			return
		}
		p.poor = 0
		if p.level >= 2 && !frozen && buffer < 1000 && loss < 120 {
			return
		}
		p.reduce(now, min(3, p.level+1))
	case (clean || p.steady > 0) && (p.level > 0 || p.probe > 0):
		p.poor = 0
		// Rate and size steps each need new evidence. Keep the longer
		// decoder history available to the automatic cadence controller.
		p.stepAge = min(steadyWindows, p.stepAge+1)
		if clean {
			p.clear++
		} else {
			p.clear = 0
		}
		needed := 2
		if p.probe == 0 {
			needed = 4
			if now.Before(p.retry) {
				return
			}
		}
		if !rateReady && p.clear < needed && min(p.stepAge, p.steady) < steadyWindows {
			return
		}
		p.clear, p.stepAge = 0, 0
		p.rateOnly = bitrateEvidence{}
		if p.level == 0 {
			if p.probe >= 2000 {
				p.probe = 0
			} else {
				p.probe = 2000
			}
		} else if p.level == 1 && p.probe != 0 {
			if p.probe < 1500 {
				p.probe = 1500
			} else {
				p.level = 0
				p.raised = now
			}
		} else {
			// Re-establish headroom on a smaller picture first. Never
			// raise size and bitrate in the same feedback window.
			if p.level == 1 {
				p.probe = 1000
			} else {
				p.level--
			}
			p.raised = now
		}
	default:
		p.poor, p.clear, p.stepAge = 0, 0, 0
	}
}

func (p *playoutPressure) ceiling() int {
	if p.probe != 0 || p.level == 0 {
		return p.probe
	}
	if p.level == 1 && !p.raised.IsZero() {
		return 750
	}
	return [...]int{0, 1000, 750, 500}[p.level]
}

func (p *playoutPressure) size(modes videoModes, target int) int {
	if p.level == 0 || target == 3 {
		return target
	}
	if modes&videoCompact != 0 && (p.level >= 3 || p.level >= 2 && modes&(videoQuadHD|videoUltraHD) != 0) {
		return 3
	}
	if p.level >= 2 || modes&(videoQuadHD|videoUltraHD) != 0 {
		return 0
	}
	return min(1, target)
}

// Keep pacing and the retransmit budget consistent with the encoder
// without writing synthetic samples into the transport estimator.
func (m *deliveryMeter) limitPlayout(now time.Time, kbps int) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.playoutUntil = now.Add(3 * time.Second)
	m.playoutKbps = kbps * 4 / 3
	if kbps > 0 {
		m.holdRepair(now)
	}
}
