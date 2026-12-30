package main

import (
	"encoding/binary"
	"io"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

func TestRepairFollowsFreshLossAndAvailableHeadroom(t *testing.T) {
	now := time.Unix(12345, 0)
	for _, tc := range []struct {
		name                           string
		kbps, loss, rtt, buffer, nacks int
		queued, want                   bool
	}{
		{"no-loss", 8000, 0, 60, 18, 0, false, false},
		{"fast-repair", 8000, 18, 13, 20, 8, false, false},
		{"little-capacity", 1000, 24, 120, 40, 4, false, false},
		{"growing-queue", 14000, 12, 170, 147, 11, true, false},
		{"repairable", 8000, 19, 110, 78, 7, false, true},
		{"nacks-only", 8000, 0, 55, 36, 10, false, true},
		{"excess-loss", 8000, 120, 75, 70, 25, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &deliveryMeter{kbps: tc.kbps, updated: now}
			m.protectPictures(now, tc.loss, tc.rtt, tc.buffer, tc.nacks, tc.queued)
			if _, active, _ := m.recordMedia(9, 1100, now); active != tc.want {
				t.Fatalf("protection = %t", active)
			}
			if _, active, _ := m.recordMedia(9, 1100, now.Add(3*time.Second)); active {
				t.Fatal("stale estimate")
			}
			m.reset()
			if !m.repairUntil.IsZero() {
				t.Fatal("inherited protection on a new path")
			}
		})
	}
}

func TestRepairYieldsToOutstandingMedia(t *testing.T) {
	now := time.Unix(1200, 0)
	m := &deliveryMeter{kbps: 8000, updated: now}
	m.protectPictures(now, 10, 60, 20, 5, false)
	if !m.reserveRepair(now, 0, 1000) || m.sentBytes != 1000 {
		t.Fatal("missing optional repair")
	}
	for range 90 {
		m.record(5, 1150, now)
	}
	if !m.protection.paused || m.reserveRepair(now, 0, 1000) {
		t.Fatal("parity competed with queued media")
	}
	m.record(12, 100, now.Add(60*time.Millisecond))
	if !m.protection.paused {
		t.Fatal("premature recovery")
	}
	later := now.Add(150 * time.Millisecond)
	m.record(13, 100, later)
	if m.protection.paused || !m.reserveRepair(later, 0, 1000) {
		t.Fatal("never left overload")
	}
	m.reset()
	if m.protection != (protectionBudget{}) || m.reserveRepair(later, 0, 1000) || m.sentBytes != 0 {
		t.Fatal("stale picture charged new path")
	}
}

func TestRepairOnMixedRelayLegs(t *testing.T) {
	now := time.Unix(1105, 0)
	q := newVideoQuality()
	m := &deliveryMeter{kbps: 10000, updated: now}
	q.delivery = m
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD)
	tcp := webrtc.ICECandidateStats{CandidateType: webrtc.ICECandidateTypeRelay, Protocol: "udp", RelayProtocol: "tcp"}
	udp := tcp
	udp.RelayProtocol = "udp"
	for i, tc := range []struct {
		local  webrtc.ICECandidateStats
		suffix string
		ok     bool
	}{
		{tcp, "", true}, {udp, "/s", true}, {tcp, "/s", false}, {udp, "", true},
	} {
		tick := now.Add(time.Duration(i) * time.Second)
		m.updated = tick
		m.observeRelay(tc.local, tick)
		q.command("net/9/105/20/4/0/200"+tc.suffix, tick)
		if m.reserveRepair(tick, 0, 1100) != tc.ok {
			t.Fatal("relay profile", i)
		}
	}
	prev := q.lastFeedback
	q.command("net/9/105/20/4/0/200/bad", prev.Add(time.Second))
	if q.lastFeedback != prev {
		t.Fatal("accepted unknown route marker")
	}
	tcp.RelayProtocol = "tls"
	m.remoteRelay(true, prev)
	m.observeRelay(tcp, prev)
	if m.reserveRepair(prev, 0, 1100) || !m.reserveRepair(prev.Add(3*time.Second), 0, 1100) {
		t.Fatal("stale relay evidence")
	}
}

func TestRepairWaitsAfterBurstAndReordering(t *testing.T) {
	for _, kind := range []string{"burst", "late", "isolated"} {
		t.Run(kind, func(t *testing.T) {
			now := time.Unix(700, 0)
			m := &deliveryMeter{kbps: 8000, updated: now}
			m.protectPictures(now, 15, 100, 45, 4, false)
			fb := burstReport(m, now, 16, 0, 1000)
			switch kind {
			case "late":
				fb.RecvDeltas[3].Delta = -20000
			case "burst":
				fb.RecvDeltas = fb.RecvDeltas[:8]
			case "isolated":
				fb.RecvDeltas = fb.RecvDeltas[:15]
			}
			m.feedback(fb, now)
			m.protectPictures(now.Add(time.Second), 15, 100, 45, 4, false)
			if _, active, _ := m.recordMedia(1, 1100, now.Add(time.Second)); active != (kind == "isolated") {
				t.Fatal("unexpected protection", active)
			}
			m.updated = now.Add(5 * time.Second)
			m.protectPictures(m.updated, 15, 100, 45, 4, false)
			if _, active, _ := m.recordMedia(1, 1100, m.updated); !active {
				t.Fatal("never resumed protection")
			}
			m.reset()
			if !m.repairHold.IsZero() {
				t.Fatal("carried penalty across paths")
			}
		})
	}
}

func TestRepairProtectsOneBoundedTrainWithoutMixingMedia(t *testing.T) {
	info := interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000, MimeType: webrtc.MimeTypeH264,
		PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{{ID: 4, URI: sdp.TransportCCURI}}}
	now := time.Now()
	m := &deliveryMeter{kbps: 8000, updated: now}
	m.protectPictures(now, 16, 90, 31, 6, false)
	media, repairs := 0, 0
	sink := interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		if h.SSRC == 11 {
			media++
			if h.PayloadType != 102 || len(h.GetExtension(4)) != 2 {
				t.Fatal("missing media feedback")
			}
			return len(payload), nil
		}
		repairs++
		if h.SSRC != 71 || h.PayloadType != 118 || h.Timestamp != 987 || h.MarshalSize()+len(payload) > 1232 ||
			len(payload) < 20 || binary.BigEndian.Uint32(payload[12:16]) != 11 || binary.BigEndian.Uint16(payload[16:18]) != 65533 {
			t.Fatal("bad repair header", h, len(payload))
		}
		return 0, io.ErrClosedPipe
	})
	w := m.BindLocalStream(&info, sink)
	write := func(seq uint16, stamp uint32) {
		t.Helper()
		h := rtp.Header{Version: 2, Timestamp: stamp, SSRC: 11, PayloadType: 102, SequenceNumber: seq}
		if _, err := w.Write(&h, make([]byte, 1170), nil); err != nil {
			t.Fatal("optional repair error stopped media", err)
		}
	}
	for seq := 65527; seq < 65533; seq++ {
		write(uint16(seq), 975)
	}
	for seq := 65533; seq < 65541; seq++ {
		write(uint16(seq), 987)
	}
	if media != 14 || repairs != 1 || m.sequence != 14 {
		t.Fatal("unexpected packet accounting", media, repairs, m.sequence)
	}
	info.SSRCForwardErrorCorrection = 0
	if negotiatedRepair(&info) != nil {
		t.Fatal("unnegotiated protection")
	}
	info.SSRCForwardErrorCorrection = 71
	r := negotiatedRepair(&info)
	for i := 0; i < 21; i++ {
		h := rtp.Header{Version: 2, Timestamp: 100, SSRC: 11, PayloadType: 102, SequenceNumber: uint16(i)}
		if p := r.packet(&h, make([]byte, 1100), now.Add(time.Duration(i/7)*100*time.Millisecond), 0); p != nil {
			t.Fatal("parity for a stale batch")
		}
	}
}
