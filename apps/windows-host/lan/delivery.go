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
	mu       sync.Mutex
	sequence uint16
	sent     [4096]sentPacket
	samples  [5]int
	count    int
	updated  time.Time
	kbps     int
}

type sentPacket struct {
	at         time.Time
	stamp      uint32
	seq, bytes uint16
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
	return interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, attrs interceptor.Attributes) (int, error) {
		var value [2]byte
		binary.BigEndian.PutUint16(value[:], m.record(h.Timestamp, len(payload), time.Now()))
		if id > 14 {
			h.Extension = true
			h.ExtensionProfile = rtp.ExtensionProfileTwoByte
		}
		if err := h.SetExtension(id, value[:]); err != nil {
			return 0, err
		}
		return writer.Write(h, payload, attrs)
	})
}

func (m *deliveryMeter) record(stamp uint32, size int, now time.Time) uint16 {
	m.mu.Lock()
	defer m.mu.Unlock()
	seq := m.sequence
	m.sequence++
	m.sent[int(seq)%len(m.sent)] = sentPacket{now, stamp, seq, uint16(size)}
	return seq
}

// Estimate how quickly an actual packet burst drains, not average application
// throughput. Time between separate pictures (especially a still desktop) says
// nothing about the link's capacity. Only use complete, locally matched reports.
func (m *deliveryMeter) feedback(fb *rtcp.TransportLayerCC, now time.Time) {
	n := len(fb.RecvDeltas)
	if n < 4 || n > 512 || int(fb.PacketStatusCount) != n {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var prev sentPacket
	var train packetTrain
	var longest, rate int
	for i, delta := range fb.RecvDeltas {
		seq := fb.BaseSequenceNumber + uint16(i)
		slot := &m.sent[int(seq)%len(m.sent)]
		if delta == nil || delta.Delta < 0 || delta.Delta > 100_000 ||
			slot.seq != seq || slot.at.IsZero() || now.Before(slot.at) || now.Sub(slot.at) > 2*time.Second {
			return
		}
		cur := *slot
		*slot = sentPacket{}
		gap := cur.at.Sub(prev.at)
		if cur.bytes < 900 || prev.bytes < 900 || cur.stamp != prev.stamp ||
			gap < 0 || gap > 4*time.Millisecond {
			train = packetTrain{}
		} else {
			train.add(cur.bytes, gap, delta.Delta)
			if train.intervals > longest {
				if sample := train.rate(); sample > 0 {
					longest, rate = train.intervals, sample
				}
			}
		}
		prev = cur
	}
	if rate != 0 {
		m.observe(rate, now)
	}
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
	m.updated = now
	m.samples[m.count%len(m.samples)] = min(120_000, max(250, rate))
	m.count++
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
}

func (m *deliveryMeter) estimate(now time.Time) int {
	rate, _ := m.latest(now)
	return rate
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
	m.count, m.kbps = 0, 0
	m.updated = time.Time{}
}
