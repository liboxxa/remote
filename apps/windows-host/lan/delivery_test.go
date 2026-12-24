package main

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4/pkg/media"
)

func TestDeliveryNegotiatedAcrossTracks(t *testing.T) {
	m := &deliveryMeter{sequence: 65535}
	for _, tc := range []struct {
		id  int
		seq uint16
	}{{0, 0}, {7, 65535}, {18, 0}, {7, 1}} {
		info := &interceptor.StreamInfo{}
		if tc.id > 0 {
			info.RTPHeaderExtensions = []interceptor.RTPHeaderExtension{{URI: sdp.TransportCCURI, ID: tc.id}}
		}
		called := false
		write := m.BindLocalStream(info, interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
			called = true
			if len(h.GetExtension(3)) != 3 || h.MarshalSize()+len(payload) > 1200 {
				t.Fatalf("invalid playout / MTU after adding id %d", tc.id)
			}
			if tc.id == 0 {
				if len(h.Extensions) != 1 {
					t.Fatal("attached an unnegotiated extension")
				}
			} else if value := h.GetExtension(uint8(tc.id)); len(value) != 2 || binary.BigEndian.Uint16(value) != tc.seq {
				t.Fatalf("wrong transport sequence: %x", value)
			}
			return len(payload), nil
		}))
		h := &rtp.Header{Version: 2, Timestamp: 918}
		if err := h.SetExtension(3, []byte{0, 0, 10}); err != nil {
			t.Fatal(err)
		}
		if _, err := write.Write(h, make([]byte, 1172), nil); err != nil || !called {
			t.Fatal("undelivered packet", err)
		}
	}
}

func burstReport(m *deliveryMeter, start time.Time, count int, gap time.Duration, delta int64) *rtcp.TransportLayerCC {
	fb := &rtcp.TransportLayerCC{BaseSequenceNumber: m.sequence, PacketStatusCount: uint16(count)}
	for i := range count {
		m.record(9, 1000, start.Add(time.Duration(i)*gap))
		fb.RecvDeltas = append(fb.RecvDeltas, &rtcp.RecvDelta{Delta: delta})
	}
	return fb
}

func TestDeliveryMatchesBurstsAndForgetsOldRoute(t *testing.T) {
	m := &deliveryMeter{sequence: 65533}
	now := time.Unix(1000, 0)
	for i := range 5 {
		fb := burstReport(m, now, 10, 100*time.Microsecond, 4000)
		// The first delta measures an unrelated reference offset.
		fb.RecvDeltas[0].Delta = 51000
		now = now.Add(time.Second)
		m.feedback(fb, now)
		m.feedback(fb, now)
		if i == 0 && m.estimate(now) != 0 {
			t.Fatal("a duplicate report produced an estimate")
		}
	}
	if k := m.estimate(now); k != 2000 {
		t.Fatalf("rate %d kbps", k)
	}
	for range 2 {
		now = now.Add(time.Second)
		m.feedback(burstReport(m, now, 5, 0, 0), now)
	}
	if m.estimate(now) != 2000 {
		t.Fatal("coalesced timestamps forced a large upgrade")
	}
	for range 5 {
		now = now.Add(time.Second)
		m.feedback(burstReport(m, now, 8, 0, 1000), now)
	}
	if m.estimate(now) != 8000 || m.estimate(now.Add(21*time.Second)) != 0 {
		t.Fatal("capacity did not recover and expire")
	}
	pending := burstReport(m, now, 8, 0, 1000)
	end := m.sequence
	m.reset()
	m.feedback(pending, now)
	if m.sequence != end || m.count != 0 || m.estimate(now) != 0 {
		t.Fatal("late feedback crossed a path boundary")
	}
}

func TestDeliveryRejectsSparseOrUnmatchedPackets(t *testing.T) {
	now := time.Unix(100, 0)
	m := &deliveryMeter{}
	m.feedback(burstReport(m, now, 5, 10*time.Millisecond, 10_000), now.Add(time.Second))
	m.feedback(burstReport(m, now, 5, 0, 4000), now.Add(3*time.Second))
	m.feedback(burstReport(m, now, 513, 0, 4000), now)
	m.feedback(burstReport(m, now, 3, 0, 4000), now)
	m.feedback(burstReport(m, now, 5, 0, -10), now)
	m.feedback(burstReport(m, now, 5, 0, 200_000), now)
	fb := burstReport(m, now, 6, 0, 4000)
	fb.PacketStatusCount++
	m.feedback(fb, now)
	fb = burstReport(m, now, 5, 0, 4000)
	fb.RecvDeltas[4] = nil
	m.feedback(fb, now)
	fb = burstReport(m, now, 5, 0, 4000)
	for i := range fb.RecvDeltas {
		m.sent[(int(fb.BaseSequenceNumber)+i)%len(m.sent)].stamp = uint32(i)
	}
	m.feedback(fb, now)
	if m.count != 0 {
		t.Fatal("partial or application-limited traffic counted as a capacity probe")
	}
}

func TestDeliveryDistinguishesSchedulingGapsFromRealSlowdowns(t *testing.T) {
	now := time.Unix(110, 0)
	m := &deliveryMeter{}
	measure := func(gap time.Duration, deltas ...int64) {
		fb := burstReport(m, now, len(deltas)+1, gap, 0)
		for i, delta := range deltas {
			fb.RecvDeltas[i+1].Delta = delta
		}
		now = now.Add(100 * time.Millisecond)
		m.feedback(fb, now)
	}
	for range 5 {
		// A receiver thread paused once for 12 ms mid-picture.
		measure(0, 500, 500, 500, 12000, 500, 500, 500, 500)
	}
	if m.estimate(now) != 16000 {
		t.Fatal("one scheduling gap throttled a fast link", m.estimate(now))
	}
	for range 5 {
		// A fast delivery still has several independent timestamps.
		measure(0, 250, 0, 250, 250, 250, 250, 0, 250)
	}
	if m.estimate(now) < 40000 {
		t.Fatal("fast delivery could not recover from an earlier slow estimate")
	}
	for range 3 {
		measure(0, 4000, 4000, 4000, 4000, 4000)
	}
	if m.estimate(now) < 40000 {
		t.Fatal("inconsistent bursts caused a large downward jump")
	}
	measure(0, 4000, 4000, 4000, 4000, 4000)
	if m.estimate(now) != 2000 {
		t.Fatal("confirmation of a sustained drop took too long")
	}
	for range 5 {
		measure(time.Millisecond, 250, 250, 250, 250, 250, 250, 250)
	}
	if m.estimate(now) != 8000 {
		t.Fatal("a compressed arrival burst exceeded the actual send rate", m.estimate(now))
	}
}

func TestFramePacingBounds(t *testing.T) {
	for _, tc := range []struct {
		packets, kbps int
		want          time.Duration
	}{
		{3, 1500, 0}, {20, 0, 0}, {120, 0, 8 * time.Millisecond}, {120, 80000, 8 * time.Millisecond},
		{40, 2000, 176 * time.Millisecond}, {800, 250, 320 * time.Millisecond},
	} {
		_, window := framePacing(time.Second/30, tc.packets, tc.kbps)
		if window != tc.want {
			t.Errorf("pacing %+v: got %v", tc, window)
		}
	}
	v, err := newVideoTrack()
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte{0, 0, 1, 0x65}, make([]byte, 64000)...)
	packets := v.packetizer.Packetize(payload, 3000)
	if len(packets) < 50 {
		t.Fatal("bad RTP test picture")
	}
	for _, p := range packets {
		if p.MarshalSize() > 1184 {
			t.Fatal("no room for both RTP extensions")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.ctx = ctx
	v.delivery = &deliveryMeter{kbps: 1000, updated: time.Now()}
	cancel()
	if _, err := v.write(media.Sample{Data: payload, Duration: time.Second / 30}); err != context.Canceled {
		t.Fatal("pending picture was not interrupted by disconnect", err)
	}
}

func TestBudgetPreservesManualRateAndRejectsLargeResize(t *testing.T) {
	q := newVideoQuality()
	now := time.Unix(400, 0)
	q.delivery = &deliveryMeter{kbps: 3400, updated: now}
	modes := videoIndependent | videoResize | videoQuadHD
	q.settingsFrame(0, 0, modes)
	f := videoFrameInfo{width: 1706, height: 1066, resolution: 1}
	if limit := q.encoderLimit(f, 85230, now); limit != 10 {
		t.Fatalf("expected 2.5 Mbps cap, code %d", limit)
	}
	if q.budget.canResize(1) {
		t.Fatal("would expand to a 450 ms keyframe")
	}
	f.encoderTimed = true
	for i := range 25 {
		now = now.Add(time.Second)
		q.delivery.updated = now
		size := 21
		if i == 17 {
			size = 85164
		}
		q.encoderLimit(f, size, now)
		if q.budget.canResize(1) {
			t.Fatal("an idle P frame replaced the resize cost at", i)
		}
	}
	if q.budget.canRaiseRate(modes, 1, 1) {
		t.Fatal("narrow connection would repeatedly try the 22 Mbps tier")
	}
	q.command("settings/2/2", now)
	if q.encoderLimit(f, 30, now) != 0 {
		t.Fatal("pinned bitrate stayed capped")
	}
	q.command("settings/a/a", now)
	q.delivery.kbps = 30_000
	if q.encoderLimit(f, 1000, now) != 72 || q.budget.limitKbps() != 24_000 ||
		!q.budget.canResize(1) || !q.budget.canRaiseRate(modes, 1, 1) {
		t.Fatal("failed to restore detail at 30 Mbps")
	}
	q.delivery.kbps = 1800
	if q.encoderLimit(f, 1000, now.Add(100*time.Millisecond)) != 5 {
		t.Fatal("bandwidth collapse waited for a timer")
	}
	q.resetPathFeedback()
	if q.encoderLimit(f, 1000, now.Add(time.Second)) != 0 || !q.budget.canResize(1) {
		t.Fatal("stale route survived reset")
	}
}

func TestLongRTTStillDesktopAvoidsIDRStormAndResolutionCycles(t *testing.T) {
	q := newVideoQuality()
	q.startConservatively()
	q.delivery = &deliveryMeter{}
	modes := videoIndependent | videoResize | videoQuadHD
	now := time.Unix(3000, 0)
	q.settingsFrame(0, 0, modes)
	picture := func(kbps int, report string) {
		now = now.Add(1100 * time.Millisecond)
		q.delivery.updated, q.delivery.kbps = now, kbps
		size := q.spatial.tier
		frame := videoFrameInfo{resolution: uint32(size), encoderTimed: true}
		bytes := 1200
		if q.budget.peak == 0 || q.budget.size != frame.resolution {
			bytes = []int{48078, 85230, 191052}[size]
		}
		q.encoderLimit(frame, bytes, now)
		q.command(report, now)
	}
	for i := range 32 {
		picture(3400, "net/0/154/38/0/0/150")
		if i >= 6 && q.spatial.tier != 1 {
			t.Fatalf("unstable text size after %d reports: %d", i, q.spatial.tier)
		}
	}
	if !q.stableVideo(now) {
		t.Fatal("healthy WAN kept requesting a large picture every two seconds")
	}
	for range 8 {
		picture(3400, "net/0/155/280/0/0/150")
	}
	if q.spatial.tier != 1 || q.target != 1 || !q.stableVideo(now) {
		t.Fatalf("idle receiver delay caused a quality cycle: %d/%d", q.spatial.tier, q.target)
	}
	for range 18 {
		picture(15_000, "net/0/132/44/0/0/150")
	}
	if q.spatial.tier != 2 || q.target < 2 {
		t.Fatal("clean recovery stayed blurry")
	}
	q.requestKeyframe(now)
	if q.stableVideo(now) || !q.takeKeyframe(now) {
		t.Fatal("recovery keyframe delayed")
	}
	for range 6 {
		picture(2500, "net/120/380/300/24/55/370")
	}
	if q.spatial.tier >= 2 || q.target != 0 {
		t.Fatal("real losses misclassified as an idle desktop")
	}
}

func TestSuddenSlowdownDuringAutomaticResize(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	const repaired = "net/6/128/416/5/0/78"
	for _, tc := range []struct {
		name, setting, report string
		kbps, seconds, want   int
	}{
		{"16 to 2 Mbps during IDR", "", repaired, 1913, 1, 1},
		{"rising delay and buffer", "", "net/0/405/300/0/0/140", 1913, 2, 1},
		{"unrelated late repairs", "", repaired, 1913, 5, 2},
		{"clean long route", "", "net/0/152/300/0/0/200", 1913, 1, 2},
		{"unconstrained burst", "", repaired, 15000, 1, 2},
		{"pinned size", "resolution/2", repaired, 1913, 1, 2},
		{"pinned cadence", "settings/a/2", repaired, 1913, 1, 2},
		{"pinned rate", "settings/2/a", repaired, 1913, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(100, 0)
			q := newVideoQuality()
			q.settingsFrame(2, 1, modes)
			q.spatial = autoVideoTier{tier: 1}
			q.delivery = &deliveryMeter{kbps: 16000, updated: now}
			q.encoderLimit(videoFrameInfo{resolution: 1, encoderTimed: true}, 85230, now)
			for i := range 10 {
				q.command("net/0/101/30/0/0/311", now.Add(time.Duration(i-9)*time.Second))
			}
			if q.spatial.tier != 2 {
				t.Fatal("did not attempt a full-size picture")
			}
			fps := q.fpsTarget.tier
			if tc.setting != "" {
				q.command(tc.setting, now)
			}
			now = now.Add(time.Duration(tc.seconds) * time.Second)
			q.delivery.kbps, q.delivery.updated = tc.kbps, now
			q.encoderLimit(videoFrameInfo{resolution: 2, encoderTimed: true}, 191051, now)
			q.command(tc.report, now)
			if q.spatial.tier != tc.want || q.fpsTarget.tier != fps {
				t.Fatalf("got size %d FPS tier %d", q.spatial.tier, q.fpsTarget.tier)
			}
			if tc.want != 1 {
				return
			}
			for i := range 24 {
				now = now.Add(time.Second)
				q.delivery.updated, q.delivery.kbps = now, 16000
				q.encoderLimit(videoFrameInfo{resolution: uint32(q.spatial.tier), encoderTimed: true}, 85230, now)
				q.command("net/0/65/20/0/0/100", now)
				if i < 10 && q.spatial.tier != 1 {
					t.Fatal("repeated the failed probe immediately")
				}
			}
			if q.spatial.tier != 2 {
				t.Fatal("never recovered full resolution")
			}
		})
	}
}

func TestEstablishedStreamNeedsNewCapacityEvidenceToReduceDetail(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	for _, tc := range []struct {
		name, setting string
		stale         bool
		kbps, want    int
	}{
		{"sustained at 2 Mbps", "", false, 1913, 1},
		{"one slow estimate", "", true, 1913, 2},
		{"ordinary 300 ms refresh", "", false, 5100, 2},
		{"manual size", "resolution/2", false, 1913, 2},
		{"manual bitrate", "settings/2/a", false, 1913, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newVideoQuality()
			q.settingsFrame(2, 2, modes)
			now := time.Unix(100, 0)
			q.delivery = &deliveryMeter{kbps: 16000, updated: now}
			picture := videoFrameInfo{resolution: 2, encoderTimed: true}
			q.encoderLimit(picture, 191051, now)
			q.command(tc.setting, now)
			for i := range 6 {
				now = now.Add(time.Second)
				if i == 0 || !tc.stale {
					q.delivery.updated, q.delivery.kbps = now, tc.kbps
				}
				q.encoderLimit(picture, 7100, now)
				q.command("net/0/154/38/0/0/140", now)
				if i < 2 && q.spatial.tier != 2 {
					t.Fatal("one burst changed resolution")
				}
			}
			if q.spatial.tier != tc.want {
				t.Fatalf("size %d, want %d", q.spatial.tier, tc.want)
			}
			if tc.want == 1 {
				if !now.Before(q.narrow.resizeAfter) {
					t.Fatal("failed resize not held on the congested path")
				}
				q.resetPathFeedback()
				if !q.narrow.resizeAfter.IsZero() || q.resizeHold != 0 {
					t.Fatal("a previous route blocked detail recovery on a new path")
				}
			}
		})
	}
}
