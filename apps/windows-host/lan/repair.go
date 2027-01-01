package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/binary"
	"sync"
	"time"

	"github.com/pion/interceptor"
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
	lastStamp                 uint32
	lastSeq                   uint16
	tailRoom                  uint16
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

// draft-ietf-payload-flexible-fec-scheme-03 (as negotiated with WebRTC)
// has 15 media bits in its first mask. Use a second mask only for a
// short marker that cannot finish another group of full fragments.
const (
	repairGroupSize  = 8
	shortMaskSize    = 15
	maxRepairGroup   = shortMaskSize + 1
	minRepairPayload = 960
	repairHeader     = 20 // FlexFEC-03, one SSRC and the short mask
	fixedRTPHeader   = 12
	maxRepairMedia   = 1200
)

func (m *deliveryMeter) noteRepairEnd(last *rtp.Packet, omitted uint16) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.protection.tailRoom = 0
	if last.Marker {
		m.protection.tailRoom = shortMaskSize - repairGroupSize
		if len(last.Payload) > 0 && len(last.Payload) < minRepairPayload {
			m.protection.tailRoom++
		}
	}
	m.protection.lastStamp = last.Timestamp
	m.protection.lastSeq = last.SequenceNumber - omitted
}

func (m *deliveryMeter) repairTailSize(h *rtp.Header, epoch uint64) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := &m.protection
	left := b.lastSeq - h.SequenceNumber
	if m.epoch != epoch || b.lastStamp != h.Timestamp || left > b.tailRoom {
		return 0
	}
	return int(left)
}

type pictureRepair struct {
	mu     sync.Mutex
	meter  *deliveryMeter
	ssrc   uint32
	header rtp.Header
	next   uint16
	start  time.Time
	epoch  uint64
	count  int
	end    int
	size   int
	parity [repairHeader + maxRepairMedia - fixedRTPHeader]byte
}

func negotiatedRepair(info *interceptor.StreamInfo) *pictureRepair {
	if info.SSRCForwardErrorCorrection == 0 || info.PayloadTypeForwardErrorCorrection == 0 ||
		info.MimeType == "" || info.ClockRate != 90000 {
		return nil
	}
	// Keep the initial repair sequence used by Pion, separate from media.
	return &pictureRepair{ssrc: info.SSRC, header: rtp.Header{Version: 2, SequenceNumber: 1000,
		SSRC: info.SSRCForwardErrorCorrection, PayloadType: info.PayloadTypeForwardErrorCorrection}}
}

// Preserve the budget of one parity per eight full fragments of the
// same picture. If the last group also fits its tail, protect through
// the marker. Only parity waits for the tail. Media is already written.
func (r *pictureRepair) packet(h *rtp.Header, payload []byte, now time.Time, epoch uint64) *rtp.Packet {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.count != 0 && (r.header.Timestamp != h.Timestamp || r.next != h.SequenceNumber ||
		now.Before(r.start) || now.Sub(r.start) > 60*time.Millisecond || r.epoch != epoch) {
		r.count = 0
	}
	if h.SSRC != r.ssrc || len(payload) == 0 || len(payload) > maxRepairMedia ||
		len(payload) < minRepairPayload && r.count < repairGroupSize {
		r.count = 0
		return nil
	}
	// Fold each packet once while the caller still owns it. No separate
	// payload or extension clones and no batch of work on the last packet.
	var wire [maxRepairMedia]byte
	media := rtp.Packet{Header: *h, Payload: payload}
	n, err := media.MarshalTo(wire[:])
	if err != nil || n < fixedRTPHeader {
		r.count = 0
		return nil
	}
	if r.count == 0 {
		r.start, r.epoch, r.header.Timestamp = now, epoch, h.Timestamp
		clear(r.parity[:])
		r.size = 0
		r.parity[8] = 1
		binary.BigEndian.PutUint32(r.parity[12:], r.ssrc)
		binary.BigEndian.PutUint16(r.parity[16:], h.SequenceNumber)
	}
	// Length and protection include CSRCs, extensions and any RTP padding.
	body := wire[fixedRTPHeader:n]
	r.parity[0] ^= wire[0] & 0x3f
	r.parity[1] ^= wire[1]
	length := binary.BigEndian.Uint16(r.parity[2:]) ^ uint16(len(body))
	binary.BigEndian.PutUint16(r.parity[2:], length)
	sum := r.parity[repairHeader:]
	subtle.XORBytes(sum, sum, body)
	r.size = max(r.size, len(body))
	r.next = h.SequenceNumber + 1
	r.count++
	if r.count < repairGroupSize {
		if h.Marker {
			r.count = 0
		}
		return nil
	}
	if r.count == repairGroupSize {
		r.end = repairGroupSize
		if !h.Marker {
			r.end += r.meter.repairTailSize(h, epoch)
		}
	}
	if r.count < r.end && !h.Marker {
		return nil
	}
	// An extended group must end on the exact advertised marker.
	if r.end > repairGroupSize && (!h.Marker || r.count != r.end ||
		r.count == maxRepairGroup && len(payload) >= minRepairPayload) {
		r.count = 0
		return nil
	}
	// All timestamps in this group are equal. The high bit of the
	// final mask is the FlexFEC-03 termination flag.
	if r.count%2 == 1 {
		binary.BigEndian.PutUint32(r.parity[4:], h.Timestamp)
	}
	out := &rtp.Packet{Header: r.header}
	if r.count <= shortMaskSize {
		binary.BigEndian.PutUint16(r.parity[18:], uint16(0xffff<<(shortMaskSize-r.count)))
		out.Payload = bytes.Clone(r.parity[:repairHeader+r.size])
	} else {
		// Fifteen media bits, then K=1 and one more protected position.
		out.Payload = make([]byte, repairHeader+4+r.size)
		copy(out.Payload, r.parity[:18])
		binary.BigEndian.PutUint16(out.Payload[18:], 0x7fff)
		binary.BigEndian.PutUint32(out.Payload[20:], 0xc0000000)
		copy(out.Payload[repairHeader+4:], r.parity[repairHeader:repairHeader+r.size])
	}
	r.header.SequenceNumber++
	r.count = 0
	return out
}
