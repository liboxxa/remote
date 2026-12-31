package main

import (
	"encoding/binary"
	"slices"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
)

// One transport-wide sequence space for video, audio and retransmissions.
// Keep timing and sizes only. An unnegotiated extension costs no wire bytes.
type deliveryMeter struct {
	interceptor.NoOp
	mu                   sync.Mutex
	sequence             uint16
	sent                 [4096]sentPacket
	samples              [5]int
	count                int
	updated              time.Time
	drainUntil           time.Time
	playoutUntil         time.Time
	playoutKbps          int
	holes                lossReports
	trainSent            time.Time
	sentBytes, seenBytes uint64
	seenAt, fastReport   time.Time
	batch                receiptBatch
	refresh              refreshCredit
	cleanUntil           time.Time
	repairUntil          time.Time
	repairHold           time.Time
	protection           protectionBudget
	wideUntil            time.Time
	controlUntil         time.Time
	controlBytes         uint64
	fileUntil            time.Time
	fileBytes            uint64
	epoch                uint64
	advance              chan struct{}
	tail                 pendingTrain
	kbps                 int
}

// A clean path can still spend an entire feedback round in the middle
// of an IDR. Require three contiguous, prompt reports and actual bytes
// before temporarily admitting a larger picture. A partial report,
// queue growth or a discontinuity starts the proof over.
type refreshCredit struct {
	at                    time.Time
	next                  uint16
	count                 int
	bytes, before, window uint64
}

const minRefreshKbps = 18000

func (prev refreshCredit) observe(first, last sentPacket, elapsed int64, now time.Time) refreshCredit {
	if now.Sub(last.at) > 90*time.Millisecond ||
		time.Duration(elapsed)*time.Microsecond > last.at.Sub(first.at)+12*time.Millisecond {
		return refreshCredit{}
	}
	c := refreshCredit{at: now, next: last.seq + 1, count: 1}
	c.bytes = last.through - first.through + uint64(first.bytes) + 64
	if first.seq != prev.next || now.Sub(prev.at) > 160*time.Millisecond {
		return c
	}
	c.count = min(3, prev.count+1)
	c.before = prev.bytes
	// At 24 FPS, a report can contain only an unchanged picture.
	// Permit one small batch between real deliveries, never a single
	// large picture followed by two nearly empty reports.
	if c.count == 3 {
		total := c.bytes + prev.bytes + prev.before
		middle := total - max(c.bytes, prev.bytes, prev.before) - min(c.bytes, prev.bytes, prev.before)
		if total >= 40*1024 && middle >= 12*1024 {
			c.window = min(144*1024, (c.bytes+prev.bytes)*3/2)
		}
	}
	return c
}

func (m *deliveryMeter) decodedCleanly(now time.Time, clean bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanUntil = time.Time{}
	if clean {
		m.cleanUntil = now.Add(2 * time.Second)
	}
}

// A slow link can deliver fewer than four packets between two TWCC
// reports. Save only the uncounted tail, without retaining the feedback.
type pendingTrain struct {
	train   packetTrain
	prev    sentPacket
	arrival int64
	next    uint8
}

// Some receivers send a single transport report for 100 ms of pictures.
// Size the allowance from two actual deliveries, not from an extrapolated
// packet train (which can briefly run at the speed of a Wi-Fi driver).
type receiptBatch struct {
	when          time.Time
	bytes, credit uint64
	next          uint16
}

func (m *deliveryMeter) noteBatch(first, last sentPacket, elapsed int64, now time.Time) {
	b := m.batch
	m.batch = receiptBatch{}
	// A writer waiting at the limit can leave the receiver idle for the
	// rest of its reporting interval. Only tolerate this age after a
	// recent short round trip and if even the last sent packet arrived.
	if now.Sub(last.at) > 35*time.Millisecond && (m.advance == nil || last.through != m.sentBytes ||
		now.Sub(last.at) > 125*time.Millisecond || now.Sub(m.fastReport) > 650*time.Millisecond) {
		return
	}
	// A growing receive interval relative to the corresponding send
	// interval is queue growth, even before the filtered rate changes.
	if time.Duration(elapsed)*time.Microsecond-last.at.Sub(first.at) > 15*time.Millisecond {
		return
	}
	size := last.through - first.through + uint64(first.bytes) + 64
	m.batch = receiptBatch{when: now, bytes: size, next: last.seq + 1}
	if b.next != first.seq || now.Sub(b.when) > 160*time.Millisecond || min(b.bytes, size) < 64*1024 {
		return
	}
	// Allow half a batch for jitter and picture size variation. A single
	// large keyframe amid cursor updates never earns extra credit.
	m.batch.credit = min(832*1024, (size+b.bytes)*3/4)
}

// A 100 ms receiver report at 4K144 may cover about 600 packets.
// Never walk more than a quarter of the local send history.
const maxFeedbackPackets = 1024

// The payloader also uses this floor when balancing a compact P picture.
const minTrainPayload = 900

// TWCC uses a wrapping 24-bit reference in 64 ms units. Only forward
// intervals of at most 100 ms can contribute to a cross-report train.
const arrivalPeriod = int64(1<<24) * 64_000

type sentPacket struct {
	at         time.Time
	stamp      uint32
	seq, bytes uint16
	through    uint64
}

func (m *deliveryMeter) NewInterceptor(string) (interceptor.Interceptor, error) {
	return m, nil
}

func (m *deliveryMeter) BindLocalStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	var id uint8
	for _, ext := range info.RTPHeaderExtensions {
		if ext.URI == sdp.TransportCCURI && ext.ID > 0 && ext.ID <= 255 {
			id = uint8(ext.ID)
			break
		}
	}
	if id == 0 {
		return writer
	}
	repair := negotiatedRepair(info)
	if repair != nil {
		repair.meter = m
	}
	return interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, attrs interceptor.Attributes) (int, error) {
		var value [2]byte
		now := time.Now()
		seq, protect, epoch := m.recordMedia(h.Timestamp, len(payload), now)
		binary.BigEndian.PutUint16(value[:], seq)
		if id > 14 {
			h.Extension = true
			h.ExtensionProfile = rtp.ExtensionProfileTwoByte
		}
		if err := h.SetExtension(id, value[:]); err != nil {
			return 0, err
		}
		n, err := writer.Write(h, payload, attrs)
		if repair != nil && protect && err == nil {
			if p := repair.packet(h, payload, now, epoch); p != nil && m.reserveRepair(now, epoch, p.MarshalSize()+48) {
				// Repair is best effort. Its own sequence space bypasses
				// both the media NACK cache and this interceptor.
				_, _ = writer.Write(&p.Header, p.Payload, attrs)
			}
		}
		return n, err
	})
}

func (m *deliveryMeter) record(stamp uint32, size int, now time.Time) uint16 {
	seq, _, _ := m.recordMedia(stamp, size, now)
	return seq
}

func (m *deliveryMeter) recordMedia(stamp uint32, size int, now time.Time) (uint16, bool, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seq := m.sequence
	m.sequence++
	m.sentBytes += uint64(size) + 64 // Include a conservative IP/UDP/SRTP allowance.
	m.protection.charge(now, m.kbps, size+64)
	m.sent[int(seq)%len(m.sent)] = sentPacket{now, stamp, seq, uint16(size), m.sentBytes}
	return seq, now.Before(m.repairUntil) && m.kbps >= 2400 && now.Sub(m.updated) < 2400*time.Millisecond, m.epoch
}

// Estimate how quickly an actual packet burst drains, not average application
// throughput. Time between separate pictures (especially a still desktop) says
// nothing about the link's capacity. Only use complete, locally matched reports.
func (m *deliveryMeter) feedback(fb *rtcp.TransportLayerCC, now time.Time) {
	n := len(fb.RecvDeltas)
	m.mu.Lock()
	defer m.mu.Unlock()
	// Fail closed even for an empty, malformed or unmatched report.
	refresh := m.refresh
	m.refresh = refreshCredit{}
	if n == 0 || n > maxFeedbackPackets || int(fb.PacketStatusCount) != n || fb.ReferenceTime >= 1<<24 {
		m.tail = pendingTrain{}
		m.notePartialReceipt(fb, now)
		// Parity for a short local group is ineffective across a larger
		// loss burst. Ignore padding or malformed counts. Never grant
		// additional bandwidth based on incomplete reports.
		if count := int(fb.PacketStatusCount); count <= maxFeedbackPackets && count-n >= 5 && (count-n)*5 >= count {
			s := &m.sent[int(fb.BaseSequenceNumber)%len(m.sent)]
			if s.seq == fb.BaseSequenceNumber && !s.at.IsZero() && !now.Before(s.at) && now.Sub(s.at) < 2*time.Second {
				m.holdRepair(now)
			}
		}
		return
	}
	var first, prev sentPacket
	var elapsed int64
	var train packetTrain
	var longest, rate int
	var sent time.Time
	tail := m.tail
	m.tail = pendingTrain{}
	var reordered bool
	var behind int64
	for i, delta := range fb.RecvDeltas {
		if delta == nil || delta.Delta > 100_000 {
			return
		}
		if i > 0 {
			elapsed += delta.Delta
		}
		// Rounding the running timestamp to 250 us can alternate +1
		// and -1 ticks for a batch stamped at the same instant. Accept
		// that entire span for flight only, never for capacity or FEC.
		behind = min(0, behind+delta.Delta)
		if delta.Delta < 0 {
			if i == 0 || delta.Delta != -rtcp.TypeTCCDeltaScaleFactor || behind < -rtcp.TypeTCCDeltaScaleFactor {
				m.notePartialReceipt(fb, now)
				seq := fb.BaseSequenceNumber + uint16(i)
				s := &m.sent[int(seq)%len(m.sent)]
				if delta.Delta < -5_000 && s.seq == seq && !s.at.IsZero() && !now.Before(s.at) && now.Sub(s.at) < 2*time.Second {
					m.holdRepair(now)
				}
				return
			}
			reordered = true
		}
	}
	if n > 512 && (len(fb.PacketChunks) == 0 || elapsed > 160_000) {
		return
	}
	arrival := int64(fb.ReferenceTime) * 64_000
	for i, delta := range fb.RecvDeltas {
		seq := fb.BaseSequenceNumber + uint16(i)
		slot := &m.sent[int(seq)%len(m.sent)]
		if slot.seq != seq || slot.at.IsZero() || now.Before(slot.at) || now.Sub(slot.at) > 2*time.Second {
			return
		}
		cur := *slot
		*slot = sentPacket{}
		interval := delta.Delta
		if i == 0 {
			first = cur
		}
		if reordered {
			prev = cur
			continue
		}
		arrival = (arrival + interval) % arrivalPeriod
		if i == 0 && !tail.prev.at.IsZero() && fb.FbPktCount == tail.next &&
			seq == tail.prev.seq+1 && now.Sub(tail.prev.at) <= 2*time.Second {
			interval = (arrival + arrivalPeriod - tail.arrival) % arrivalPeriod
			if interval <= 100_000 {
				prev, train = tail.prev, tail.train
			}
		}
		gap := cur.at.Sub(prev.at)
		if cur.bytes < minTrainPayload || prev.bytes < minTrainPayload || cur.stamp != prev.stamp ||
			gap < 0 || gap > 4*time.Millisecond {
			train = packetTrain{}
		} else {
			train.add(cur.bytes, gap, interval)
			if train.intervals > longest {
				if sample := train.rate(); sample > 0 {
					longest, rate, sent = train.intervals, sample, cur.at
				}
			}
		}
		prev = cur
	}
	// Advance only for a complete, locally matched report. A late report
	// must not undo newer credit. It need not contain a rate sample.
	if prev.through > m.seenBytes && !now.Before(m.seenAt) {
		m.noteBatch(first, prev, elapsed, now)
		if !reordered && (rate == 0 || rate >= minRefreshKbps) {
			m.refresh = refresh.observe(first, prev, elapsed, now)
		}
		m.seenBytes, m.seenAt = prev.through, now
		if now.Sub(prev.at) <= 35*time.Millisecond {
			m.fastReport = now
		}
		m.wakeSender()
	}
	if !reordered && prev.bytes >= minTrainPayload && train.intervals < 3 && !now.Before(m.updated) {
		m.tail = pendingTrain{train: train, prev: prev, arrival: arrival, next: fb.FbPktCount + 1}
	}
	if rate != 0 && !now.Before(m.updated) {
		m.observe(rate, now)
		m.trainSent = sent
	}
}

// A sparse report cannot estimate throughput. It can still prove that
// part of the queue drained. The RTCP decoder gives one delta per received
// packet. Even if every hole were at the end, N deltas imply delivery at
// least as far as the Nth sequence position. Verify the whole local span
// before using this lower bound. Never grant the larger LAN allowance here.
func (m *deliveryMeter) notePartialReceipt(fb *rtcp.TransportLayerCC, now time.Time) {
	received, count := len(fb.RecvDeltas), int(fb.PacketStatusCount)
	if received == 0 || received > count || count > maxFeedbackPackets ||
		now.Before(m.seenAt) || fb.ReferenceTime >= 1<<24 || len(fb.PacketChunks) == 0 {
		return
	}
	for _, d := range fb.RecvDeltas {
		if d == nil || d.Delta < -100_000 || d.Delta > 100_000 {
			return
		}
	}
	var through, last uint64
	var media int
	for i := range count {
		seq := fb.BaseSequenceNumber + uint16(i)
		slot := &m.sent[int(seq)%len(m.sent)]
		if slot.seq != seq || slot.at.IsZero() || now.Before(slot.at) || now.Sub(slot.at) > 2*time.Second {
			return
		}
		if i+1 == received {
			through = slot.through
		}
		if slot.bytes >= minTrainPayload {
			media++
		}
		last = slot.through
	}
	if media*2 >= count && last > m.seenBytes && count >= 8 {
		m.holes.note(now, fb.BaseSequenceNumber, count, count-received, last)
	}
	// A loss indication never grants extra flight credit.
	if 2*received < count {
		return
	}
	if through > m.seenBytes {
		m.batch = receiptBatch{}
		m.seenBytes, m.seenAt = through, now
		m.wakeSender()
	}
}

func (m *deliveryMeter) wakeSender() {
	if m.advance != nil {
		close(m.advance)
		m.advance = nil
	}
}

// Limit the unreported tail of a large picture. A fast train belonging
// to its prefix is not proof that the route still has that capacity.
// The guard applies to the video writer only, never audio, SCTP or RTCP.
const longFlightBytes = 72 * 1024

// At a modest RTT, a full long-haul window can be a second of stale
// desktop after a bandwidth cliff. Keep only enough in flight to sustain
// a moving 1080p viewport during active control. A manual size/rate, an
// idle desktop or a zoom request retains its normal detail budget.
func (q *videoQuality) controlFlight(now time.Time) int {
	m := q.delivery
	if m == nil {
		return longFlightBytes
	}
	bytes := longFlightBytes
	action := q.lastInteraction.Load()
	age := now.UnixMilli() - action
	if action > 0 && age >= 0 && age <= 2400 && q.rateChoice == 'a' && q.resolution == 'a' && q.fpsChoice == 'a' &&
		!now.Before(q.detailUntil) && q.delay.valid && q.delay.rtt >= 65 && now.Sub(q.lastFeedback) < 3*time.Second {
		bytes = min(bytes, max(40*1024, (q.delay.rtt+24)*2600*100/(8*88)))
	}
	m.mu.Lock()
	m.controlBytes, m.controlUntil = uint64(bytes), now.Add(time.Second)
	m.mu.Unlock()
	return bytes
}

// Caller holds m.mu.
func (m *deliveryMeter) flightWindow(now time.Time) uint64 {
	// After two slow trains confirm a collapse, the unreported tail
	// can still be a whole high-rate frame. Leave space for input,
	// RTCP and the next small refresh while that backlog drains.
	if now.Before(m.drainUntil) {
		return uint64(max(16*1024, min(32*1024, m.kbps*32)))
	}
	// Long paths have more time for an old estimate to fill a queue.
	// Keep a smaller unconfirmed tail there, even when the frame started
	// at a high rate. Only a recent *delivery* can grant LAN headroom.
	window := uint64(longFlightBytes)
	if m.controlBytes > 0 && now.Before(m.controlUntil) {
		window = m.controlBytes
	}
	if !m.fastReport.IsZero() && now.Sub(m.fastReport) < 3*time.Second {
		window = 88 * 1024
		if m.kbps >= 40000 {
			window = 144 * 1024
			if now.Before(m.wideUntil) && now.Sub(m.fastReport) < 350*time.Millisecond {
				window += uint64(min(640*1024, m.kbps))
			}
			if now.Sub(m.batch.when) < 200*time.Millisecond && now.Sub(m.fastReport) < 650*time.Millisecond {
				window = max(window, m.batch.credit)
			}
		}
	} else if now.Before(m.fileUntil) {
		// A file and the camera can both fill their previously measured
		// allowance just as the uplink collapses. Keep the combined tail
		// small until SCTP drains. Short local paths retain their headroom.
		window = min(window, 48*1024) - min(m.fileBytes, 12*1024, window/2)
	}
	return window
}

// Let a normal desktop refresh finish in one round. A larger frame can
// outlive the estimate that allowed it to start. Use the original limit
// for that entire frame, even when only a few packets remain. At this
// track's MTU 96 packets cover roughly 110 KiB of encoded video.
// Caller holds m.mu.
func (m *deliveryMeter) pictureWindow(now time.Time, packets int) uint64 {
	window := m.flightWindow(now)
	if packets > 0 && packets <= 96 && window == longFlightBytes &&
		now.Before(m.cleanUntil) && now.Sub(m.refresh.at) < 180*time.Millisecond &&
		m.kbps >= minRefreshKbps && now.Sub(m.updated) < 350*time.Millisecond &&
		!now.Before(m.protection.localStream) && !now.Before(m.protection.remoteStream) &&
		(m.playoutKbps == 0 || !now.Before(m.playoutUntil)) {
		window = max(window, m.refresh.window)
		if m.refresh.window > 0 && m.kbps >= 40000 {
			window = max(window, 128*1024)
		}
	}
	return window
}

// A file must leave room for the next picture. SCTP receipts do not
// grant video delivery credit and never become transport-CC samples.
func (m *deliveryMeter) fileHeadroom(now time.Time, limit uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seenAt.IsZero() || now.Sub(m.seenAt) >= 480*time.Millisecond {
		return true
	}
	window := m.flightWindow(now)
	if now.Before(m.fileUntil) && (m.fastReport.IsZero() || now.Sub(m.fastReport) >= 3*time.Second) {
		// The long-path window already includes the previous file
		// reservation. Count only a prospective increase in its use.
		limit -= min(limit, m.fileBytes)
		return m.sentBytes-m.seenBytes+limit < window
	}
	return m.sentBytes-m.seenBytes+limit < window*3/4
}

func (m *deliveryMeter) noteFileTraffic(now time.Time, bytes int, outstanding uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.protection.charge(now, m.kbps, bytes)
	m.fileBytes = outstanding
	m.fileUntil = now.Add(360 * time.Millisecond)
}

func (m *deliveryMeter) waitForReport(now time.Time, packets int) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seenAt.IsZero() || now.Sub(m.seenAt) >= 480*time.Millisecond ||
		(m.kbps < 3000 && !now.Before(m.drainUntil)) || m.sentBytes-m.seenBytes < m.pictureWindow(now, packets) {
		return nil
	}
	if m.advance == nil {
		m.advance = make(chan struct{})
	}
	return m.advance
}

// Measure from the end of the first packet. The largest arrival gap may be a
// single receiver scheduling pause. Use the next largest as a reference,
// keeping the actual send duration as a lower bound on the wire time.
type packetTrain struct {
	intervals, spaced              int
	sent                           time.Duration
	bytes, micros, largest, second int64
}

func (t *packetTrain) add(bytes uint16, sent time.Duration, received int64) {
	t.intervals++
	t.bytes += int64(bytes)
	t.sent += sent
	t.micros += received
	if received > 0 {
		t.spaced++
	}
	if received >= t.largest {
		t.second, t.largest = t.largest, received
	} else if received > t.second {
		t.second = received
	}
}

func (t packetTrain) rate() int {
	if t.intervals < 3 || t.spaced < 2 {
		return 0
	}
	elapsed := t.micros
	if t.spaced >= 3 && t.largest > 2*t.second {
		elapsed -= t.largest - t.second
	}
	// A Wi-Fi driver can timestamp a whole batch at once. Short, fast
	// samples need more packets and distinct times to disambiguate them.
	if elapsed < 2500 && (t.intervals < 5 || t.spaced < 3) {
		return 0
	}
	return int(t.bytes * 8000 / max(elapsed, t.sent.Microseconds(), 1000))
}

// Ignore an isolated Wi-Fi scheduling gap or a batch timestamped all at
// once. Require two observations at startup and use a short rolling median.
func (m *deliveryMeter) observe(rate int, now time.Time) {
	if now.Before(m.updated) {
		return
	}
	if now.Sub(m.updated) > 20*time.Second {
		m.count = 0
		m.kbps = 0
	}
	// On a confirmed collapse well below 1.2 Mbps, four full rounds can
	// already strand several seconds of a 4K refresh in the router.
	// Require two distinct trains close in time and rate. Keep ordinary
	// changes and all upward moves on the existing quantile filter.
	var collapse int
	if m.count > 0 && rate <= 1200 && now.Sub(m.updated) <= 450*time.Millisecond {
		last := m.samples[(m.count-1)%len(m.samples)]
		high, low := max(last, rate), min(last, rate)
		if high <= 1200 && high*8 <= m.kbps && high <= low*2 {
			collapse = high
		}
	}
	m.updated = now
	ceiling := 120_000
	if now.Before(m.wideUntil) {
		ceiling = 700_000
	}
	m.samples[m.count%len(m.samples)] = min(ceiling, max(250, rate))
	m.count++
	if collapse > 0 {
		// Old fast samples cannot reopen the path on the next report.
		m.samples[0], m.samples[1] = max(250, rate), collapse
		m.count, m.kbps = 2, collapse
		m.drainUntil = now.Add(1500 * time.Millisecond)
		return
	}
	if m.count < 2 {
		return
	}
	samples := m.samples
	n := min(m.count, len(samples))
	slices.Sort(samples[:n])
	target := samples[n/2]
	// Confirm a large change in either direction with a second quantile.
	if m.kbps > 0 && target > m.kbps*3/2 {
		target = max(m.kbps, samples[n/4])
	} else if target*5 < m.kbps*3 {
		target = min(m.kbps, samples[n-1-n/4])
	}
	m.kbps = target
	if target >= 3000 {
		m.drainUntil = time.Time{}
	}
}

func (m *deliveryMeter) estimate(now time.Time) int {
	rate, _ := m.latest(now)
	return rate
}

// A single slow train cannot resize the video, but waiting for the median
// may queue several more frames behind it. Briefly space the next packets
// and repairs when the last complete train was dramatically slower.
func (m *deliveryMeter) pacingRate(now time.Time) int {
	rate, _, _ := m.pacingSample(now)
	return rate
}

func (m *deliveryMeter) pacingSample(now time.Time) (int, time.Time, time.Time) {
	if m == nil {
		return 0, time.Time{}, time.Time{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rate := m.kbps
	if now.Sub(m.updated) > 20*time.Second {
		rate = 0
	}
	if m.count > 0 && now.Sub(m.updated) <= 450*time.Millisecond {
		last := m.samples[(m.count-1)%len(m.samples)]
		if last <= 2500 && last*8 <= m.kbps {
			rate = last
		}
	}
	if m.playoutKbps > 0 && now.Before(m.playoutUntil) && (rate == 0 || rate > m.playoutKbps) {
		rate = m.playoutKbps
	}
	if rate == 0 && now.Sub(m.updated) > 20*time.Second {
		return 0, time.Time{}, time.Time{}
	}
	return rate, m.updated, m.trainSent
}

func (m *deliveryMeter) latest(now time.Time) (int, time.Time) {
	if m == nil {
		return 0, time.Time{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Sub(m.updated) > 20*time.Second {
		return 0, time.Time{}
	}
	return m.kbps, m.updated
}

func (m *deliveryMeter) reset() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.sent[:])
	m.tail = pendingTrain{}
	m.count, m.kbps = 0, 0
	m.drainUntil = time.Time{}
	m.playoutUntil, m.playoutKbps = time.Time{}, 0
	m.holes = lossReports{}
	m.sentBytes, m.seenBytes = 0, 0
	m.seenAt, m.fastReport = time.Time{}, time.Time{}
	m.refresh, m.cleanUntil = refreshCredit{}, time.Time{}
	m.batch = receiptBatch{}
	m.repairUntil = time.Time{}
	m.repairHold = time.Time{}
	m.protection = protectionBudget{}
	m.wideUntil = time.Time{}
	m.controlUntil = time.Time{}
	m.controlBytes = 0
	m.fileUntil, m.fileBytes = time.Time{}, 0
	m.epoch++
	m.wakeSender()
	m.updated = time.Time{}
	m.trainSent = time.Time{}
}

// Adapter for Pion's rolling NACK budget. Reuse the negotiated TWCC meter;
// adding another RTP pacer would double-queue video and delay audio.
type repairBudget struct{ meter *deliveryMeter }

func (b repairBudget) GetTargetBitrate() int {
	kbps := b.meter.pacingRate(time.Now())
	if kbps == 0 || kbps >= 10_000 {
		return 120_000_000
	}
	// The encoder can consume 80% of the link. A lost keyframe must not
	// spend the entire link again on repairs while its replacement is sent.
	return max(96_000, kbps*200)
}

func (repairBudget) AddStream(_ *interceptor.StreamInfo, w interceptor.RTPWriter) interceptor.RTPWriter {
	return w
}
func (repairBudget) WriteRTCP([]rtcp.Packet, interceptor.Attributes) error { return nil }
func (repairBudget) OnTargetBitrateChange(func(int))                       {}
func (repairBudget) GetStats() map[string]any                              { return nil }
func (repairBudget) Close() error                                          { return nil }
