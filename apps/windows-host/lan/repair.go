package main

import (
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/flexfec"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// Shared wire budget for new video, audio, retransmissions and parity.
// Only parity yields to this budget. No wait is ever introduced on the
// capture path, input channel, retransmission or audio writer.
type protectionBudget struct {
	last                      time.Time
	debt                      int64 // bit * 1000
	paused                    bool
	localStream, remoteStream time.Time
}

func (b *protectionBudget) charge(now time.Time, kbps, size int) {
	if kbps <= 0 || now.Sub(b.last) >= time.Second {
		b.debt, b.paused = 0, false
	} else if now.After(b.last) {
		// Drain at 90% of matched TWCC capacity. Reserve the balance for
		// control packets, RTCP and variation between packet trains.
		b.debt = max(0, b.debt-now.Sub(b.last).Microseconds()*int64(kbps)*9/10)
	}
	if now.After(b.last) {
		b.last = now
	}
	if kbps <= 0 {
		return
	}
	b.debt = min(int64(kbps)*300_000, b.debt+int64(size)*8000)
	switch {
	case b.debt >= int64(kbps)*100_000:
		b.paused = true
	case b.debt <= int64(kbps)*30_000:
		b.paused = false
	}
}

func (m *deliveryMeter) reserveRepair(now time.Time, epoch uint64, bytes int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := &m.protection
	if m.epoch != epoch || !now.Before(m.repairUntil) || m.kbps < 2400 ||
		b.paused || now.Before(b.localStream) && now.Before(b.remoteStream) ||
		b.debt+int64(bytes)*8000 > int64(m.kbps)*100_000 {
		return false
	}
	b.charge(now, m.kbps, bytes)
	// FEC does not have its own TWCC entry. Include it in the byte
	// position of the next media packet, never fabricate a receipt.
	m.sentBytes += uint64(bytes)
	return true
}

// TURN/TCP still advertises a UDP relay candidate. Verify the individual
// client-to-relay legs. A single stream leg cannot rule out UDP loss
// on the other side. Never infer the remote transport from its IP.
func (m *deliveryMeter) observeRelay(local webrtc.ICECandidateStats, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.protection.localStream = time.Time{}
	if local.CandidateType == webrtc.ICECandidateTypeRelay && (local.RelayProtocol == "tcp" || local.RelayProtocol == "tls") {
		m.protection.localStream = now.Add(2500 * time.Millisecond)
	}
}

func (m *deliveryMeter) remoteRelay(stream bool, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.protection.remoteStream = time.Time{}
	if stream {
		m.protection.remoteStream = now.Add(2500 * time.Millisecond)
	}
}

// A repair packet can avoid a full RTT on a lightly lossy path. It would
// make an overloaded uplink worse. Use only recent feedback on this path.
func (m *deliveryMeter) protectPictures(now time.Time, loss, rtt, buffer, nacks int, queued bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Before(m.repairHold) || queued || loss > 65 || nacks > 65 || rtt < 35 || rtt > 340 || buffer < 0 || buffer > 220 ||
		m.kbps < 2400 || now.Sub(m.updated) > 2400*time.Millisecond {
		m.repairUntil = time.Time{}
		return
	}
	if loss >= 5 || nacks >= 3 {
		m.repairUntil = now.Add(6 * time.Second)
	}
}

// Called with the delivery lock. Delayed-but-present packets and long
// bursts need a different response from isolated media loss.
func (m *deliveryMeter) holdRepair(now time.Time) {
	m.repairUntil = time.Time{}
	m.repairHold = now.Add(4 * time.Second)
}

const repairGroupSize = 8

type pictureRepair struct {
	mu      sync.Mutex
	encoder *flexfec.FlexEncoder03
	ssrc    uint32
	count   int
	start   time.Time
	epoch   uint64
	packets [repairGroupSize]rtp.Packet
	data    [repairGroupSize][1200]byte
}

func negotiatedRepair(info *interceptor.StreamInfo) *pictureRepair {
	if info.SSRCForwardErrorCorrection == 0 || info.PayloadTypeForwardErrorCorrection == 0 ||
		info.MimeType == "" || info.ClockRate != 90000 {
		return nil
	}
	return &pictureRepair{ssrc: info.SSRC, encoder: flexfec.NewFlexEncoder03(info.PayloadTypeForwardErrorCorrection, info.SSRCForwardErrorCorrection)}
}

// One parity packet protects eight consecutive near-MTU packets within
// one picture. Never delay media to fill a group. Clone only while active,
// because RTP buffers can be reused after WriteRTP returns.
func (r *pictureRepair) packet(h *rtp.Header, payload []byte, now time.Time, epoch uint64) *rtp.Packet {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h.SSRC != r.ssrc || len(payload) < 960 || len(payload) > 1200 || h.MarshalSize()+len(payload) > 1200 {
		r.count = 0
		return nil
	}
	if r.count != 0 {
		prev := &r.packets[r.count-1]
		if prev.Timestamp != h.Timestamp || prev.SequenceNumber+1 != h.SequenceNumber ||
			now.Before(r.start) || now.Sub(r.start) > 60*time.Millisecond || r.epoch != epoch {
			r.count = 0
		}
	}
	if r.count == 0 {
		r.start, r.epoch = now, epoch
	}
	dst := r.data[r.count][:len(payload)]
	copy(dst, payload)
	r.packets[r.count] = rtp.Packet{Header: h.Clone(), Payload: dst}
	r.count++
	if r.count != len(r.packets) {
		return nil
	}
	r.count = 0
	repairs := r.encoder.EncodeFec(r.packets[:], 1)
	if len(repairs) != 1 || repairs[0].MarshalSize() > 1232 {
		return nil
	}
	repairs[0].Timestamp = h.Timestamp
	return &repairs[0]
}
