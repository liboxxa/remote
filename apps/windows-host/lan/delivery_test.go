package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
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

func TestEncoderHonorsLongPathFlightCredit(t *testing.T) {
	now := time.Unix(123000, 0)
	for _, tc := range []struct {
		name                   string
		rtt, bytes, kbps, want int
		age                    time.Duration
	}{
		{"distant", 180, 67000, 8000, 2500, time.Second},
		{"cursor", 180, 2700, 8000, 6250, time.Second},
		{"short", 25, 65000, 8000, 6250, time.Second},
		{"moderate with a large frame", 43, 65000, 50000, 7500, time.Second},
		{"expired", 180, 65000, 8000, 6250, 4 * time.Second},
		{"narrow", 180, 65000, 1000, 750, time.Second},
		{"distant-floor", 500, 70000, 8000, 1500, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newVideoQuality()
			q.delivery = &deliveryMeter{kbps: tc.kbps, updated: now}
			q.modes = videoIndependent | videoFullHD
			q.lastFeedback = now.Add(-tc.age)
			q.delay.queued(tc.rtt, 50)
			limit := q.encoderLimit(videoFrameInfo{encoderTimed: true, resolution: 2}, tc.bytes, now)
			if limit != limitCode(tc.want) {
				t.Fatalf("ceiling = %d want %d", q.budget.limitKbps(), tc.want)
			}
			q.rateChoice = '2'
			if limit = q.encoderLimit(videoFrameInfo{encoderTimed: true, resolution: 2}, tc.bytes, now); limit != limitCode(tc.want) {
				t.Fatal("selecting a manual rate bypassed the measured network budget")
			}
		})
	}
}

func TestFrameFlightDoesNotSpendOldCreditTwice(t *testing.T) {
	now := time.Now()
	m := &deliveryMeter{sequence: 65530}
	for range 5 {
		m.observe(15000, now)
	}
	first := burstReport(m, now, 7, 0, 600)
	stale := burstReport(m, now, 3, 0, 600)
	second := burstReport(m, now, 2, 0, 600)
	if m.waitForReport(now, 82) != nil {
		t.Fatal("startup blocked before receiving any transport feedback")
	}
	m.feedback(first, now)
	later := burstReport(m, now, 96, 0, 600)
	wait := m.waitForReport(now, 82)
	if wait == nil {
		t.Fatal("unconfirmed video train did not wait")
	}
	m.feedback(second, now)
	select {
	case <-wait:
	default:
		t.Fatal("short valid report did not wake video")
	}
	wait = m.waitForReport(now, 82)
	before := m.seenBytes
	m.feedback(stale, now)
	if wait == nil || m.seenBytes != before || m.waitForReport(now, 82) != wait {
		t.Fatal("stale TWCC moved the acknowledged position")
	}
	p := newFramePacer(m, now, time.Second/30, 300, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if p.boundFlight(ctx) != context.Canceled {
		t.Fatal("disconnect did not cancel the flight guard")
	}
	if m.waitForReport(now.Add(500*time.Millisecond), 82) != nil {
		t.Fatal("stopped feedback held the video indefinitely")
	}
	m.feedback(later, now)
	if m.waitForReport(now, 82) != nil {
		t.Fatal("a fully received frame should unblock the writer")
	}
	burstReport(m, now, 96, 0, 600)
	wait = m.waitForReport(now, 82)
	m.reset()
	select {
	case <-wait:
	default:
		t.Fatal("changing paths did not wake the sender")
	}
	if m.waitForReport(now, 82) != nil || m.seenBytes != 0 || m.sentBytes != 0 {
		t.Fatal("carried flight state across paths")
	}
}

func TestDrainHighRateTailAfterCollapse(t *testing.T) {
	now := time.Now()
	newMeter := func() *deliveryMeter {
		m := &deliveryMeter{seenAt: now, fastReport: now, sentBytes: 40 * 1024}
		for range 5 {
			m.observe(15000, now.Add(-200*time.Millisecond))
		}
		m.observe(570, now.Add(-100*time.Millisecond))
		if m.waitForReport(now, 82) != nil || m.kbps != 15000 {
			t.Fatal("one slow train consumed the whole flight allowance")
		}
		m.observe(610, now)
		return m
	}
	m := newMeter()
	wait := m.waitForReport(now, 82)
	if wait == nil || m.flightWindow(now) != 610*32 || m.fileHeadroom(now, 1024) {
		t.Fatal("old fast allowance survived a confirmed collapse")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := newFramePacer(m, now, time.Second/30, 10, false)
	if p.boundFlight(ctx) != context.Canceled {
		t.Fatal("a small refresh failed to wait behind old data or ignored disconnect")
	}
	p.packets = 2
	if p.boundFlight(ctx) != nil {
		t.Fatal("a cursor-sized update waited on the video queue")
	}
	if m.waitForReport(now.Add(480*time.Millisecond), 82) != nil {
		t.Fatal("stale feedback stalled the sender")
	}
	m.seenAt = now.Add(1500 * time.Millisecond)
	if m.waitForReport(m.seenAt, 82) != nil || !m.fileHeadroom(m.seenAt, 1024) {
		t.Fatal("temporary drain persisted on a steady slow path")
	}
	m.reset()
	select {
	case <-wait:
	default:
		t.Fatal("route reset did not release the old frame")
	}
	if !m.drainUntil.IsZero() {
		t.Fatal("new path inherited the old drain")
	}
	m = newMeter()
	for i := range 5 {
		m.observe(9000, now.Add(time.Duration(i+1)*30*time.Millisecond))
	}
	if !m.drainUntil.IsZero() || m.waitForReport(now.Add(150*time.Millisecond), 82) != nil {
		t.Fatal("confirmed recovery remained throttled")
	}
	m = newMeter()
	m.seenBytes = 34 * 1024
	if m.waitForReport(now, 82) != nil {
		t.Fatal("video did not resume as the old tail drained")
	}
}

func TestFlightProgressWithHolesDoesNotUpgradeLink(t *testing.T) {
	now := time.Now()
	m := &deliveryMeter{sequence: 65530, kbps: 15_000, updated: now}
	fb := burstReport(m, now, 8, 0, 500)
	fb.PacketChunks = []rtcp.PacketStatusChunk{&rtcp.StatusVectorChunk{SymbolList: []uint16{1, 1, 0, 1, 1, 1, 0, 1}}}
	fb.RecvDeltas = fb.RecvDeltas[:6]
	m.feedback(fb, now)
	if m.seenBytes != 6*1064 || m.count != 0 || !m.fastReport.IsZero() {
		t.Fatal("wrong sparse credit")
	}
	seen := m.seenAt
	m.feedback(fb, now.Add(time.Millisecond))
	if m.seenAt != seen {
		t.Fatal("duplicate receipt prolonged credit")
	}
	fb = burstReport(m, now, 100, 0, 500)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pacer := newFramePacer(m, now, time.Second/30, 14, false)
	if pacer.boundFlight(ctx) != context.Canceled {
		t.Fatal("medium frames bypassed flight control")
	}
	fb.PacketChunks = []rtcp.PacketStatusChunk{&rtcp.RunLengthChunk{RunLength: 100, PacketStatusSymbol: 2}}
	fb.RecvDeltas[1].Delta = -6000
	m.feedback(fb, now.Add(time.Millisecond))
	if m.waitForReport(now.Add(time.Millisecond), 82) != nil || m.count != 0 || !m.fastReport.IsZero() {
		t.Fatal("reordered feedback blocked progress or upgraded capacity")
	}
	m.reset()
	m.feedback(fb, now)
	if m.seenBytes != 0 {
		t.Fatal("partial report crossed reset")
	}
}

func TestFlightInteractiveBudgetExpires(t *testing.T) {
	now := time.Now()
	q := newVideoQuality()
	m := &deliveryMeter{updated: now, kbps: 15000, seenAt: now, sentBytes: 59 * 1024}
	q.delivery = m
	q.modes = videoIndependent | videoFullHD
	q.lastInteraction.Store(now.UnixMilli())
	q.delay.queued(110, 7)
	q.lastFeedback = now
	frame := videoFrameInfo{resolution: 1, encoderTimed: true}
	if q.encoderLimit(frame, 45000, now) != limitCode(2500) || m.waitForReport(now, 82) == nil {
		t.Fatal("interactive path let too many bytes through")
	}
	if m.waitForReport(now.Add(1100*time.Millisecond), 82) != nil {
		t.Fatal("stale pressure")
	}
	q.detailUntil = now.Add(time.Second)
	if q.controlFlight(now) != longFlightBytes || m.waitForReport(now, 82) != nil {
		t.Fatal("zoom cannot request ordinary detail")
	}
	q.detailUntil = time.Time{}
	q.fpsChoice = '1'
	if q.controlFlight(now) != longFlightBytes {
		t.Fatal("manual fps should override user action")
	}
	q.fpsChoice = 'a'
	m.reset()
	if m.controlBytes != 0 || !m.controlUntil.IsZero() {
		t.Fatal("window crossed restart")
	}
}

func TestFlightHeadroomRequiresRecentShortDelivery(t *testing.T) {
	for _, tc := range []struct {
		rate    int
		delay   time.Duration
		size    int
		blocked bool
	}{
		{15000, 110 * time.Millisecond, 75, true},
		{15000, 15 * time.Millisecond, 75, false},
		{55000, 65 * time.Millisecond, 75, true},
		{55000, 10 * time.Millisecond, 95, false},
	} {
		m := &deliveryMeter{}
		at := time.Now()
		fb := burstReport(m, at, 2, 0, 1000)
		now := at.Add(tc.delay)
		m.feedback(fb, now)
		m.observe(tc.rate, now)
		m.observe(tc.rate, now)
		burstReport(m, now, tc.size, 0, 1000)
		if (m.waitForReport(now, 82) != nil) != tc.blocked {
			t.Errorf("unexpected credit on %d kbps, delay %s", tc.rate, tc.delay)
		}
	}
}

func TestOneShortRefreshCannotFundALargePicture(t *testing.T) {
	now := time.Now()
	m := &deliveryMeter{sequence: 301, kbps: 55000, updated: now, cleanUntil: now.Add(time.Second),
		seenAt: now, sentBytes: 81 * 1024, refresh: refreshCredit{window: 128 * 1024, at: now}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		packets int
		want    error
	}{
		{82, nil}, {96, nil}, {97, context.Canceled}, {146, context.Canceled}, {320, context.Canceled},
	} {
		pacer := newFramePacer(m, now, time.Second/30, tc.packets, false)
		if got := pacer.boundFlight(ctx); got != tc.want {
			t.Fatalf("%d packets: got %v, want %v", tc.packets, got, tc.want)
		}
	}
	m.fastReport = now
	pacer := newFramePacer(m, now, time.Second/60, 320, false)
	if pacer.boundFlight(ctx) != nil {
		t.Fatal("short local delivery lost its normal headroom")
	}
}

func TestConfirmedMidrangeDeliveryClearsResizeWithoutInflatingEncoder(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD | videoHighRefresh
	for _, scenario := range []string{"clean", "no-decode", "late", "slow", "stale", "gap", "holes", "queued", "file",
		"relay-stream", "reset", "all-lost", "bad-delta", "reordered", "slowing", "busy-decoder", "busy-path"} {
		t.Run(scenario, func(t *testing.T) {
			m := &deliveryMeter{sequence: 65521}
			q := newVideoQuality()
			q.delivery = m
			q.settingsFrame(2, 2, modes)
			at := time.Unix(400, 0)
			q.command("profile/3/4/2", at)
			switch scenario {
			case "no-decode":
			case "relay-stream":
				q.command("net/0/43/12/0/0/90/s", at)
			default:
				q.command("net/0/43/12/0/0/90", at)
			}
			at = at.Add(qualityCadence)
			for i := range 3 {
				if i == 2 && scenario == "gap" {
					m.record(7, 1050, at)
				}
				delta := int64(250)
				if i == 2 && scenario == "queued" || scenario == "slow" {
					delta = 1250
				}
				fb := burstReport(m, at, 36, 200*time.Microsecond, delta)
				at = at.Add(60 * time.Millisecond)
				if i == 2 && scenario == "late" {
					at = at.Add(45 * time.Millisecond)
				}
				m.feedback(fb, at)
				q.controlFlight(at)
				if i < 2 && m.pictureWindow(at, 82) != longFlightBytes {
					t.Fatal("too few complete reports")
				}
			}
			switch scenario {
			case "stale":
				at = at.Add(350 * time.Millisecond)
			case "all-lost", "bad-delta", "reordered", "slowing":
				fb := burstReport(m, at, 28, 200*time.Microsecond, 250)
				switch scenario {
				case "all-lost":
					fb.RecvDeltas = nil
				case "bad-delta":
					fb.RecvDeltas[0] = nil
				case "reordered":
					fb.RecvDeltas[3].Delta = -250
				case "slowing":
					for i := range fb.RecvDeltas {
						fb.RecvDeltas[i].Delta = 500
					}
				}
				at = at.Add(52 * time.Millisecond)
				m.feedback(fb, at)
			case "busy-decoder":
				q.command("net/0/41/15/0/0/802", at)
			case "busy-path":
				q.command("net/0/41/15/2/0/120", at)
			case "holes":
				fb := burstReport(m, at, 30, 200*time.Microsecond, 250)
				fb.PacketChunks = []rtcp.PacketStatusChunk{&rtcp.RunLengthChunk{RunLength: 30}}
				fb.RecvDeltas = fb.RecvDeltas[:25]
				at = at.Add(55 * time.Millisecond)
				m.feedback(fb, at)
			case "file":
				m.noteFileTraffic(at, 1024, 1024)
			case "reset":
				q.resetPathFeedback()
			}
			window := m.pictureWindow(at, 82)
			if scenario != "clean" {
				if window > longFlightBytes {
					t.Fatalf("gave extra credit after %s: %d", scenario, window)
				}
				return
			}
			if window < 108*1024 || window > 144*1024 {
				t.Fatalf("no bounded room for a confirmed 96 KB desktop refresh: %d", window)
			}
			if q.controlFlight(at) != longFlightBytes {
				t.Fatal("transient credit increased the sustained encoder budget")
			}
		})
	}
}

func TestShortWANRefreshAfterAlternatingBatches(t *testing.T) {
	for _, scenario := range []string{"first", "middle", "last", "small", "one-burst", "one-middle", "one-last",
		"local-tcp", "remote-tcp", "file-start", "old-estimate", "incomplete", "queue"} {
		t.Run(scenario, func(t *testing.T) {
			at := time.Unix(1000, 0)
			m := &deliveryMeter{sequence: 65513}
			// A quiet scene can still have a fresh, high train estimate.
			m.observe(53000, at.Add(-100*time.Millisecond))
			m.observe(53000, at.Add(-50*time.Millisecond))
			m.decodedCleanly(at, true)
			counts := []int{24, 24, 2}
			switch scenario {
			case "first":
				counts = []int{1, 38, 15}
			case "middle":
				counts = []int{32, 2, 22}
			case "one-burst":
				counts = []int{80, 1, 2}
			case "one-middle":
				counts = []int{1, 80, 2}
			case "one-last":
				counts = []int{1, 2, 80}
			case "small":
				counts = []int{13, 12, 13}
			}
			for i, count := range counts {
				fb := burstReport(m, at, count, 150*time.Microsecond, 250)
				for j := 1; j < count; j += 2 {
					fb.RecvDeltas[j].Delta = 0
				}
				at = at.Add(63 * time.Millisecond)
				if i == 2 {
					// One sparse report often arrives just behind the
					// receiver's 60 ms batching timer.
					at = at.Add(20 * time.Millisecond)
					if scenario == "queue" {
						fb.RecvDeltas[1].Delta = 15000
					}
					if scenario == "incomplete" {
						fb.PacketStatusCount++
					}
				}
				m.feedback(fb, at)
			}
			switch scenario {
			case "local-tcp":
				m.observeRelay(webrtc.ICECandidateStats{CandidateType: webrtc.ICECandidateTypeRelay, RelayProtocol: "tcp"}, at)
			case "remote-tcp":
				m.remoteRelay(true, at)
			case "old-estimate":
				m.updated = at.Add(-time.Second)
			case "file-start":
				m.sentBytes = m.seenBytes + 56*1024
				if m.fileHeadroom(at, 2048) {
					t.Fatal("a new file consumed headroom intended for video")
				}
				return
			}
			got := m.pictureWindow(at, 82)
			if scenario == "first" || scenario == "middle" || scenario == "last" {
				if got < 120*1024 || got > 144*1024 {
					t.Fatalf("alternating reports stalled a 96 KB refresh plus 24 KB in flight: %d, kbps=%d", got, m.kbps)
				}
			} else if got != longFlightBytes {
				t.Fatalf("unexpected refresh allowance: %d", got)
			}
		})
	}
}

func TestFlightFollowsCompleteBatchesOnly(t *testing.T) {
	for _, kind := range []string{"short", "rounded", "reordered", "holes", "queue", "gap", "slow", "long", "reset", "expired"} {
		t.Run(kind, func(t *testing.T) {
			m := &deliveryMeter{sequence: 65400}
			now := time.Unix(1230, 0)
			for range 5 {
				m.observe(120000, now)
			}
			makeBatch := func() *rtcp.TransportLayerCC {
				fb := burstReport(m, now.Add(-90*time.Millisecond), 240, 350*time.Microsecond, 250)
				fb.PacketChunks = []rtcp.PacketStatusChunk{&rtcp.RunLengthChunk{RunLength: 240, PacketStatusSymbol: 2}}
				now = now.Add(100 * time.Millisecond)
				return fb
			}
			first := makeBatch()
			m.feedback(first, now.Add(-100*time.Millisecond))
			if m.flightWindow(now) != 144*1024 {
				t.Fatal("a single large frame earned credit")
			}
			second := makeBatch()
			at := now.Add(-100 * time.Millisecond)
			before := m.count
			switch kind {
			case "rounded":
				for i := 4; i <= 28; i += 2 {
					second.RecvDeltas[i].Delta = -250
				}
			case "reordered":
				second.RecvDeltas[3].Delta, second.RecvDeltas[4].Delta = -250, -250
			case "holes":
				second.RecvDeltas = second.RecvDeltas[1:]
			case "queue":
				second.RecvDeltas[4].Delta = 42000
			case "gap":
				m.batch.next++
			case "slow":
				for range 5 {
					m.observe(15000, at)
				}
			case "long":
				at = at.Add(48 * time.Millisecond)
			}
			m.feedback(second, at)
			if (kind == "rounded" || kind == "reordered" || kind == "holes") && (m.count != before || !m.tail.prev.at.IsZero()) {
				t.Fatal("unreliable timing updated capacity")
			}
			switch kind {
			case "reset":
				m.reset()
				if m.batch != (receiptBatch{}) {
					t.Fatal("batch crossed a route change")
				}
			case "expired":
				at = at.Add(210 * time.Millisecond)
			}
			want := kind == "short" || kind == "rounded"
			if got := m.flightWindow(at); (got >= 300*1024) != want {
				t.Fatalf("unexpected flight window %d", got)
			}
		})
	}
}

func TestFlightAtHighRefreshRemainsBounded(t *testing.T) {
	now := time.Unix(1250, 0)
	m := &deliveryMeter{sequence: 65200}
	for range 5 {
		m.observe(120000, now)
	}
	for range 2 {
		// 15 pictures of 39 packets at 144 Hz, with a 100 ms report.
		fb := burstReport(m, now, 585, 0, 0)
		fb.PacketChunks = []rtcp.PacketStatusChunk{&rtcp.RunLengthChunk{RunLength: 585, PacketStatusSymbol: 1}}
		for i := range 585 {
			p := &m.sent[int(fb.BaseSequenceNumber+uint16(i))%len(m.sent)]
			p.at = now.Add(time.Duration(i/39*7) * time.Millisecond)
			p.stamp = uint32(i / 39)
			if i%39 == 0 {
				fb.RecvDeltas[i].Delta = 7000
			}
		}
		now = now.Add(100 * time.Millisecond)
		m.feedback(fb, now)
	}
	if m.flightWindow(now) != 832*1024 || m.seenBytes != m.sentBytes {
		t.Fatal("high-refresh feedback was discarded or uncapped")
	}
	before := m.seenBytes
	oversized := burstReport(m, now, maxFeedbackPackets+1, 0, 0)
	oversized.PacketChunks = []rtcp.PacketStatusChunk{&rtcp.RunLengthChunk{RunLength: maxFeedbackPackets + 1, PacketStatusSymbol: 1}}
	m.feedback(oversized, now)
	if before != m.seenBytes || m.waitForReport(now, 82) == nil {
		t.Fatal("oversized receipt credited a new burst")
	}
}

func TestShortTransportFeedbackAfterCliff(t *testing.T) {
	for _, kind := range []string{"consecutive", "missing", "clock", "reordered", "loss", "image", "reset"} {
		t.Run(kind, func(t *testing.T) {
			now := time.Unix(120, 0)
			m := &deliveryMeter{sequence: 65534}
			for range 5 {
				m.observe(15000, now)
			}
			for i := range 4 {
				// Only three packets fit in a 50 ms TWCC report. Cross both
				// the 24-bit arrival reference and 16-bit transport index wrap.
				fb := burstReport(m, now.Add(time.Duration(i/2)*80*time.Millisecond), 3, 0, 16000)
				us := int64(60000 + i*48000)
				fb.ReferenceTime = uint32(0xffffff+us/64000) & 0xffffff
				fb.RecvDeltas[0].Delta = us % 64000
				fb.FbPktCount = byte(i + 255)
				if i%2 == 1 {
					switch kind {
					case "missing":
						fb.FbPktCount++
					case "clock":
						fb.ReferenceTime += 3
					case "reordered":
						fb.ReferenceTime = (fb.ReferenceTime - 1) & 0xffffff
					case "loss":
						fb.PacketStatusCount++
					case "image":
						m.sent[int(fb.BaseSequenceNumber)%len(m.sent)].stamp++
					case "reset":
						m.reset()
					}
				}
				m.feedback(fb, now.Add(time.Duration(i+1)*50*time.Millisecond))
				if i < 3 && m.estimate(now.Add(time.Second)) == 500 {
					t.Fatal("committed a resize on a single small report or train")
				}
			}
			if kind == "consecutive" {
				if m.estimate(now.Add(time.Second)) != 500 || m.count != 2 {
					t.Fatal("split feedback did not protect the remaining picture", m.kbps, m.count)
				}
			} else if m.count != 5 && kind != "reset" || kind == "reset" && m.count != 0 {
				t.Fatal("joined unrelated or missing packets", m.count)
			}
		})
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
		{40, 2000, 204 * time.Millisecond}, {800, 250, 1200 * time.Millisecond},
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

func TestProvisionalPacingDoesNotLowerPictureSettings(t *testing.T) {
	now := time.Unix(200, 0)
	m := &deliveryMeter{}
	for range 5 {
		m.observe(15000, now)
	}
	m.observe(550, now)
	if m.pacingRate(now) != 550 || m.estimate(now) != 15000 {
		t.Fatal("a likely bandwidth drop should protect the next train without committing a resize")
	}
	if m.pacingRate(now.Add(time.Second)) != 15000 {
		t.Fatal("an unconfirmed transport hint persisted")
	}
	m.observe(15000, now.Add(200*time.Millisecond))
	if m.pacingRate(now.Add(200*time.Millisecond)) != 15000 {
		t.Fatal("normal delivery did not clear a provisional slowdown")
	}
	m.reset()
	if m.pacingRate(now) != 0 {
		t.Fatal("pacing hint survived the route change")
	}
}

func TestLargeRefreshRechecksDeliveryBetweenTrains(t *testing.T) {
	now := time.Unix(200, 0)
	m := &deliveryMeter{}
	for range 5 {
		m.observe(15000, now.Add(-time.Second))
	}
	p := newFramePacer(m, now, time.Second/30, 164, false)
	if p.batch != 6 || p.wait(6, now) < 35*time.Millisecond {
		t.Fatalf("stale capacity dumped the frame: %+v", p)
	}
	// Feedback for an earlier picture cannot release this one.
	m.feedback(burstReport(m, now.Add(-100*time.Millisecond), 8, 0, 500), now.Add(20*time.Millisecond))
	if wait := p.wait(12, now.Add(50*time.Millisecond)); wait < 20*time.Millisecond {
		t.Fatalf("late report bypassed warmup: %v", wait)
	}
	m.feedback(burstReport(m, now, 6, 0, 15500), now.Add(185*time.Millisecond))
	if wait := p.wait(30, now.Add(190*time.Millisecond)); wait < 85*time.Millisecond {
		t.Fatalf("still paced at the old rate: %v", wait)
	}
	if p.deadline.Sub(now) > 3600*time.Millisecond {
		t.Fatal("unbounded frame blocking")
	}
	// A fast link must not pay for the full trial on every picture.
	m.feedback(burstReport(m, now.Add(210*time.Millisecond), 8, 0, 500), now.Add(300*time.Millisecond))
	fast := newFramePacer(m, now.Add(311*time.Millisecond), time.Second/30, 164, false)
	if fast.batch != 12 || fast.wait(12, now.Add(311*time.Millisecond)) > 10*time.Millisecond {
		t.Fatal("fresh delivery throttled")
	}
	for _, tc := range []struct{ rate, packets int }{{15000, 5}, {55000, 164}, {0, 164}} {
		m := &deliveryMeter{kbps: tc.rate, updated: now.Add(-time.Second)}
		p := newFramePacer(m, now, time.Second/30, tc.packets, false)
		if p.probing || p.wait(6, now) > 10*time.Millisecond {
			t.Fatal("guarded small or unmeasured picture", tc)
		}
	}
}

func TestInterruptedRefreshRequiresIndependentPicture(t *testing.T) {
	now := time.Unix(100, 0)
	m := &deliveryMeter{kbps: 530, updated: now}
	v, err := newVideoTrack()
	if err != nil {
		t.Fatal(err)
	}
	q := newVideoQuality()
	q.delivery = m
	v.delivery, v.quality = m, q
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoUltraHD|videoCompact)
	frame := videoFrameInfo{width: 3840, height: 2160, resolution: 2, encoderTimed: true}
	q.command("resolution/2", now)
	if v.retireLargeFrame(frame, 240, now) {
		t.Fatal("overrode an explicit resolution")
	}
	q.command("resolution/a", now)
	if v.retireLargeFrame(frame, 8, now) || v.retireLargeFrame(frame, 240, now.Add(2*time.Second)) {
		t.Fatal("replaced a small frame or used a stale measurement")
	}
	if !v.retireLargeFrame(frame, 240, now) || !q.takeKeyframe(now) || !q.compact || v.omitted != 240 {
		t.Fatal("did not preempt a multi-second 4K picture")
	}
	inter := []*rtp.Packet{{Payload: []byte{0x41, 2, 3}}}
	if v.acceptRefresh(inter, frame, now) || v.omitted != 241 {
		t.Fatal("sent a dependent picture after preemption")
	}
	oldIDR := []*rtp.Packet{{Payload: []byte{0x7c, 0x85}}}
	if v.acceptRefresh(oldIDR, frame, now.Add(100*time.Millisecond)) {
		t.Fatal("accepted a queued, stale IDR before the encoder changed size")
	}
	frame.width, frame.height, frame.resolution = 960, 540, 3
	if !v.acceptRefresh(oldIDR, frame, now.Add(150*time.Millisecond)) || !v.acceptRefresh(inter, frame, now) {
		t.Fatal("did not resume at the fragmented IDR")
	}
	if v.retireLargeFrame(frame, 400, now) {
		t.Fatal("the emergency tier must be delivered")
	}
	v.awaitingIDR = true
	v.retiredAt = time.Now().Add(-3 * time.Second)
	if _, err := v.write(media.Sample{Data: []byte{0, 0, 1, 0x41, 9}, Duration: time.Second / 30, Metadata: frame}); err != errCaptureUnavailable {
		t.Fatal("missing IDR did not trigger capture recovery", err)
	}
	if !v.awaitingIDR || !v.acceptRefresh(oldIDR, frame, time.Now()) {
		t.Fatal("capture recovery skipped the independence check")
	}
}

func observeRecoveryTrain(q *videoQuality, kbps int, now time.Time) {
	for i := range 5 {
		q.delivery.observe(kbps, now.Add(time.Duration(i-4)*10*time.Millisecond))
	}
	q.encoderLimit(videoFrameInfo{resolution: uint32(q.spatial.tier), encoderTimed: true}, 5000, now)
}

func TestRecoveryOfTextDetailAfterSteppedRise(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		delay                     time.Duration
		reset, manual, full, hold bool
	}{
		{name: "two-steps", delay: 4 * time.Second, hold: true},
		{name: "stale", delay: 7 * time.Second},
		{name: "new-route", delay: 3 * time.Second, reset: true},
		{name: "manual", delay: 3 * time.Second, manual: true},
		{name: "ready", delay: 3 * time.Second, full: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newVideoQuality()
			q.delivery = &deliveryMeter{}
			q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD|videoHighRefresh)
			q.spatial = autoVideoTier{tier: 1}
			now := time.Unix(300, 0)
			observeRecoveryTrain(q, 550, now)
			if tc.reset {
				q.resetPathFeedback()
			}
			observeRecoveryTrain(q, 4800, now.Add(time.Second))
			now = now.Add(tc.delay)
			observeRecoveryTrain(q, 15000, now)
			if tc.manual {
				q.rateChoice = '2'
			}
			if tc.full {
				q.spatial.tier = qualityHigh
			}
			// One clean report short of a cadence upgrade. Long feedback
			// gaps intentionally clear the good-window counter.
			q.lastFeedback = now.Add(-time.Second)
			q.fpsTarget = autoVideoTier{tier: qualityHigh, good: 7}
			q.command("net/0/120/24/0/0/120", now)
			if (q.fpsTarget.tier == qualityHigh) != tc.hold {
				t.Fatalf("automatic cadence after stepped recovery: got %d, hold=%v", q.fpsTarget.tier, tc.hold)
			}
			if tc.hold {
				if q.budget.recoveredAt != now {
					t.Fatal("failed to recognize a recent narrow link")
				}
				q.lastFeedback = now.Add(16 * time.Second)
				q.fpsTarget.good = 7
				q.command("net/0/120/24/0/0/120", now.Add(17*time.Second))
				if q.fpsTarget.tier != quality60 {
					t.Fatal("recovery preference did not expire")
				}
			}
		})
	}
}

func TestRecoveryOfTextDetailNeedsCapacityAndHealthyDecodes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kbps     int
		feedback string
		want     int
	}{
		{"recovered", 15000, "net/0/120/24/0/0/120", 2},
		{"still-narrow", 550, "net/0/120/24/0/0/120", 0},
		{"pressure", 15000, "net/85/320/200/3/0/120", 0},
		{"decoder", 15000, "net/0/120/24/0/0/950", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := newVideoQuality()
			q.delivery = &deliveryMeter{}
			q.settingsFrame(2, 2, videoIndependent|videoResize|videoQuadHD)
			q.spatial = autoVideoTier{}
			now := time.Unix(300, 0)
			observeRecoveryTrain(q, 550, now.Add(-time.Second))
			observeRecoveryTrain(q, tc.kbps, now.Add(-100*time.Millisecond))
			for i := range 7 {
				q.delivery.observe(tc.kbps, now)
				q.encoderLimit(videoFrameInfo{resolution: uint32(q.spatial.tier), encoderTimed: true}, 68000, now)
				q.command(tc.feedback, now)
				if i < 2 && q.spatial.tier != 0 {
					t.Fatal("a single fast observation triggered a resize")
				}
				now = now.Add(time.Second)
			}
			if q.spatial.tier != tc.want {
				t.Fatalf("got text tier %d, want %d", q.spatial.tier, tc.want)
			}
		})
	}
}

func TestNarrowPacingKeepsSpaceForControl(t *testing.T) {
	// 48 kB was the measured size of an actual half-size text refresh.
	// At 550 kbps the old 320 ms cap deposited another 380 ms in the
	// router before audio, repairs and the following motion frame.
	for _, tc := range []struct{ packets, kbps, minimumMS int }{
		{42, 520, 700}, {73, 950, 675}, {164, 1800, 800},
	} {
		batch, duration := framePacing(time.Second/15, tc.packets, tc.kbps)
		if batch < 4 || batch > 6 || duration.Milliseconds() < int64(tc.minimumMS) || duration > 1200*time.Millisecond {
			t.Fatalf("%d packets at %d kbps drain in batches of %d over %v", tc.packets, tc.kbps, batch, duration)
		}
	}
}

func TestPacedDesktopCanDetectRecovery(t *testing.T) {
	now := time.Unix(1600, 0)
	m := &deliveryMeter{}
	for range 5 {
		m.observe(550, now)
	}
	// When fast Wi-Fi returns, a 4-packet train at 16 Mbps lasts
	// 1.5 ms. This is below the meter's timestamp-confidence floor.
	for range 5 {
		batch, _ := framePacing(time.Second/15, 42, m.estimate(now))
		now = now.Add(time.Second)
		m.feedback(burstReport(m, now, batch, 0, 500), now.Add(100*time.Millisecond))
	}
	if got := m.estimate(now.Add(time.Second)); got != 16_000 {
		t.Fatalf("recovered connection stuck at %d kbps", got)
	}
}

func TestCompactH264KeepsSliceAndPacketCount(t *testing.T) {
	const mtu = 1172
	for _, start := range [][]byte{{0, 0, 0, 1}, {0, 0, 1}} {
		for _, size := range []int{3600, 3601, 3784, 4011, 4680} {
			body := bytes.Repeat([]byte{0x55}, size)
			data := append(append(bytes.Clone(start), 0x41), body...)
			plain, compact := videoPayload{}, videoPayload{compact: true}
			normal, parts := plain.Payload(mtu, data), compact.Payload(mtu, data)
			if len(parts) != 4 || len(normal) != len(parts) || len(normal[0]) != mtu {
				t.Fatalf("packet count or MTU changed outside the compact tier at %d", size)
			}
			var joined []byte
			for i, part := range parts {
				if len(part) < minTrainPayload || len(part) > mtu || part[0] != 0x5c ||
					part[1]&31 != 1 || (part[1]&0x80 != 0) != (i == 0) || (part[1]&0x40 != 0) != (i == 3) {
					t.Fatalf("invalid FU-A %d of %d bytes", i, len(part))
				}
				joined = append(joined, part[2:]...)
			}
			if !bytes.Equal(joined, body) {
				t.Fatal("slice changed in transit")
			}
		}
	}
	body := bytes.Repeat([]byte{0x55}, 3900)
	for _, data := range [][]byte{
		nil, body, append([]byte{0, 0, 1, 0x65}, body...),
		append([]byte{0, 0, 1, 0x41, 3, 0, 0, 1, 0x41}, body...),
		append([]byte{0, 0, 1, 0x41}, body[:3599]...),
		append([]byte{0, 0, 1, 0x41}, bytes.Repeat([]byte{0x55}, 4681)...),
	} {
		if compactH264MTU(mtu, data) != mtu {
			t.Fatal("adjusted an ineligible picture")
		}
	}
}

func TestCompactSpacingUntilRecoveryConfirmed(t *testing.T) {
	now := time.Unix(1700, 0)
	for _, tc := range []struct {
		kbps, packets, age int
		compact, paced     bool
	}{
		{520, 4, 351, true, true}, {250, 5, 400, true, true}, {7300, 4, 600, true, true},
		{520, 4, 351, false, false}, {520, 3, 351, true, false}, {520, 4, 350, true, false},
		{0, 4, 400, true, false}, {520, 4, 20001, true, false},
	} {
		m := &deliveryMeter{kbps: tc.kbps, updated: now.Add(-time.Duration(tc.age) * time.Millisecond)}
		p := newFramePacer(m, now, time.Second/30, tc.packets, tc.compact)
		sent := now
		for i := range tc.packets {
			wait := p.wait(i, sent)
			if tc.paced && (i == 1 || i == 2) {
				if wait != 1700*time.Microsecond {
					t.Fatal("incorrect spacing", tc, i, wait)
				}
			} else if wait != 0 {
				t.Fatal("unnecessary delay", tc, i, wait)
			}
			sent = sent.Add(wait)
		}
	}
}

func TestPacedSmallPicturesRetainTimingEvidence(t *testing.T) {
	for _, recovered := range []bool{false, true} {
		now := time.Unix(1700, 0)
		m := &deliveryMeter{}
		for range 5 {
			m.observe(950, now)
		}
		for range 4 {
			now = now.Add(600 * time.Millisecond)
			p := newFramePacer(m, now, time.Second/60, 9, false)
			if p.batch != 6 || !p.recheckSlow {
				t.Fatal("no fresh estimate and no opportunity to re-measure")
			}
			fb := &rtcp.TransportLayerCC{BaseSequenceNumber: m.sequence, PacketStatusCount: 6}
			sent := now
			for i := range 6 {
				wait := p.wait(i, sent)
				if i%2 != 0 && wait != 0 || wait > 2*time.Millisecond {
					t.Fatal("delayed a whole batch", i, wait)
				}
				sent = sent.Add(wait)
				m.record(9, 1000, sent)
				delta := int64(8500)
				if recovered {
					// Two datagrams delivered with the same receive timestamp.
					delta = wait.Round(250 * time.Microsecond).Microseconds()
				}
				fb.RecvDeltas = append(fb.RecvDeltas, &rtcp.RecvDelta{Delta: delta})
			}
			if sent.Sub(now) != 3400*time.Microsecond || sent.Add(p.wait(6, sent)) != now.Add(p.window*6/9) {
				t.Fatal("spacing changed the pacing deadline for the next batch")
			}
			m.feedback(fb, now.Add(120*time.Millisecond))
		}
		if got := m.estimate(now.Add(200 * time.Millisecond)); recovered && got < 10000 || !recovered && got > 950 {
			t.Fatalf("link recovered=%v, estimate=%d kbps", recovered, got)
		}
	}
}

func TestSmallPictureSpacingIsBounded(t *testing.T) {
	now := time.Unix(1700, 0)
	for _, tc := range []struct{ rate, packets, age int }{
		{0, 9, 500}, {499, 9, 500}, {950, 5, 500}, {950, 33, 500}, {950, 9, 350},
		{950, 9, 20001}, {3000, 9, 500}, {50000, 9, 500},
	} {
		m := &deliveryMeter{kbps: tc.rate, updated: now.Add(-time.Duration(tc.age) * time.Millisecond)}
		p := newFramePacer(m, now, time.Second/60, tc.packets, false)
		if p.recheckSlow || p.wait(2, now) != 0 || p.wait(4, now) > 0 && tc.rate >= 500 {
			t.Fatalf("unexpected measurement %v", tc)
		}
	}
}

func TestRepairBudgetUsesCurrentPath(t *testing.T) {
	m := &deliveryMeter{}
	b := repairBudget{m}
	for _, tc := range []struct{ kbps, want int }{
		{250, 96_000}, {650, 130_000}, {1800, 360_000}, {55_000, 120_000_000},
	} {
		m.kbps, m.updated = tc.kbps, time.Now()
		if got := b.GetTargetBitrate(); got != tc.want {
			t.Fatalf("repair budget at %d kbps = %d bps", tc.kbps, got)
		}
	}
	m.reset()
	if b.GetTargetBitrate() != 120_000_000 {
		t.Fatal("repair budget crossed an ICE restart")
	}
}

func TestAutomaticCompactPictureOnConstrainedPath(t *testing.T) {
	now := time.Unix(100, 0)
	q := newVideoQuality()
	q.delivery = &deliveryMeter{kbps: 530, updated: now}
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoUltraHD|videoCompact)
	frame := videoFrameInfo{resolution: 2, width: 3840, height: 2160, encoderTimed: true}
	q.encoderLimit(frame, 380000, now)
	if _, tier := q.resolutionFrame(frame, frameDuration); tier != 3 {
		t.Fatal("4K refresh would fill the uplink")
	}
	frame = videoFrameInfo{resolution: 3, width: 960, height: 540, encoderTimed: true}
	now = now.Add(2 * time.Second)
	q.encoderLimit(frame, 22000, now)
	if status, tier := q.resolutionFrame(frame, frameDuration); tier != 3 || status != "quality/resolution/a/0/960/540" {
		t.Fatalf("unexpected compact status %q tier %d", status, tier)
	}
	q.delivery.kbps, q.delivery.updated = 850, now
	q.encoderLimit(frame, 500, now)
	if _, tier := q.resolutionFrame(frame, frameDuration); tier != 3 {
		t.Fatal("oscillating link should not cause a second resize")
	}
	q.command("resolution/0", now)
	if _, tier := q.resolutionFrame(frame, frameDuration); tier != 0 {
		t.Fatal("manual half-size was replaced by the automatic rescue size")
	}
	q.command("resolution/a", now)
	now = now.Add(6 * time.Second)
	q.delivery.kbps, q.delivery.updated = 15000, now
	q.encoderLimit(frame, 900, now)
	if _, tier := q.resolutionFrame(frame, frameDuration); tier != 0 {
		t.Fatal("should first restore half size on fresh evidence")
	}
}

func TestCompactFullHDNeedsSevereGuard(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD | videoCompact
	for _, manual := range []bool{false, true} {
		now := time.Unix(500, 0)
		q := newVideoQuality()
		q.settingsFrame(2, 2, modes)
		if manual {
			q.command("settings/2/2", now)
			q.command("resolution/2", now)
		}
		q.delivery = &deliveryMeter{}
		v := videoTrack{delivery: q.delivery, quality: q}
		frame := videoFrameInfo{resolution: 2, width: 1920, height: 1080, encoderTimed: true}
		check := func(rate, want int) {
			t.Helper()
			now = now.Add(550 * time.Millisecond)
			q.delivery.kbps, q.delivery.updated = rate, now
			if v.retireLargeFrame(frame, 120, now) {
				t.Fatal("unexpected mid-frame retirement of Full HD")
			}
			q.encoderLimit(frame, 6000, now)
			_, tier := q.resolutionFrame(frame, frameDuration)
			if tier != want || q.compact || manual != (q.resolution == '2') {
				t.Fatalf("manual=%v at %d kbps got %d want %d", manual, rate, tier, want)
			}
		}
		check(550, 2) // No load or pressure at startup.
		check(15000, 2)
		check(1000, 0)
		check(701, 0)
		check(700, 3)
		check(960, 3)
		check(940, 3)
		check(960, 3)
		check(960, 0)
		check(3000, 0)
		check(3000, 2)
	}
}

func TestCustomLimitSurvivesRestartAndStillYieldsToCongestion(t *testing.T) {
	q := newVideoQuality()
	now := time.Unix(400, 0)
	q.delivery = &deliveryMeter{kbps: 30000, updated: now}
	modes := videoIndependent | videoResize | videoQuadHD | videoQuadHD120
	q.settingsFrame(2, 2, modes)
	q.command("limit/17500", now)
	if got := q.limitStatus(); got != "quality/limit/0/48000" {
		t.Fatalf("accepted a value that cannot be represented by the pipe: %q", got)
	}
	q.command("limit/17000", now)
	for _, v := range []string{"-1", "+1", "01000", "125", "17001", "49000", "500000", "1/2", ""} {
		q.command("limit/"+v, now)
	}
	frame := videoFrameInfo{}
	if q.limitStatus() != "quality/limit/17000/48000" || q.encoderLimit(frame, 100, now) != 65 {
		t.Fatal("invalid control changed a valid manual cap")
	}
	q.delivery.kbps = 3400
	if q.encoderLimit(frame, 100, now) != 10 {
		t.Fatal("the manual cap raised the automatic network budget")
	}
	q.resetPathFeedback()
	q.startConservatively()
	q.command("settings/3/4", now)
	if q.encoderLimit(frame, 100, now) != 65 {
		t.Fatal("lost the cap on a fresh path or pinned rate")
	}
	q.command("limit/750", now)
	if q.encoderLimit(frame, 100, now) != 3 {
		t.Fatal("fractional Mbps on a slow link")
	}
	q.command("limit/0", now)
	if q.encoderLimit(frame, 100, now) != 0 {
		t.Fatal("cap did not reset")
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
	if q.encoderLimit(f, 30, now) != 10 || q.rateChoice != '2' {
		t.Fatal("manual detail must keep its selection and respect the delivery estimate")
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

func TestPinnedDetailUnderBandwidthCliff(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD | videoHighRefresh
	now := time.Unix(400, 0)
	q := newVideoQuality()
	q.settingsFrame(0, 0, modes)
	q.command("settings/3/3", now)
	q.command("resolution/2", now)
	q.command("limit/16000", now)
	q.delivery = &deliveryMeter{}
	frame := videoFrameInfo{resolution: 2, width: 1920, height: 1080, encoderTimed: true}
	observe := func(rate int, fresh bool, wantFPS, wantSize int, guard string) {
		t.Helper()
		now = now.Add(500 * time.Millisecond)
		if fresh {
			q.delivery.kbps, q.delivery.updated = rate, now
		}
		code := q.encoderLimit(frame, 45000, now)
		report, rateTier, fps, _, _ := q.settingsFrame(3, 3, modes)
		_, size := q.resolutionFrame(frame, frameDuration)
		if !strings.HasPrefix(report, "quality/settings/3/3/") || rateTier != 3 || q.resolution != '2' ||
			q.limitKbps != 16000 || size != wantSize || fps != wantFPS || q.guardStatus() != guard {
			t.Fatalf("report=%s rate=%d fps=%d size=%d guard=%s", report, rateTier, fps, size, q.guardStatus())
		}
		if rate == 950 && code != limitCode(750) {
			t.Fatalf("950 kbps estimate escaped to ceiling code %d", code)
		}
	}
	observe(50000, true, 3, 2, "quality/guard/0/0/0")
	observe(950, true, 4, 0, "quality/guard/0/750/1")
	observe(1350, true, 4, 0, "quality/guard/0/750/1")
	observe(50000, true, 4, 0, "quality/guard/0/750/1")
	observe(50000, false, 4, 0, "quality/guard/0/750/1")
	observe(50000, true, 3, 2, "quality/guard/0/0/0")
	observe(950, true, 4, 0, "quality/guard/0/750/1")
	q.resetPathFeedback()
	observe(0, false, 3, 2, "quality/guard/0/0/0")
}

func TestAutomaticDetailUnderBandwidthCliff(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD | videoHighRefresh
	now := time.Unix(400, 0)
	q := newVideoQuality()
	q.settingsFrame(2, 2, modes)
	q.delivery = &deliveryMeter{}
	q.fpsTarget.tier = quality120
	frame := videoFrameInfo{resolution: 2, width: 1920, height: 1080, encoderTimed: true}
	check := func(rate, size, fps int) {
		t.Helper()
		now = now.Add(600 * time.Millisecond)
		q.delivery.kbps, q.delivery.updated = rate, now
		q.encoderLimit(frame, 9000, now)
		_, _, requested, _, _ := q.settingsFrame(3, 3, modes)
		_, target := q.resolutionFrame(frame, frameDuration)
		if target != size || requested != fps || q.spatial.tier != qualityHigh || q.fpsTarget.tier != quality120 {
			t.Fatalf("at %d kbps size=%d fps=%d spatial=%d cadence=%d", rate, target, requested, q.spatial.tier, q.fpsTarget.tier)
		}
	}
	check(950, 2, quality120) // a small first sample alone does not prove overload
	check(50000, 2, quality120)
	check(950, 0, quality60)
	check(1300, 0, quality60)
	check(1800, 0, quality60)
	check(1900, 1, quality60)
	check(10000, 1, quality60)
	check(10000, 2, quality120)
}

func TestNarrowStartNeedsSustainedLoadAndRisingRTT(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		rate, rtt, start, end int
		stale, guarded        bool
	}{
		{"full", 1000, 165, 106250, 106250, false, true},
		{"one-picture", 1000, 250, 260000, 0, false, false},
		{"below-load", 1000, 250, 106249, 140000, false, false},
		{"distant", 1000, 164, 130000, 130000, false, false},
		{"stale", 1000, 250, 130000, 130000, true, false},
		{"wide", 3000, 250, 400000, 400000, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(600, 0)
			b := videoBudget{kbps: tc.rate, since: now}
			d := routeDelay{valid: true, rtt: 90}
			for i, size := range []int{tc.start, tc.end} {
				now = now.Add(time.Second)
				b.bytes += size
				b.measured = now
				if tc.stale {
					b.measured = now.Add(-2 * time.Second)
				}
				b.observeLoad(now, d, 0, tc.rtt, 35, 0)
				if b.bytes != 0 || !b.guard.pressure.IsZero() != (tc.guarded && i == 1) {
					t.Fatalf("unexpected load after sample %d: %+v", i, b.guard)
				}
			}
		})
	}
}

func TestAllPinnedStillMeasuresFlightTime(t *testing.T) {
	q := newVideoQuality()
	now := time.Unix(400, 0)
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD|videoHighRefresh)
	q.command("settings/3/4", now)
	q.command("resolution/2", now)
	q.command("net/0/43/12/0/0/9", now)
	q.delivery = &deliveryMeter{kbps: 50000, updated: now}
	if code := q.encoderLimit(videoFrameInfo{resolution: 2, encoderTimed: true}, 65000, now); code != limitCode(7500) {
		t.Fatalf("pinned stream exceeded 43 ms flight credit, code %d", code)
	}
	if q.guardStatus() != "quality/guard/0/7500/0" {
		t.Fatal("did not distinguish network budget and the requested quality")
	}
}

func TestPinnedDetailDoesNotResizeOnEveryNarrowSample(t *testing.T) {
	q := newVideoQuality()
	const modes = videoIndependent | videoResize | videoFullHD | videoHighRefresh
	q.settingsFrame(0, 0, modes)
	now := time.Unix(500, 0)
	q.command("settings/3/3", now)
	q.command("resolution/2", now)
	q.delivery = &deliveryMeter{}
	frame := videoFrameInfo{resolution: 2, width: 1920, height: 1080, encoderTimed: true}
	observe := func(kbps, size, fps int) {
		t.Helper()
		now = now.Add(500 * time.Millisecond)
		if kbps > 0 {
			q.delivery.kbps, q.delivery.updated = kbps, now
		}
		q.encoderLimit(frame, 32000, now)
		_, _, cadence, _, _ := q.settingsFrame(3, 3, modes)
		_, resolution := q.resolutionFrame(frame, frameDuration)
		if resolution != size || cadence != fps {
			t.Fatalf("rate %d, got size %d, cadence %d", kbps, resolution, cadence)
		}
	}
	observe(10000, 2, quality120)
	observe(700, 0, qualityHigh)
	observe(710, 0, qualityHigh)
	observe(680, 0, qualityHigh)
	observe(970, 0, qualityHigh)
	observe(0, 0, qualityHigh) // the same measurement is not evidence of recovery
	observe(920, 0, qualityHigh)
	observe(950, 0, qualityHigh)
	observe(970, 0, quality60)
	observe(1450, 0, quality60)
	observe(1390, 0, quality60)
	observe(1450, 0, quality60)
	observe(1510, 1, quality60)
	observe(2300, 1, quality60)
	observe(2400, 1, quality60)
	observe(2600, 1, quality60)
	observe(2700, 2, quality120)
	observe(2000, 2, quality120) // a modest decline alone is not a collapse
	q.command("net/42/110/220/20/0/100", now)
	observe(1900, 1, quality60)
	observe(1100, 0, quality60)
}

func TestPinnedLargeSourcesUseOnlyNegotiatedGuardSizes(t *testing.T) {
	for _, tc := range []struct {
		mode         videoModes
		kbps, target int
	}{
		{videoQuadHD | videoCompact, 1900, 0},
		{videoQuadHD | videoCompact, 950, 3},
		{videoUltraHD | videoCompact, 1900, 3},
		{videoUltraHD, 950, 0},
	} {
		modes := videoIndependent | videoResize | tc.mode
		q := newVideoQuality()
		now := time.Unix(400, 0)
		q.settingsFrame(2, 2, modes)
		q.command("settings/2/2", now)
		q.command("resolution/2", now)
		q.budget.kbps = 50000
		q.delivery = &deliveryMeter{kbps: tc.kbps, updated: now}
		frame := videoFrameInfo{encoderTimed: true, resolution: 2}
		q.encoderLimit(frame, 48000, now)
		if _, target := q.resolutionFrame(frame, frameDuration); target != tc.target {
			t.Fatalf("mode=%d rate=%d got size %d", modes, tc.kbps, target)
		}
		q.encoderLimit(frame, 100, now.Add(21*time.Second))
		if _, target := q.resolutionFrame(frame, frameDuration); target != 2 || q.budget.guard.active {
			t.Fatal("expired estimate kept a temporary limit")
		}
	}
}

func TestAutomaticRateFollowsEncodedSize(t *testing.T) {
	m := videoIndependent | videoUltraHD | videoResize
	q := newVideoQuality()
	if q.scaledLimit(0, m, 2, 0) != limitCode(11000) || q.scaledLimit(0, m, 2, 1) != limitCode(22000) ||
		q.scaledLimit(0, m, 2, 2) != 0 || q.scaledLimit(limitCode(9000), m, 2, 0) != limitCode(9000) ||
		q.scaledLimit(0, m, 0, 3) != 0 || q.scaledLimit(0, m, 1, 3) != limitCode(500) {
		t.Fatal("unexpected auto budget for scaled UHD")
	}
	q.rateChoice = '2'
	if q.scaledLimit(0, m, 2, 0) != 0 || q.scaledLimit(limitCode(4500), m, 2, 0) != limitCode(4500) {
		t.Fatal("scaled ceiling changed an explicit rate")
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

// Reproduce a desktop scroll just after the uplink falls from 15 Mbps to
// 550 kbps. Complete-frame reports stopped entirely in the Android trace.
func TestBandwidthCliffDoesNotWaitForDecodedPictures(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	for _, tc := range []struct {
		name, setting               string
		wantSize, wantRate, wantFPS int
	}{
		{"automatic", "", 0, 0, 0},
		{"fixed-size", "resolution/2", 2, 0, 0},
		{"fixed-rate", "settings/2/a", 0, 2, 0},
		{"fixed-fps", "settings/a/4", 0, 0, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(600, 0)
			q := newVideoQuality()
			q.delivery = &deliveryMeter{}
			q.settingsFrame(2, 2, modes)
			q.command(tc.setting, now)
			frame := videoFrameInfo{resolution: 2, width: 2560, height: 1600, encoderTimed: true}
			for range 5 {
				q.delivery.feedback(burstReport(q.delivery, now, 10, 0, 525), now.Add(120*time.Millisecond))
				now = now.Add(time.Second)
			}
			q.encoderLimit(frame, 191051, now)
			for range 4 {
				q.delivery.feedback(burstReport(q.delivery, now, 7, 0, 15300), now.Add(210*time.Millisecond))
				now = now.Add(250 * time.Millisecond)
				q.encoderLimit(frame, 900, now)
			}
			_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
			_, size := q.resolutionFrame(frame, time.Second/30)
			if size != tc.wantSize || rate != tc.wantRate || fps != tc.wantFPS {
				t.Fatalf("sending size/rate/fps %d/%d/%d at %d kbps without decoder feedback", size, rate, fps, q.budget.kbps)
			}
			if tc.setting != "" {
				return
			}
			frame.resolution = 0
			q.encoderLimit(frame, 48077, now)
			for i := range 30 {
				now = now.Add(time.Second)
				q.delivery.feedback(burstReport(q.delivery, now.Add(-180*time.Millisecond), 10, 0, 525), now)
				q.encoderLimit(frame, 1000, now)
				q.command("net/0/110/20/0/0/90", now)
				frame.resolution = uint32(q.spatial.tier)
				if i < 5 && q.spatial.tier != 0 {
					t.Fatal("a single clean report reopened the congested path")
				}
			}
			if q.spatial.tier != 2 || q.target < 2 {
				t.Fatal("clean path never regained desktop detail")
			}
		})
	}
}
