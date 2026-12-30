package main

import (
	"strings"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

const feedbackModes = videoIndependent | videoResize | videoFullHD | videoHighRefresh | videoCompact

type feedbackTrial struct {
	q                      *videoQuality
	when                   time.Time
	rate, fps, size, limit int
}

func newFeedbackTrial(mode string) *feedbackTrial {
	q := newVideoQuality()
	f := &feedbackTrial{q: q, when: time.Unix(800, 0), size: 2}
	q.settingsFrame(2, 2, feedbackModes)
	q.command("settings/"+mode+"/2", f.when)
	q.command("resolution/2", f.when)
	q.delivery = &deliveryMeter{}
	return f
}

func (f *feedbackTrial) next(sample string) {
	q := f.q
	f.when = f.when.Add(1100 * time.Millisecond)
	q.takeKeyframe(f.when)
	q.delivery.kbps, q.delivery.updated = 8000, f.when
	frame := videoFrameInfo{encoderTimed: true, resolution: uint32(f.size), width: 1920, height: 1080}
	q.encoderLimit(frame, 12000, f.when)
	q.command("net/"+sample, f.when)
	f.limit = int(q.encoderLimit(frame, 1000, f.when)) * 250
	_, f.rate, f.fps, _, _ = q.settingsFrame(f.fps, f.rate, feedbackModes)
	_, f.size = q.resolutionFrame(frame, frameDuration)
}

func TestReceiverBacklogWithFastPacketTrains(t *testing.T) {
	for _, mode := range []string{"1", "3"} {
		f := newFeedbackTrial(mode)
		f.q.command("stalled/1", f.when)
		for _, sample := range []string{"0/39/4/3/0/8", "0/40/50/8/0/10", "25/40/279/26/0/10"} {
			f.next(sample)
			if f.size != 2 {
				t.Fatal("a single spike changed the requested size")
			}
		}
		f.next("8/40/310/33/0/10")
		if f.size != 1 || f.limit > 1500 || f.limit == 0 || f.q.delivery.pacingRate(f.when) > 2400 ||
			!strings.HasSuffix(f.q.guardStatus(), "/1") {
			t.Fatalf("high transport estimate hid the backlog: size=%d ceiling=%d pace=%d guard=%s", f.size, f.limit, f.q.delivery.pacingRate(f.when), f.q.guardStatus())
		}
		for _, sample := range []string{"31/39/389/37/0/10", "17/40/375/34/0/9", "0/39/803/43/0/9", "0/39/859/45/0/8"} {
			f.next(sample)
		}
		if f.size != 0 || f.limit > 750 || f.q.resolution != '2' || f.q.fpsChoice != '2' || f.q.rateChoice != mode[0] {
			t.Fatalf("persistent congestion: effective=%d ceiling=%d selection=%c/%c/%c", f.size, f.limit, f.q.resolution, f.q.fpsChoice, f.q.rateChoice)
		}
		f.next("0/40/2/0/0/10")
		if f.size != 0 {
			t.Fatal("one clean window reopened the path")
		}
		for range 22 {
			f.next("0/40/5/3/0/8")
		}
		if f.size != 2 || f.rate != int(mode[0]-'0') || f.fps != qualityHigh || f.limit < 3000 ||
			f.q.delivery.pacingRate(f.when) != 8000 || !strings.HasSuffix(f.q.guardStatus(), "/0") {
			t.Fatalf("recovery stayed limited: size=%d rate=%d fps=%d ceiling=%d guard=%s", f.size, f.rate, f.fps, f.limit, f.q.guardStatus())
		}
	}
}

func TestStallRecoveryWithLowDelayRetransmissions(t *testing.T) {
	f := newFeedbackTrial("3")
	f.q.command("stalled/1", f.when)
	for _, nacks := range []string{"5", "4", "6", "8", "3", "5", "6", "8", "3", "7", "5", "4", "5", "5", "6", "6", "7", "3", "2", "4"} {
		f.next("0/39/5/" + nacks + "/0/8")
	}
	if f.rate != quality120 || f.fps != qualityHigh || f.size != 2 || f.q.stallCap != nil {
		t.Fatalf("stranded at rate=%d fps=%d size=%d", f.rate, f.fps, f.size)
	}
}

func TestSmallRepairsCanRestoreAutomaticCadence(t *testing.T) {
	f := newFeedbackTrial("a")
	f.q.command("settings/a/a", f.when)
	f.q.command("resolution/a", f.when)
	f.q.command("stalled/1", f.when)
	for range 36 {
		f.next("0/39/8/6/0/12")
		if qualityFPS[f.fps] > 30 || qualityFPS[f.rate] > 30 {
			t.Fatal("small repairs unlocked high refresh")
		}
	}
	if f.fps != qualityHigh || f.rate != qualityHigh || f.size != 2 {
		t.Fatalf("automatic recovery stuck at size=%d rate=%d fps=%d", f.size, f.rate, f.fps)
	}
}

func TestReceiverPressureSideTrafficAndProbeRetreat(t *testing.T) {
	f := newFeedbackTrial("3")
	m := f.q.delivery
	f.next("0/39/18/1/0/16")
	f.next("400/40/450/59/0/14")
	for range 8 {
		f.next("0/40/12/0/0/10")
	}
	if !strings.HasSuffix(f.q.guardStatus(), "/1") || f.size != 1 || f.limit != 1000 {
		t.Fatal("expected protected 720p probe")
	}
	if _, packets, gap := f.q.fileBudget(f.when); packets != 1 || gap < 100*time.Millisecond || f.q.previewSize(f.when) != 0 {
		t.Fatal("background traffic spent burst bandwidth")
	}
	now := f.when.Add(130 * time.Millisecond)
	m.holes.note(now, 44, 12, 3, 24000)
	f.q.encoderLimit(videoFrameInfo{encoderTimed: true, resolution: 1}, 2400, now)
	if f.q.budget.playout.level != 1 || f.q.budget.limitKbps() != 750 || m.pacingRate(now) != 1000 {
		t.Fatal("missed early probe retreat")
	}
	for range 28 {
		f.next("0/40/12/0/0/10")
	}
	if _, packets, gap := f.q.fileBudget(f.when); packets < 2 || gap != 0 || f.q.previewSize(f.when) == 0 {
		t.Fatal("background traffic did not resume after a confirmed recovery")
	}
}

func TestReceiverPressureRequiresFreshCorroboration(t *testing.T) {
	for _, sample := range []string{"0/40/400/0/0/9", "0/39/30/4/0/9", "0/40/2/40/0/9", "20/40/85/2/0/9", "0/40/-1/37/-1"} {
		f := newFeedbackTrial("3")
		for range 6 {
			f.next(sample)
		}
		if f.size != 2 || f.limit < 3000 || f.fps != 2 {
			t.Fatalf("false positive on %s", sample)
		}
	}
	f := newFeedbackTrial("3")
	const heavy = "120/40/-1/42/-1"
	f.next(heavy)
	f.when = f.when.Add(4 * time.Second)
	f.next(heavy)
	if f.size != 2 {
		t.Fatal("stale sample counted twice")
	}
	f.next(heavy)
	if f.size == 2 {
		t.Fatal("missing frames under continuous loss did not reduce size")
	}
	f.q.resetPathFeedback()
	f.next("0/40/2/0/0/8")
	if f.size != 2 || f.limit < 3000 || f.q.delivery.pacingRate(f.when) != 8000 {
		t.Fatal("carried old pressure onto a new path")
	}
}

func TestReceiverPressureShortRepairPlateau(t *testing.T) {
	f := newFeedbackTrial("3")
	for _, sample := range []string{"0/39/188/27/0/10", "0/39/211/27/0/11", "0/39/211/18/0/12", "0/39/96/6/0/12"} {
		f.next(sample)
		if f.size != 2 || f.limit < 3000 {
			t.Fatal("short, repaired delay generated a new lower-resolution keyframe")
		}
	}
	for range 3 {
		f.next("0/39/211/18/0/10")
	}
	if f.size != 1 || f.limit != 1000 {
		t.Fatal("a persistent repair backlog was ignored")
	}
}

func TestReceiverPressureRespectsLowerLimits(t *testing.T) {
	f := newFeedbackTrial("1")
	f.q.command("resolution/0", f.when)
	f.q.command("limit/250", f.when)
	for range 5 {
		f.next("50/45/430/30/0/30")
		if f.size != 0 || f.limit != 250 {
			t.Fatalf("manual ceiling raised to %d, size %d", f.limit, f.size)
		}
	}
}

func TestReceiverPressureDoesNotCrossASelectionChange(t *testing.T) {
	for _, option := range []string{"settings/1/4", "resolution/1", "limit/3500"} {
		f := newFeedbackTrial("3")
		const late = "100/40/310/42/0/30"
		f.next(late)
		f.q.command(option, f.when)
		f.next(late)
		if f.q.budget.playout.ceiling() != 0 {
			t.Fatalf("%s inherited old pressure", option)
		}
		f.q.command(option, f.when)
		f.next(late)
		f.q.command("settings/3/2", f.when)
		if f.q.budget.playout.ceiling() == 0 {
			t.Fatalf("%s cleared active protection", option)
		}
	}
}

func TestReceiverPressureEarlyTransportSignal(t *testing.T) {
	for _, variant := range []string{"match", "duplicate", "old", "no history", "gap", "no decoder", "unmatched", "random", "short"} {
		t.Run(variant, func(t *testing.T) {
			f := newFeedbackTrial("3")
			if variant != "no decoder" {
				f.next("0/39/28/0/0/9")
			}
			q, now := f.q, f.when
			m := q.delivery
			m.sequence, m.kbps, m.updated = 65512, 8000, now
			partial := func(at time.Time) *rtcp.TransportLayerCC {
				fb := burstReport(m, at, 40, 0, 750)
				n := 8
				if variant == "random" {
					n = 36
				}
				fb.RecvDeltas = fb.RecvDeltas[:n]
				fb.PacketChunks = []rtcp.PacketStatusChunk{
					&rtcp.RunLengthChunk{RunLength: uint16(n), PacketStatusSymbol: 1},
					&rtcp.RunLengthChunk{RunLength: uint16(40 - n), PacketStatusSymbol: 0},
				}
				return fb
			}
			now = now.Add(54 * time.Millisecond)
			first := partial(now)
			m.feedback(first, now)
			frame := videoFrameInfo{encoderTimed: true, resolution: 2, width: 1920, height: 1080}
			q.encoderLimit(frame, 11000, now)
			if q.budget.playout.level != 0 {
				t.Fatal("lone report changed size")
			}
			now = now.Add(65 * time.Millisecond)
			if variant == "short" {
				now = now.Add(-63 * time.Millisecond)
			}
			if variant == "gap" {
				m.record(12, 1024, now)
			}
			second := partial(now)
			switch variant {
			case "duplicate":
				second = first
			case "no history":
				m.reset()
			case "unmatched":
				m.sent[int(second.BaseSequenceNumber+3)%len(m.sent)] = sentPacket{}
			}
			m.feedback(second, now)
			if variant == "old" {
				now = now.Add(time.Second)
			}
			q.encoderLimit(frame, 16000, now)
			_, size := q.resolutionFrame(frame, frameDuration)
			if variant != "match" {
				if size != 2 || q.budget.playout.ceiling() != 0 {
					t.Fatal("invalid or weak evidence reduced detail")
				}
				return
			}
			if size != 0 || q.budget.limitKbps() != 750 || m.pacingRate(now) != 1000 ||
				m.estimate(now) != 8000 || m.seenBytes != 0 || m.count != 0 {
				t.Fatal("missed collapse, changed the estimate, or issued credit for a sparse receipt")
			}
			if m.pacingRate(now.Add(3100*time.Millisecond)) != 8000 {
				t.Fatal("old pacing limit still active")
			}
			q.resetPathFeedback()
			if m.holes != (lossReports{}) || q.budget.playout != (playoutPressure{}) {
				t.Fatal("stale route evidence")
			}
		})
	}
}

func TestReceiverPressureRecoveryProbe(t *testing.T) {
	f := newFeedbackTrial("3")
	f.q.command("settings/3/3", f.when)
	f.next("500/40/-1/53/-1")
	if f.size != 0 || f.limit != 750 || qualityFPS[f.fps] > 30 {
		t.Fatal("missed severe initial loss")
	}
	const clear = "0/39/12/2/0/8"
	for range 4 {
		f.next(clear)
	}
	if f.size != 1 || f.limit != 750 {
		t.Fatal("raised bitrate with the picture size")
	}
	for range 4 {
		f.next(clear)
	}
	if f.size != 1 || f.limit != 1000 {
		t.Fatal("large picture before bitrate probe")
	}
	f.next("18/39/150/16/0/9")
	if f.size != 1 || f.limit != 750 {
		t.Fatal("failed probe not revoked immediately")
	}
	for range 9 {
		f.next(clear)
		if f.limit > 750 || f.size != 1 {
			t.Fatal("retried too soon")
		}
	}
	for range 20 {
		f.next(clear)
	}
	if f.fps != quality120 || f.rate != quality120 || f.size != 2 || f.limit < 3000 || f.q.budget.playout.ceiling() != 0 {
		t.Fatal("manual choices did not return on recovery")
	}
}

func TestReceiverPressureSteadyDelivery(t *testing.T) {
	const steady = "10/40/45/6/0/55"
	for _, automatic := range []bool{false, true} {
		f := newFeedbackTrial("3")
		if automatic {
			f.q.command("settings/a/a", f.when)
			f.q.command("resolution/a", f.when)
		}
		f.q.command("stalled/1", f.when)
		f.next("500/40/-1/53/-1")
		for range 7 {
			f.next(steady)
			if f.size != 0 || f.limit > 750 {
				t.Fatal("short repair streak increased the budget")
			}
		}
		for range 63 {
			f.next(steady)
			if f.fps > qualityHigh || automatic && f.rate > qualityHigh {
				t.Fatal("repairs allowed automatic high refresh")
			}
		}
		if f.size != 2 || f.rate < qualityHigh || !automatic && f.rate != quality120 || f.fps != qualityHigh || f.limit < 3000 || f.q.budget.playout.ceiling() != 0 {
			t.Fatalf("steady playback stranded: automatic=%t size=%d rate=%d fps=%d ceiling=%d", automatic, f.size, f.rate, f.fps, f.limit)
		}
	}
}

func TestReceiverPressureSteadyDeliveryNeedsEvidence(t *testing.T) {
	const steady = "10/40/45/6/0/55"
	for _, interrupt := range []string{"10/40/45/6/0/-1", "10/40/45/6/0/750", "10/40/45/6/40/20", "10/40/45/15/0/55",
		"45/40/45/6/0/55", "10/40/215/6/0/55", "10/40/-1/6/0/55", "10/-1/45/6/0/55", "gap"} {
		f := newFeedbackTrial("3")
		f.next("500/40/-1/53/-1")
		for range 4 {
			for range 7 {
				f.next(steady)
			}
			if interrupt == "gap" {
				f.when = f.when.Add(4 * time.Second)
			} else {
				f.next(interrupt)
			}
			if f.limit != 750 || f.size != 0 {
				t.Fatalf("interrupted streak raised budget: %s", interrupt)
			}
		}
	}
}

func afterRateRetreat() *feedbackTrial {
	f := newFeedbackTrial("3")
	f.q.command("settings/3/3", f.when)
	p := &f.q.budget.playout
	p.level = 1
	p.backOff(f.when)
	f.when = f.when.Add(10 * time.Second)
	return f
}

func TestReceiverPressureRateBeforeResizeOnUnevenDecoder(t *testing.T) {
	// Replay decoder reports from the API 35 1200 kbps run following
	// a rejected small-picture bitrate probe. Each report had zero
	// loss, zero NACK and zero dropped frames.
	f := afterRateRetreat()
	for _, step := range []struct {
		feedback string
		limit    int
	}{
		{"0/39/21/0/0/355", 750}, {"0/41/26/0/0/805", 750},
		{"0/41/23/0/0/342", 750}, {"0/41/25/0/0/950", 750},
		{"0/42/24/0/0/458", 1000}, {"0/42/15/0/0/282", 1000},
		{"0/41/13/0/0/322", 1500}, {"0/41/10/0/0/283", 1500},
		{"0/39/23/0/0/922", 1500}, {"0/39/21/0/0/411", 1500},
	} {
		f.next(step.feedback)
		if f.limit != step.limit || f.size != 1 || qualityFPS[f.fps] > 30 {
			t.Fatalf("%s: got %d kbps size %d fps %d, want %d kbps at protected size", step.feedback, f.limit, f.size, qualityFPS[f.fps], step.limit)
		}
	}
	f.next("0/39/19/0/0/389")
	if f.size != 2 || f.limit != 1500 {
		t.Fatalf("did not wait for fresh decoder headroom before resizing: %d/%d", f.size, f.limit)
	}
}

func TestReceiverPressureRateOnlyRequiresDeliveryEvidence(t *testing.T) {
	const easy, busy = "0/40/15/0/0/375", "0/40/15/0/0/850"
	for _, bad := range []string{"0/40/15/0/0/-1", "0/40/15/0/1/375", "0/40/15/1/0/375", "1/40/15/0/0/375",
		"0/40/61/0/0/375", "0/121/15/0/0/375", "0/-1/15/0/0/375", "0/40/-1/0/0/375", busy, "gap"} {
		f := afterRateRetreat()
		f.next(busy)
		if bad == "gap" {
			f.when = f.when.Add(4 * time.Second)
			bad = easy
		}
		f.next(bad)
		f.next(busy)
		f.next(easy)
		if f.limit != 750 {
			t.Fatalf("spurious bitrate probe after %s: %d", bad, f.limit)
		}
	}
	f := afterRateRetreat()
	for i := range 12 {
		f.next(busy)
		f.next(easy)
		if f.size != 1 || qualityFPS[f.fps] != 30 || f.limit > 1500 || i >= 3 && f.limit != 1500 {
			t.Fatalf("rate-only evidence changed resolution or failed to improve detail on pair %d: %d/%d/%d", i, f.size, qualityFPS[f.fps], f.limit)
		}
	}
	f.next("20/40/110/10/0/310")
	if f.limit != 750 || f.size != 1 {
		t.Fatal("did not retreat promptly")
	}
	for range 4 {
		f.next(busy)
		f.next(easy)
		if f.limit != 750 {
			t.Fatal("bitrate-only evidence skipped retry delay")
		}
	}
}

func TestPinnedVideoRepairNeedsHeadroom(t *testing.T) {
	for _, next := range []string{"0/40/210/18/0/10", "20/165/110/4/0/10", "400/40/-1/55/-1", "5/40/60/5/0/-1",
		"4/40/95/26/0/30", "32/40/60/4/0/30", "busy"} {
		f := newFeedbackTrial("3")
		m := f.q.delivery
		f.next("0/40/12/0/0/10")
		if m.reserveRepair(f.when, 0, 1100) {
			t.Fatal("clean manual stream spent parity")
		}
		f.next("12/40/55/4/0/10")
		if !m.reserveRepair(f.when, 0, 1100) {
			t.Fatal("pinning all three settings disabled repair on a healthy path with isolated loss")
		}
		if next == "busy" {
			// The encoder is already using most of the apparent 8 Mbps.
			f.q.budget.bytes += 825000
			f.next("12/40/55/4/0/10")
		} else {
			f.next(next)
		}
		if m.reserveRepair(f.when, 0, 1100) {
			t.Fatalf("kept parity during overload or incomplete reports: %s", next)
		}
	}
}
