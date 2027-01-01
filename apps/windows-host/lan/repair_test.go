package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/flexfec"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

func BenchmarkPictureRepair(b *testing.B) {
	r := negotiatedRepair(&interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000,
		MimeType: webrtc.MimeTypeH264, PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71})
	at := time.Unix(50, 0)
	h := rtp.Header{Version: 2, SSRC: 11, PayloadType: 102}
	if err := h.SetExtension(4, []byte{0, 1}); err != nil {
		b.Fatal(err)
	}
	payload := make([]byte, 1160)
	b.SetBytes(int64(len(payload) * 8))
	b.ReportAllocs()
	for b.Loop() {
		h.Timestamp += 3000
		for j := range 8 {
			h.SequenceNumber++
			h.Marker = j == 7
			if (r.packet(&h, payload, at, 0) != nil) != h.Marker {
				b.Fatal("one repair expected after the eighth packet")
			}
		}
	}
}

func TestRepairMatchesPionMask(t *testing.T) {
	info := &interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000, MimeType: webrtc.MimeTypeH264,
		PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71}
	reference := flexfec.NewFlexEncoder03(118, 71)
	m := &deliveryMeter{}
	r := negotiatedRepair(info)
	r.meter = m
	now := time.Unix(20, 0)
	var retained *rtp.Packet
	var snapshot []byte
	for frame := range 108 {
		n := 8 + frame%9
		stamp := uint32(0xfffff000) + uint32(frame*3000)
		picture := make([]rtp.Packet, n)
		for i := range n {
			size := 960 + (frame+13*i)%154
			if n > 8 && i == n-1 && (frame%2 == 0 || n == 16) {
				size = 1 + frame
			}
			h := rtp.Header{Version: 2, SSRC: 11, Timestamp: stamp, Marker: i == n-1, PayloadType: 102,
				SequenceNumber: uint16(i - 4)}
			if i%3 == 0 {
				h.CSRC = []uint32{1, 2}
			}
			if i%4 == 0 {
				h.Padding, h.PaddingSize = true, 3
			}
			if frame%2 != 0 {
				h.Extension, h.ExtensionProfile = true, rtp.ExtensionProfileTwoByte
				if err := h.SetExtension(21, []byte{4, 5, 6}); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.SetExtension(4, []byte{byte(i), byte(frame)}); err != nil {
				t.Fatal(err)
			}
			data := bytes.Repeat([]byte{byte(frame + 5*i)}, size)
			picture[i] = rtp.Packet{Header: h, Payload: data}
		}
		m.noteRepairEnd(&picture[n-1], 0)
		var got *rtp.Packet
		for i := range picture {
			h, data := picture[i].Header.Clone(), bytes.Clone(picture[i].Payload)
			got = r.packet(&h, data, now, 0)
			clear(data)
			clear(h.GetExtension(4))
			if (got != nil) != h.Marker {
				t.Fatalf("unexpected emission at packet %d/%d", i+1, n)
			}
		}
		want := reference.EncodeFec(picture, 1)
		if len(want) != 1 || got.Timestamp != stamp {
			t.Fatal("expected a repair for the current picture")
		}
		want[0].Timestamp = stamp
		a, err := want[0].Marshal()
		b, err2 := got.Marshal()
		if err != nil || err2 != nil || !bytes.Equal(a, b) {
			t.Fatalf("different FlexFEC wire bytes in frame %d", frame)
		}
		if retained != nil && !bytes.Equal(snapshot, retained.Payload) {
			t.Fatal("reused a repair buffer still owned by the writer")
		}
		retained, snapshot = got, bytes.Clone(got.Payload)
	}
}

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

func TestRepairExtendsLastGroupToShortMarker(t *testing.T) {
	// Reserve exactly as many repair packets as the old eight-full-packet
	// groups, even when every frame ends with a short marker.
	for full := 1; full <= 128; full++ {
		info := &interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000, MimeType: webrtc.MimeTypeH264,
			PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71}
		m := &deliveryMeter{}
		r := negotiatedRepair(info)
		r.meter = m
		at := time.Unix(50, 0)
		var total int
		for frame := uint32(1); frame <= 3; frame++ {
			// The final group can straddle a sequence-number wrap, including
			// after the video track removes packets of a retired frame.
			const omitted = 47
			last := rtp.Header{Marker: true, SequenceNumber: omitted + 1, Timestamp: frame}
			m.noteRepairEnd(&rtp.Packet{Header: last, Payload: make([]byte, 37)}, omitted)
			covered := false
			for i := 0; i <= full; i++ {
				h := rtp.Header{Version: 2, SSRC: 11, PayloadType: 102, Timestamp: frame,
					SequenceNumber: uint16(i - full + 1), Marker: i == full}
				size := 1150
				if h.Marker {
					size = 37
				}
				payload := make([]byte, size)
				payload[0] = byte(i + 1)
				p := r.packet(&h, payload, at, 0)
				at = at.Add(200 * time.Microsecond)
				if p == nil {
					continue
				}
				total++
				if p.MarshalSize() > 1232 || p.Timestamp != frame {
					t.Fatal("oversized parity or mixed pictures")
				}
				begin := binary.BigEndian.Uint16(p.Payload[16:])
				n := int(h.SequenceNumber-begin) + 1
				header := 20
				if n == 16 {
					header = 24
					if binary.BigEndian.Uint16(p.Payload[18:]) != 0x7fff || binary.BigEndian.Uint32(p.Payload[20:]) != 0xc0000000 {
						t.Fatal("invalid second mask")
					}
				} else if n < 8 || n > 15 || binary.BigEndian.Uint16(p.Payload[18:]) != uint16(0xffff<<(15-n)) {
					t.Fatalf("bad short mask for %d fragments, group size %d", full, n)
				}
				if h.Marker {
					covered = true
					b, length, pt := byte(0), uint16(0), byte(0)
					for j := i - n + 1; j < i; j++ {
						b ^= byte(j + 1)
						length ^= 1150
						pt ^= 102
					}
					if p.Payload[1]^pt != 0x80|102 || binary.BigEndian.Uint16(p.Payload[2:])^length != 37 ||
						p.Payload[header]^b != payload[0] {
						t.Fatalf("cannot reconstruct marker for %d fragments", full)
					}
				}
			}
			if covered != (full >= 8) || total != int(frame)*(full/8) {
				t.Fatalf("full=%d frame=%d covered=%v total=%d", full, frame, covered, total)
			}
		}
	}
}

func TestRepairIncludesSmallNALBeforeMarker(t *testing.T) {
	// The final NAL can be short and a preceding fragment can also be
	// short. Once eight full packets have paid for parity, neither
	// should cause the complete group to be discarded.
	info := interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000, MimeType: webrtc.MimeTypeH264,
		PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{{ID: 4, URI: sdp.TransportCCURI}}}
	now := time.Now()
	m := &deliveryMeter{kbps: 8000, updated: now}
	m.protectPictures(now, 12, 90, 24, 4, false)
	media, parity := 0, 0
	w := m.BindLocalStream(&info, interceptor.RTPWriterFunc(func(h *rtp.Header, p []byte, _ interceptor.Attributes) (int, error) {
		switch h.SSRC {
		case 11:
			media++
		case 71:
			if media != 10 || len(p) < 20 || binary.BigEndian.Uint16(p[18:]) != 0xffe0 {
				t.Fatal("parity overtook media or omitted a fragment")
			}
			parity++
		}
		return len(p), nil
	}))
	m.noteRepairEnd(&rtp.Packet{Header: rtp.Header{Timestamp: 52, Marker: true, SequenceNumber: 21}}, 0)
	for i, size := range []int{1160, 1160, 1160, 1160, 1160, 1160, 1160, 1160, 120, 40} {
		h := &rtp.Header{Version: 2, SSRC: 11, PayloadType: 102, Timestamp: 52,
			SequenceNumber: uint16(12 + i), Marker: i == 9}
		if _, err := w.Write(h, make([]byte, size), nil); err != nil || media != i+1 {
			t.Fatalf("media delayed at %d: %v", i, err)
		}
	}
	if parity != 1 || m.sequence != 10 {
		t.Fatalf("expected one repair and ten TWCC entries, got %d, %d", parity, m.sequence)
	}
}

func TestRepairDoesNotCountShortAfterInterruptedGroup(t *testing.T) {
	m := &deliveryMeter{}
	r := negotiatedRepair(&interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000,
		MimeType: webrtc.MimeTypeH264, PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71})
	r.meter = m
	m.noteRepairEnd(&rtp.Packet{Header: rtp.Header{Timestamp: 123, Marker: true, SequenceNumber: 10}}, 0)
	now := time.Unix(50, 0)
	for seq := range 16 {
		size := 1100
		h := rtp.Header{Version: 2, Timestamp: 123, SequenceNumber: uint16(seq), SSRC: 11,
			PayloadType: 102, Marker: seq == 15}
		if seq >= 8 {
			h.Timestamp++
		}
		if seq == 8 {
			size = 15
		}
		if r.packet(&h, make([]byte, size), now, 0) != nil {
			t.Fatalf("used a short fragment from a new picture to fund repair at %d", seq)
		}
	}
}

func TestRepairKeepsTwoFullGroups(t *testing.T) {
	info := &interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000, MimeType: webrtc.MimeTypeH264,
		PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71}
	m := &deliveryMeter{}
	r := negotiatedRepair(info)
	r.meter = m
	m.noteRepairEnd(&rtp.Packet{Header: rtp.Header{Timestamp: 5, Marker: true, SequenceNumber: 15}, Payload: make([]byte, 960)}, 0)
	for seq := range 16 {
		h := rtp.Header{Version: 2, SSRC: 11, Timestamp: 5, SequenceNumber: uint16(seq), Marker: seq == 15, PayloadType: 102}
		if (r.packet(&h, make([]byte, 960), time.Time{}, 0) != nil) != (seq == 7 || seq == 15) {
			t.Fatal("reduced protection of consecutive full groups")
		}
	}
}

func TestRepairRequiresPromisedFinalMarker(t *testing.T) {
	for _, end := range []uint16{8, 14, 15} {
		m := &deliveryMeter{}
		r := negotiatedRepair(&interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000,
			MimeType: webrtc.MimeTypeH264, PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71})
		r.meter = m
		m.noteRepairEnd(&rtp.Packet{Header: rtp.Header{Marker: true, SequenceNumber: end, Timestamp: 123},
			Payload: make([]byte, 37)}, 0)
		// Unexpected media continues after the declared end. Never
		// lengthen a pending group past its original marker position.
		for seq := uint16(0); seq <= 15; seq++ {
			h := rtp.Header{Version: 2, SSRC: 11, Timestamp: 123, SequenceNumber: seq, PayloadType: 102}
			if p := r.packet(&h, make([]byte, 1100), time.Time{}, 0); p != nil {
				t.Fatalf("protected through %d despite missing marker %d", seq, end)
			}
		}
		for seq := uint16(16); seq < 24; seq++ {
			h := rtp.Header{Version: 2, SSRC: 11, Timestamp: 456, SequenceNumber: seq, PayloadType: 102, Marker: seq == 23}
			if (r.packet(&h, make([]byte, 1100), time.Time{}, 0) != nil) != h.Marker {
				t.Fatal("a broken tail affected the next picture")
			}
		}
	}
}

func TestRepairAbandonsIncompleteExtendedGroup(t *testing.T) {
	for _, fault := range []string{"path", "late", "hole", "new-picture", "missing-marker", "oversized"} {
		t.Run(fault, func(t *testing.T) {
			m := &deliveryMeter{}
			r := negotiatedRepair(&interceptor.StreamInfo{SSRC: 11, PayloadType: 102, ClockRate: 90000,
				MimeType: webrtc.MimeTypeH264, PayloadTypeForwardErrorCorrection: 118, SSRCForwardErrorCorrection: 71})
			r.meter = m
			m.noteRepairEnd(&rtp.Packet{Header: rtp.Header{Marker: true, SequenceNumber: 8, Timestamp: 1}}, 0)
			at := time.Unix(100, 0)
			for seq := uint16(0); seq <= 8; seq++ {
				h := &rtp.Header{Version: 2, Timestamp: 1, SequenceNumber: seq, SSRC: 11, PayloadType: 102}
				var epoch uint64
				size := 1100
				if seq == 8 {
					h.Marker, size = true, 48
					switch fault {
					case "path":
						m.reset()
						epoch++
					case "late":
						at = at.Add(61 * time.Millisecond)
					case "hole":
						h.SequenceNumber++
					case "new-picture":
						h.Timestamp++
					case "missing-marker":
						h.Marker = false
					case "oversized":
						size = 1200
					}
				}
				if p := r.packet(h, make([]byte, size), at, epoch); p != nil {
					t.Fatal("protected a stale or broken tail")
				}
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
