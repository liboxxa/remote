package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

func TestGrowingQueueBeforePacketLoss(t *testing.T) {
	q := newVideoQuality()
	const modes = videoIndependent | videoResize | videoFullHD
	q.settingsFrame(2, 2, modes)
	now := time.Unix(100, 0)
	for i, report := range []string{"0/45/20", "0/50/22", "0/160/95", "0/240/142"} {
		q.command("net/"+report+"/0/0/200", now.Add(time.Duration(i)*time.Second))
	}
	_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
	if rate != 1 || fps != 2 || q.spatial.tier != 2 {
		t.Fatalf("rising delay should cut bitrate first, got rate/fps/size %d/%d/%d", rate, fps, q.spatial.tier)
	}
	q.resetPathFeedback()
	for i := range 3 {
		q.command("net/0/245/96/0/0/200", now.Add(time.Duration(i+5)*time.Second))
	}
	if q.target != 1 {
		t.Fatal("path change must discard the old delay baseline")
	}
}

func TestSevereCongestionReducesRateBeforeResolution(t *testing.T) {
	q := newVideoQuality()
	const modes = videoIndependent | videoResize | videoFullHD
	q.settingsFrame(2, 2, modes)
	now := time.Unix(100, 0)
	q.command("net/105/260/260/42/90/200", now)
	if q.target != 1 || q.fpsTarget.tier != 2 || q.spatial.tier != 2 {
		t.Fatalf("first severe report did not protect detail and reduce traffic: %d/%d/%d", q.target, q.fpsTarget.tier, q.spatial.tier)
	}
	q.command("settings/2/4", now)
	q.command("net/105/260/260/42/90/200", now.Add(time.Second))
	_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
	if rate != 2 || fps != 4 {
		t.Fatal("manual selections must survive congestion")
	}
}

func TestIncompleteFramesOnlyBackOffOnCorroboratedLoss(t *testing.T) {
	for _, tc := range []struct {
		report string
		want   int
	}{
		{"net/200/30/-1/44/-1", 1},
		{"net/200/30/-1/1/-1", 2},
		{"net/5/30/-1/44/-1", 2},
		{"net/200/30/18/44/0", 2},
	} {
		q := newVideoQuality()
		q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD)
		q.command(tc.report, time.Unix(100, 0))
		if q.target != tc.want || q.spatial.tier != 2 || q.fpsTarget.tier != 2 {
			t.Errorf("%s changed rate/fps/size to %d/%d/%d", tc.report, q.target, q.fpsTarget.tier, q.spatial.tier)
		}
	}
}

func TestVideoQualityTracksLossAndHonorsManualSelection(t *testing.T) {
	quality := newVideoQuality()
	now := time.Unix(100, 0)
	quality.command("set/0", now) // Only a running RMA2 encoder enables negotiation.
	check := func(applied, target int, status string) {
		t.Helper()
		gotStatus, gotTarget, _, _ := quality.frame(applied, 0)
		if gotStatus != status || gotTarget != target {
			t.Fatalf("status %q, target %d; wanted %q, %d", gotStatus, gotTarget, status, target)
		}
	}
	check(2, 2, "quality/a/2")
	quality.command("net/50/30/10/0", now)
	quality.command("net/50/30/10/0", now.Add(100*time.Millisecond))
	check(2, 2, "quality/a/2")
	quality.command("net/50/30/10/0", now.Add(time.Second))
	check(2, 1, "quality/a/2")
	quality.command("net/0/30/10/10", now.Add(2*time.Second))
	quality.command("net/0/30/10/10", now.Add(6*time.Second))
	check(1, 1, "quality/a/1")
	quality.command("net/0/30/10/10", now.Add(7*time.Second))
	check(0, 0, "quality/a/0")
	for elapsed := 8; elapsed <= 14; elapsed++ {
		quality.command("net/0/30/15/0", now.Add(time.Duration(elapsed)*time.Second))
	}
	check(0, 0, "quality/a/0")
	quality.command("net/0/30/15/0", now.Add(15*time.Second))
	check(0, 1, "quality/a/0")
	quality.command("set/2", now.Add(16*time.Second))
	quality.command("net/999/3000/3000/200", now.Add(17*time.Second))
	quality.command("net/999/3000/3000/200", now.Add(18*time.Second))
	check(1, 2, "quality/2/1")
	quality.command("set/a", now.Add(19*time.Second))
	quality.command("net/1001/0/0/0", now.Add(20*time.Second))
	quality.command("net/50/0/-2/0", now.Add(21*time.Second))
	check(2, 2, "quality/a/2")
}

func TestRMA2CarriesAppliedFramePacing(t *testing.T) {
	var stream bytes.Buffer
	stream.WriteString("RMA2")
	appendWords := func(words ...uint32) {
		for _, word := range words {
			if err := binary.Write(&stream, binary.LittleEndian, word); err != nil {
				t.Fatal(err)
			}
		}
	}
	appendWords(1280, 720)
	for _, tier := range []uint32{2, 0, 1} {
		appendWords(4, tier)
		stream.Write([]byte{0, 0, 1, byte(tier)})
	}
	var tiers []int
	err := readVideoFrames(bytes.NewReader(stream.Bytes()), 0, func(sample media.Sample, tier, _ int, _ videoModes) error {
		tiers = append(tiers, tier)
		if sample.Duration != time.Second/time.Duration(qualityFPS[tier]) || sample.Data[3] != byte(tier) {
			t.Fatalf("invalid frame at tier %d: %+v", tier, sample)
		}
		return nil
	})
	if !errors.Is(err, io.EOF) || len(tiers) != 3 || tiers[0] != 2 || tiers[1] != 0 || tiers[2] != 1 {
		t.Fatalf("tiers %v, %v", tiers, err)
	}
	appendWords(4, 3)
	err = readVideoFrames(&stream, 0, func(media.Sample, int, int, videoModes) error { return nil })
	if err == nil || err.Error() != "invalid encoder quality tier" {
		t.Fatalf("invalid tier was not rejected: %v", err)
	}
}

func TestVideoKeyframeRequestsAreCoalesced(t *testing.T) {
	quality := newVideoQuality()
	start := time.Unix(100, 0)
	quality.requestKeyframe(start)
	quality.requestKeyframe(start)
	if !quality.takeKeyframe(start) || quality.takeKeyframe(start) {
		t.Fatal("expected one pending keyframe")
	}
	quality.requestKeyframe(start.Add(time.Second - time.Millisecond))
	if quality.takeKeyframe(start.Add(time.Second)) {
		t.Fatal("keyframe request inside the cooldown was forwarded")
	}
	quality.requestKeyframe(start.Add(time.Second))
	if !quality.takeKeyframe(start.Add(time.Second)) {
		t.Fatal("keyframe request after the cooldown was dropped")
	}
}

func TestStableKeyframesRequireRecentProgressIncludingPinnedVideo(t *testing.T) {
	for _, mode := range []string{"a", "2"} {
		q := newVideoQuality()
		now := time.Unix(100, 0)
		q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD)
		q.command("settings/"+mode+"/"+mode, now)
		q.command("resolution/"+mode, now)
		const good = "net/0/18/20/1/0/300"
		for i := range 3 {
			now = now.Add(time.Second)
			q.command(good, now)
			if q.stableVideo(now) != (i == 2) {
				t.Fatalf("mode %s changed keyframe cadence at window %d", mode, i)
			}
		}
		if q.stableVideo(now.Add(3 * time.Second)) {
			t.Fatal("lost feedback kept the extended keyframe period")
		}
		q.requestKeyframe(now)
		if q.stableVideo(now) || !q.takeKeyframe(now) {
			t.Fatal("PLI must immediately end a stable period")
		}
		for range 3 {
			now = now.Add(time.Second)
			q.command(good, now)
		}
		q.command("net/0/10/25/55/0/450", now.Add(time.Second))
		if q.stableVideo(now.Add(time.Second)) {
			t.Fatal("frequent successful repairs were treated as a stable path")
		}
	}
}

func TestPersistentRepairsWithSmallBuffer(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD
	q := newVideoQuality()
	q.settingsFrame(2, 2, modes)
	for i := range 5 {
		q.command("net/0/12/24/52/0/450", time.Unix(100+int64(i), 0))
	}
	if q.spatial.tier != 1 || q.target != 0 || q.fpsTarget.tier != 0 {
		t.Fatalf("ignored heavy repair traffic: size=%d rate=%d fps=%d", q.spatial.tier, q.target, q.fpsTarget.tier)
	}
}

func TestVideo120FPSRequiresHighRefreshEncoder(t *testing.T) {
	quality := newVideoQuality()
	now := time.Unix(100, 0)
	quality.frame(qualityHigh, 0)
	quality.command("set/3", now)
	if status, target, _, _ := quality.frame(qualityHigh, 0); status != "quality/a/2" || target != qualityHigh {
		t.Fatalf("a regular encoder accepted 120 FPS: status=%q target=%d", status, target)
	}
	quality.frame(qualityHigh, videoHighRefresh)
	quality.command("set/3", now)
	if status, target, _, _ := quality.frame(quality120, videoHighRefresh); status != "quality/3/3/3" || target != quality120 {
		t.Fatalf("high-refresh stream did not acknowledge 120 FPS: status=%q target=%d", status, target)
	}
	quality.command("set/a", now)
	if _, target, _, _ := quality.frame(quality120, videoHighRefresh); target != qualityHigh {
		t.Fatalf("automatic quality retained 120 FPS: target=%d", target)
	}
}

func TestFullHDTracksDecoderPressureAndFallsBackWhenDisplayChanges(t *testing.T) {
	quality := newVideoQuality()
	now := time.Unix(100, 0)
	modes := videoFullHD | videoHighRefresh
	quality.frame(qualityHigh, modes)
	for i := range 8 {
		quality.command("net/0/30/10/0/0", now.Add(time.Duration(i)*time.Second))
	}
	if status, target, _, _ := quality.frame(quality60, modes); status != "quality/a/4/34" || target != quality60 {
		t.Fatalf("automatic quality did not rise to 60 FPS: %q %d", status, target)
	}
	quality.command("net/0/30/10/0/80", now.Add(8*time.Second))
	quality.command("net/0/30/10/0/80", now.Add(9*time.Second))
	if _, target, _, _ := quality.frame(quality60, modes); target != qualityHigh {
		t.Fatalf("automatic quality did not react to decoder frame drops: %d", target)
	}
	quality.command("set/4", now.Add(10*time.Second))
	if status, target, _, _ := quality.frame(qualityHigh, 0); status != "quality/a/2" || target != qualityHigh {
		t.Fatalf("quality did not reset when the display lost 60 FPS: %q %d", status, target)
	}
}

func TestRMA4EnforcesNegotiatedCapabilities(t *testing.T) {
	var stream bytes.Buffer
	stream.WriteString("RMA4")
	if err := binary.Write(&stream, binary.LittleEndian, []uint32{1920, 1080, uint32(videoFullHD), 4, quality60}); err != nil {
		t.Fatal(err)
	}
	stream.Write([]byte{0, 0, 1, 0x65})
	handler := func(frame media.Sample, tier, _ int, modes videoModes) error {
		if modes != videoFullHD || tier != quality60 || frame.Duration != time.Second/60 {
			t.Fatalf("unexpected 60 FPS frame: %+v %d %d", frame, tier, modes)
		}
		return nil
	}
	if err := readVideoFrames(bytes.NewReader(stream.Bytes()), 0, handler); err == nil {
		t.Fatal("accepted an unnegotiated full HD stream")
	}
	if err := readVideoFrames(bytes.NewReader(stream.Bytes()), videoFullHD, handler); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestVideoSettingsKeepQualityAndFPSIndependent(t *testing.T) {
	quality := newVideoQuality()
	modes := videoIndependent | videoFullHD | videoHighRefresh
	now := time.Unix(100, 0)
	quality.settingsFrame(qualityHigh, qualityHigh, modes)
	quality.command("settings/0/3", now)
	status, rate, fps, _, idle := quality.settingsFrame(quality120, qualityLow, modes)
	if status != "quality/settings/0/3/0/3/34" || rate != qualityLow || fps != quality120 || idle {
		t.Fatalf("unexpected independent quality and FPS: %q %d %d %v", status, rate, fps, idle)
	}
	quality.command("settings/a/3", now)
	quality.command("net/50/100/90/2", now.Add(time.Second))
	quality.command("net/50/100/90/2", now.Add(2*time.Second))
	_, rate, fps, _, _ = quality.settingsFrame(quality120, qualityHigh, modes)
	if rate != 1 || fps != quality120 {
		t.Fatalf("adaptive quality changed a pinned rate: %d, %d FPS tier", rate, fps)
	}
	status, _, fps, _, idle = quality.settingsFrame(1, 1, videoIndependent)
	if status != "quality/settings/a/a/1/1/" || fps != 1 || !idle {
		t.Fatalf("display capability fallback did not reset only unavailable choices: %q %d %v", status, fps, idle)
	}
}

func TestAutoResolutionSurvivesBriefPressure(t *testing.T) {
	quality := newVideoQuality()
	now := time.Unix(100, 0)
	quality.settingsFrame(qualityHigh, qualityHigh, videoIndependent|videoResize|videoFullHD)
	quality.command("settings/2/2", now)
	check := func(want int) {
		t.Helper()
		if _, target := quality.resolutionFrame(videoFrameInfo{}, frameDuration); target != want {
			t.Fatalf("resolution tier %d, wanted %d", target, want)
		}
	}
	for i := range 5 {
		quality.command("net/80/50/80/3/0", now.Add(time.Duration(i)*time.Second))
		if i < 4 {
			check(2)
		}
	}
	check(1)
	for i := 5; i < 15; i++ {
		// Retransmissions and the receive buffer take time to settle after loss stops.
		quality.command("net/0/50/155/3/0", now.Add(time.Duration(i)*time.Second))
	}
	check(2)
}

func TestDecoderPressurePreservesBitrate(t *testing.T) {
	quality := newVideoQuality()
	quality.settingsFrame(qualityHigh, qualityHigh, videoIndependent|videoResize)
	now := time.Unix(100, 0)
	quality.command("net/0/50/80/0/90", now)
	quality.command("net/0/50/80/0/90", now.Add(time.Second))
	_, rate, fps, _, _ := quality.settingsFrame(qualityHigh, qualityHigh, videoIndependent|videoResize)
	if rate != qualityHigh || fps != 1 {
		t.Fatalf("decoder pressure yielded bitrate tier %d and FPS tier %d", rate, fps)
	}
}

func TestViewportScalesOnlyAutomaticVideo(t *testing.T) {
	now := time.Unix(1300, 0)
	q := newVideoQuality()
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoUltraHD|videoCompact)
	frame := videoFrameInfo{encoderTimed: true, width: 3840, height: 2160, resolution: 2}
	check := func(want int) {
		t.Helper()
		_, got := q.resolutionFrame(frame, time.Second/30)
		if got != want {
			t.Fatalf("viewport %d target %d want %d", q.viewport, got, want)
		}
	}
	for _, invalid := range []string{"", "-64", "64.0", "01280", "0", "8256", "+768", "769", "x"} {
		q.command("viewport/"+invalid, now)
		check(2)
	}
	q.command("viewport/768", now)
	check(0)
	q.command("resolution/2", now)
	check(2)
	q.command("resolution/a", now)
	check(0)
	q.command("viewport/1920", now)
	q.spatial.tier = 2
	check(1)
	q.command("viewport/3840", now)
	q.spatial.tier = 2
	check(2)
	q.command("viewport/640", now)
	q.fpsChoice = '2'
	check(2)
	q.fpsChoice, q.rateChoice = 'a', '1'
	check(2)
	q.rateChoice, q.compact = 'a', true
	check(3)
	q.compact = false
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoQuadHD)
	q.spatial.tier = 2
	check(1)
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD)
	q.spatial.tier = 2
	check(2)
}

func TestInteractiveUHDSenderBacklog(t *testing.T) {
	for _, mode := range []string{"active", "idle", "cadence", "manual", "single", "sparse", "zoom", "bad-rate"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Unix(1700, 0)
			q := newVideoQuality()
			q.settingsFrame(2, 2, videoIndependent|videoResize|videoUltraHD)
			q.budget.kbps = 14500
			switch mode {
			case "manual":
				q.resolution = '2'
			case "cadence":
				q.fpsChoice = '2'
			case "zoom":
				q.detailUntil = now.Add(6 * time.Second)
			case "bad-rate":
				q.budget.kbps = 0
			}
			for i := range 3 {
				if mode == "single" && i > 0 {
					break
				}
				if mode == "sparse" {
					now = now.Add(1400 * time.Millisecond)
				}
				if mode != "idle" {
					q.lastInteraction.Store(now.UnixMilli())
				}
				q.budget.measured = now
				next := now.Add(180 * time.Millisecond)
				q.sentLargePicture(now, next)
				now = next
			}
			q.lastFeedback = now
			if mode != "active" {
				if q.visibleTier() != 2 {
					t.Fatal("premature downscale")
				}
				return
			}
			if q.visibleTier() != 1 {
				t.Fatal("repeated large refreshes blocked live input")
			}
			q.lastFeedback = now.Add(5 * time.Second)
			if q.visibleTier() != 2 {
				t.Fatal("detail was withheld after input stopped")
			}
		})
	}
}

func TestInteractiveUHDRelievesBusyDecoderWithoutChangingManualChoices(t *testing.T) {
	for _, scenario := range []string{"active", "idle", "manual-rate", "manual-size", "manual-fps", "stale", "slow", "short"} {
		t.Run(scenario, func(t *testing.T) {
			now := time.Unix(1700, 0)
			q := newVideoQuality()
			q.settingsFrame(2, 2, videoIndependent|videoResize|videoUltraHD)
			q.fpsTarget = autoVideoTier{tier: qualityLow}
			q.retryFPSAfter = now.Add(15 * time.Second)
			q.budget.kbps = 51000
			switch scenario {
			case "manual-rate":
				q.rateChoice = '1'
			case "manual-size":
				q.resolution = '2'
			case "manual-fps":
				q.fpsChoice = '0'
			case "slow":
				q.budget.kbps = 8000
			}
			for i := range 4 {
				if scenario != "idle" {
					q.lastInteraction.Store(now.UnixMilli())
				}
				if scenario != "stale" {
					q.budget.measured = now
				}
				if scenario == "short" && i >= 2 {
					q.command("net/0/30/8/0/0/300", now)
				} else {
					q.command("net/0/30/8/0/0/810", now)
				}
				if i < 2 && q.spatial.tier != 2 {
					t.Fatal("a brief load spike should not resize")
				}
				now = now.Add(time.Second)
			}
			if scenario != "active" {
				if q.spatial.tier != 2 {
					t.Fatal("unexpected automatic resize")
				}
				return
			}
			if q.spatial.tier != 1 || q.resizeHold == 0 {
				t.Fatal("no headroom for improving interaction cadence")
			}
			for range 6 {
				q.lastInteraction.Store(now.UnixMilli())
				q.budget.measured = now
				q.command("net/0/30/8/0/0/250", now)
				now = now.Add(time.Second)
			}
			if q.fpsTarget.tier != qualityHigh || q.spatial.tier != 1 {
				t.Fatal("clean feedback did not recover cadence before the next resize")
			}
		})
	}
}

func TestDecoderLoadGatesUpgradesWithoutDegradingCleanDetail(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD
	q := newVideoQuality()
	q.settingsFrame(2, 2, modes)
	now := time.Unix(100, 0)
	for _, invalid := range []string{"1001", "-2", "bad", "0/0"} {
		q.command("net/0/10/20/0/0/"+invalid, now)
		if !q.lastFeedback.IsZero() {
			t.Fatal("accepted invalid decoder load")
		}
	}
	feed := func(samples int, value string) {
		for range samples {
			now = now.Add(time.Second)
			q.command("net/0/10/20/0/"+value, now)
		}
	}
	feed(10, "0/840")
	if q.lastFeedback != now || q.target != 2 || q.fpsTarget.tier != 2 || q.spatial.tier != 2 {
		t.Fatal("a saturated but smooth decoder should keep its current picture and cadence")
	}
	feed(8, "0/200")
	if q.target != quality60 || q.fpsTarget.tier != quality60 {
		t.Fatal("a healthy decoder did not unlock 60 FPS")
	}
	feed(2, "25/950")
	if q.fpsTarget.tier != 2 || q.target != quality60 || q.spatial.tier != 2 {
		t.Fatal("decoder contention should lower cadence before reducing quality")
	}
	feed(8, "0/200")
	if q.fpsTarget.tier != 2 {
		t.Fatal("retried an unsustainable cadence too soon")
	}
	feed(20, "0/200")
	if q.fpsTarget.tier != quality60 {
		t.Fatal("never retried high cadence after recovery")
	}
}

func TestSlowSoftwareEncoderAtOrdinaryCadence(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD
	for _, duration := range []time.Duration{time.Second / 30, time.Second / 24} {
		for _, resolution := range []string{"a", "2"} {
			q := newVideoQuality()
			q.settingsFrame(2, 2, modes)
			now := time.Unix(100, 0)
			q.command("resolution/"+resolution, now)
			for i := range 7 {
				for range 4 {
					q.resolutionFrame(videoFrameInfo{encoderTimed: true, gap: 250*time.Millisecond - duration}, duration)
				}
				q.command("net/0/10/20/0/0", now.Add(time.Duration(i)*time.Second))
			}
			if q.spatial.tier != 2 || q.fpsTarget.tier != 2 {
				t.Fatal("intentional idle pacing was classified as CPU pressure")
			}
			for i := range 7 {
				for range 16 {
					q.resolutionFrame(videoFrameInfo{encoderTimed: true, gap: duration / 2}, duration)
				}
				q.command("net/0/10/20/0/0", now.Add(time.Duration(i+7)*time.Second))
			}
			if resolution == "2" && (q.spatial.tier != 2 || q.fpsTarget.tier >= 2) ||
				resolution == "a" && (q.spatial.tier != 1 || q.resizeHold == 0) || q.target != 2 {
				t.Fatalf("duration=%v resolution=%s size=%d fps=%d rate=%d", duration, resolution, q.spatial.tier, q.fpsTarget.tier, q.target)
			}
		}
	}
}

func TestFixedSizeEncoderCanLowerAutomaticFPS(t *testing.T) {
	q := newVideoQuality()
	q.settingsFrame(2, 2, videoIndependent|videoFullHD)
	now := time.Unix(200, 0)
	q.command("net/0/12/15/0/0/200", now)
	for range 2 {
		for range 15 {
			status, target := q.resolutionFrame(videoFrameInfo{encoderTimed: true, gap: 20 * time.Millisecond}, frameDuration)
			if status != "" || target != 2 {
				t.Fatalf("RMA6 must not advertise dynamic resolution: %q %d", status, target)
			}
		}
		now = now.Add(time.Second)
		q.command("net/0/12/15/0/0/200", now)
	}
	if q.target != qualityHigh || q.fpsTarget.tier != 1 {
		t.Fatalf("missed fixed-size encoder overload: rate=%d fps=%d", q.target, q.fpsTarget.tier)
	}
}

func TestRouteChangeKeepsManualQuality(t *testing.T) {
	q := newVideoQuality()
	q.frame(qualityHigh, videoHighRefresh)
	q.command("set/3", time.Now())
	q.startConservatively()
	if _, tier, _, auto := q.frame(quality120, videoHighRefresh); tier != quality120 || auto || q.initialLow() {
		t.Fatalf("lost pinned legacy settings on ICE restart: tier=%d auto=%t", tier, auto)
	}
	q = newVideoQuality()
	const modes = videoIndependent | videoFullHD | videoResize
	q.settingsFrame(2, 2, modes)
	q.command("settings/1/4", time.Now())
	q.command("resolution/2", time.Now())
	q.startConservatively()
	if _, rate, fps, _, auto := q.settingsFrame(4, 1, modes); rate != 1 || fps != 4 || auto || q.initialLow() {
		t.Fatalf("lost independent settings on ICE restart: rate=%d fps=%d auto=%t", rate, fps, auto)
	}
	if _, tier := q.resolutionFrame(videoFrameInfo{encoderTimed: true}, time.Second/60); tier != 2 {
		t.Fatal("lost pinned resolution on ICE restart")
	}
}

func TestCleanLowRateStartupDoesNotStrandTextAtLowBitrate(t *testing.T) {
	q := newVideoQuality()
	q.startConservatively()
	q.settingsFrame(0, 0, videoIndependent|videoResize|videoFullHD)
	for i := range 18 {
		q.command("net/0/12/15/0/0/815", time.Unix(100+int64(i), 0))
	}
	if q.target != qualityHigh || q.fpsTarget.tier != 0 || q.spatial.tier != 0 {
		t.Fatalf("clean decoder-bound stream: rate=%d fps=%d size=%d", q.target, q.fpsTarget.tier, q.spatial.tier)
	}
}

func TestStartupQualityRequiresDecodedFeedback(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD
	for _, congested := range []bool{false, true} {
		q := newVideoQuality()
		q.startConservatively()
		if !q.initialLow() {
			t.Fatal("first picture would be sent at full size and bitrate")
		}
		q.settingsFrame(0, 0, modes)
		sample := "net/0/10/20/0/0"
		if congested {
			sample = "net/100/80/200/40/90"
		}
		for i := range 4 {
			q.command(sample, time.Unix(100+int64(i), 0))
		}
		want := qualityHigh
		if congested {
			want = qualityLow
		}
		_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
		if _, size := q.resolutionFrame(videoFrameInfo{}, frameDuration); size != want || rate != want || fps != want {
			t.Fatalf("congested=%t: selected rate=%d fps=%d size=%d", congested, rate, fps, size)
		}
	}
}

func TestUHD120AutoAscendsAndBacksOffOneCadence(t *testing.T) {
	q := newVideoQuality()
	const modes = videoIndependent | videoUltraHD | videoUltraHD60 | videoUltraHD120
	now := time.Unix(100, 0)
	q.settingsFrame(2, 2, modes)
	for i := range 18 {
		sample := "net/0/12/10/0/0"
		if i >= 16 {
			sample = "net/55/120/160/20/80"
		}
		q.command(sample, now.Add(time.Duration(i)*time.Second))
		_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
		if (i == 7 || i == 17) && (rate != quality60 || fps != quality60) ||
			i == 15 && (rate != quality120 || fps != quality120) {
			t.Fatalf("feedback %d selected tiers %d/%d", i, rate, fps)
		}
	}
}

func TestFirstFrameRescueKeepsManualChoices(t *testing.T) {
	q := newVideoQuality()
	const modes = videoUltraHD120 | videoUltraHD60 | videoUltraHD | videoIndependent | videoResize
	q.settingsFrame(2, 2, modes)
	q.command("settings/a/3", time.Now())
	q.command("startup", time.Now())
	_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
	if _, size := q.resolutionFrame(videoFrameInfo{}, frameDuration); rate != 0 || fps != quality120 || size != 0 {
		t.Fatalf("first-frame rescue selected rate=%d fps=%d size=%d", rate, fps, size)
	}
}

func TestResolutionWithRecoveredPacketLoss(t *testing.T) {
	q := newVideoQuality()
	now := time.Unix(100, 0)
	q.settingsFrame(2, 2, videoIndependent|videoResize)
	q.command("settings/2/2", now)
	for i, sample := range []string{"0/7/65/28", "0/7/63/35", "0/16/61/25", "2/16/64/43", "17/14/61/35"} {
		q.command("net/"+sample+"/0", now.Add(time.Duration(i)*time.Second))
	}
	if _, target := q.resolutionFrame(videoFrameInfo{}, frameDuration); target != 1 {
		t.Fatal("sustained retransmissions and playout delay did not lower automatic resolution")
	}
	_, rate, fps, _, _ := q.settingsFrame(2, 2, videoIndependent|videoResize)
	if rate != 2 || fps != 2 {
		t.Fatal("network adaptation overrode manual settings")
	}
}

func TestSmallRepairsDoNotPermanentlyPinStallRescue(t *testing.T) {
	const modes = videoIndependent | videoFullHD | videoHighRefresh | videoResize
	for _, sample := range []string{"0/43/3/3/0/9", "0/43/310/3/0/9", "0/43/3/12/0/9", "0/43/3/3/0/880"} {
		t.Run(sample, func(t *testing.T) {
			q := newVideoQuality()
			now := time.Unix(3000, 0)
			q.settingsFrame(2, 2, modes)
			q.command("settings/3/4", now)
			q.command("resolution/1", now)
			q.command("stalled/1", now)
			if q.guardStatus() != "quality/guard/1/0/0" {
				t.Fatal("no rescue diagnostic")
			}
			q.takeKeyframe(now)
			for range 28 {
				now = now.Add(1100 * time.Millisecond)
				q.command("net/"+sample, now)
			}
			_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
			if sample == "0/43/3/3/0/9" {
				if rate != quality120 || fps != quality60 || q.guardStatus() != "quality/guard/0/0/0" {
					t.Fatalf("clean decoding remained at %d/%d", rate, fps)
				}
			} else if rate != 0 || fps != 0 {
				t.Fatalf("premature recovery: %d/%d", rate, fps)
			}
		})
	}
}

func TestPinnedQualityRecoversAfterDecoderStall(t *testing.T) {
	q := newVideoQuality()
	const modes = videoIndependent | videoResize | videoFullHD
	now := time.Unix(100, 0)
	q.settingsFrame(2, 2, modes)
	q.command("settings/4/4", now)
	q.command("resolution/2", now)
	q.command("stalled/1", now)
	check := func(want int) {
		t.Helper()
		status, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
		_, size := q.resolutionFrame(videoFrameInfo{}, frameDuration)
		if rate != want || fps != want || size != 2 || !strings.HasPrefix(status, "quality/settings/4/4/") {
			t.Fatalf("selected=%s effective=%d/%d size=%d wanted=%d", status, rate, fps, size, want)
		}
	}
	check(0)
	for i := 1; i <= 4; i++ {
		q.command("net/80/200/240/30/0", now.Add(time.Duration(i)*time.Second))
	}
	check(0)
	for i := 5; i <= 16; i++ {
		q.command("net/0/80/35/0/0", now.Add(time.Duration(i)*time.Second))
		if i == 8 {
			check(1)
		}
		if i == 12 {
			check(2)
		}
	}
	check(4)
}

func TestStableLongRTTCanRestoreDesktopDetail(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD
	q := newVideoQuality()
	q.startConservatively()
	q.settingsFrame(0, 0, modes)
	for i := range 30 {
		q.command("net/0/320/38/0/0", time.Unix(100+int64(i), 0))
		if i == 1 {
			_, rate, _, _, _ := q.settingsFrame(0, 0, modes)
			if rate != qualityLow {
				t.Fatal("long path used the fast LAN ramp")
			}
		}
	}
	_, size := q.resolutionFrame(videoFrameInfo{}, frameDuration)
	_, rate, _, _, _ := q.settingsFrame(0, 0, modes)
	if size != qualityHigh || rate == qualityLow {
		t.Fatalf("stable decoding on a long path stayed at size %d rate %d", size, rate)
	}
}

func TestAutoFullHDUsesOnlyNegotiatedCadences(t *testing.T) {
	for _, tc := range []struct {
		flags          videoModes
		peak, fallback int
	}{
		{videoFullHD | videoHighRefresh, quality120, quality60},
		{videoFullHD, quality60, qualityHigh},
		{videoHighRefresh, qualityHigh, 1}, // no negotiated 60 FPS step
	} {
		q := newVideoQuality()
		modes := videoIndependent | tc.flags
		q.settingsFrame(2, 2, modes)
		for i := range 18 {
			sample := "net/0/10/15/0/0"
			if i >= 16 {
				sample = "net/60/140/220/30/0"
			}
			q.command(sample, time.Unix(100+int64(i), 0))
			_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
			if !modes.supports(uint32(fps)) || rate != fps ||
				i == 15 && fps != tc.peak || i == 17 && fps != tc.fallback {
				t.Fatalf("modes=%d window=%d rate=%d fps=%d", modes, i, rate, fps)
			}
		}
	}
}

func TestStartupBufferSpikeDoesNotDisableFastRamp(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	q := newVideoQuality()
	q.startConservatively()
	q.settingsFrame(0, 0, modes)
	// Actual LAN startup samples. A long initial jitter buffer drained without loss.
	for i, sample := range []string{"0/3/189/0/0", "0/3/113/0/0", "0/3/69/0/0", "0/1/58/0/0",
		"0/1/32/0/0", "0/3/16/0/0", "0/3/26/0/0", "0/7/29/0/0", "0/7/16/0/0"} {
		q.command("net/"+sample, time.Unix(100+int64(i), 0))
	}
	_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
	if _, size := q.resolutionFrame(videoFrameInfo{}, frameDuration); rate != 2 || fps != 2 || size != 2 {
		t.Fatalf("clean LAN remained at rate=%d fps=%d size=%d", rate, fps, size)
	}
}

func TestNarrowLinkOvershootAtFirstResize(t *testing.T) {
	const modes = videoIndependent | videoResize | videoUltraHD | videoUltraHD60
	q := newVideoQuality()
	q.startConservatively()
	q.settingsFrame(0, 0, modes)
	now := time.Unix(100, 0)
	sample := func(value string) {
		now = now.Add(1100 * time.Millisecond)
		q.command("net/"+value, now)
	}
	// At 65 packets/s the first larger picture consumed all the spare
	// capacity. The second report was followed by ten seconds of silence.
	for _, value := range []string{"0/1/11/0/0/1000", "0/1/41/0/0/128", "0/1/79/0/0/122",
		"0/7/51/0/0/137", "0/7/7/0/0/123"} {
		sample(value)
	}
	if q.spatial.tier != 1 {
		t.Fatal("fixture did not reach the first resolution upgrade")
	}
	checkFloor := func() {
		t.Helper()
		_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
		_, size := q.resolutionFrame(videoFrameInfo{}, frameDuration)
		if size != 0 || rate != 0 || fps != 0 {
			t.Fatalf("narrow link overshoot at %v: size=%d fps=%d rate=%d", now, size, fps, rate)
		}
	}
	for i, severe := range []string{"415/2/165/32/0/581", "196/1/227/22/0/526"} {
		sample(severe)
		checkFloor()
		start := now
		for q.spatial.tier == 0 && now.Sub(start) < time.Minute {
			sample("0/1/12/0/0/135")
			if now.Sub(start) < []time.Duration{12 * time.Second, 35 * time.Second}[i] {
				checkFloor()
			}
		}
		if q.spatial.tier != 1 {
			t.Fatal("a sustained clean link never got another opportunity to improve")
		}
	}
	for range 25 {
		sample("0/1/12/0/0/135")
	}
	if q.spatial.tier != 2 || q.target < 2 || q.fpsTarget.tier < 2 {
		t.Fatal("did not restore detail and cadence after congestion cleared")
	}
}

func TestNarrowLinkBackoffNeedsRecentAutomaticProbeAndCorroboration(t *testing.T) {
	const modes = videoIndependent | videoResize | videoUltraHD | videoUltraHD60
	const severe = "net/415/2/165/32/0/581"
	for _, tc := range []struct {
		name, command, feedback string
		delay                   time.Duration
	}{
		{"late", "", severe, 5 * time.Second},
		{"moderate loss", "", "net/80/2/200/32/0/100", time.Second},
		{"few repairs", "", "net/415/2/165/2/0/100", time.Second},
		{"low buffer", "", "net/415/2/12/32/0/100", time.Second},
		{"manual size", "resolution/2", severe, time.Second},
		{"manual quality", "settings/2/a", severe, time.Second},
		{"manual fps", "settings/a/4", severe, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(100, 0)
			q := newVideoQuality()
			q.startConservatively()
			q.settingsFrame(0, 0, modes)
			q.command("net/0/4/20/0/0/100", now.Add(-time.Second))
			q.command("net/0/4/20/0/0/100", now)
			if q.spatial.tier != 1 {
				t.Fatal("missing automatic probe")
			}
			if tc.command != "" {
				q.command(tc.command, now)
			}
			q.command(tc.feedback, now.Add(tc.delay))
			if q.spatial.tier == 0 || !q.narrow.holdUntil.IsZero() {
				t.Fatal("an unrelated window or manual selection triggered backoff")
			}
		})
	}
}

func TestRecoverDetailBeforeRetryingLargeBitrate(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	q := newVideoQuality()
	q.settingsFrame(2, 2, modes)
	now := time.Unix(100, 0)
	q.command("settings/2/2", now)
	q.command("stalled/1", now)
	// The 6 -> 22 Mbps jump on a recovering QHD link can swamp a resize IDR.
	for i := 1; i <= 14; i++ {
		q.command("net/0/10/48/0/0", now.Add(time.Duration(i)*time.Second))
		_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
		_, size := q.resolutionFrame(videoFrameInfo{}, frameDuration)
		if rate != fps || (i <= 10 && rate > 1) || (i == 10 && size != 2) || (i == 14 && rate != 2) {
			t.Fatalf("window=%d rate=%d fps=%d size=%d", i, rate, fps, size)
		}
	}
}

func TestHighRefreshRescueAvoidsClearBitrateAtHalfCadence(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	q := newVideoQuality()
	now := time.Unix(100, 0)
	q.settingsFrame(2, 2, modes)
	q.command("resolution/2", now)
	q.command("settings/2/4", now)
	q.command("stalled/1", now)
	for _, want := range [][2]int{{1, 1}, {1, 2}, {2, 4}} {
		for range 4 {
			now = now.Add(time.Second)
			q.command("net/0/8/60/0/0", now)
		}
		_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
		if [2]int{rate, fps} != want {
			t.Fatalf("rescue applied rate=%d fps=%d, want %v", rate, fps, want)
		}
	}
}

func TestDecoderOverloadPreservesDetailBeforeFullRescue(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	q := newVideoQuality()
	now := time.Unix(100, 0)
	q.settingsFrame(2, 2, modes)
	q.command("resolution/2", now)
	q.command("settings/2/4", now)
	feed := func(value string) {
		now = now.Add(1100 * time.Millisecond)
		q.command(value, now)
	}
	check := func(wantRate, wantFPS int) {
		t.Helper()
		status, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
		if rate != wantRate || fps != wantFPS || !strings.HasPrefix(status, "quality/settings/2/4/") {
			t.Fatalf("selected %s effective %d/%d, want %d/%d", status, rate, fps, wantRate, wantFPS)
		}
	}
	// Replayed from an overloaded decoder displaying a lossless LAN stream.
	feed("net/0/2/51/5/323/1000")
	feed("net/0/2/65/0/821/1000")
	feed("stalled/1")
	check(2, 2)
	for range 12 {
		feed("net/0/4/42/0/0/485")
	}
	check(2, 2)
	for range 6 {
		feed("net/0/4/42/0/0/485")
	}
	check(2, 4)
	feed("net/0/2/51/0/323/1000")
	feed("net/0/2/65/0/821/1000")
	feed("stalled/1")
	check(2, 2)
	for range 5 {
		feed("net/0/4/42/0/0/485")
	}
	feed("stalled/1")
	check(0, 0) // Still unable to keep up at 30 FPS.
}

func TestCadenceRescueDiscountsTheTriggeringDecodeWindow(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	for _, network := range []bool{false, true} {
		q := newVideoQuality()
		now := time.Unix(100, 0)
		q.settingsFrame(2, 2, modes)
		q.command("resolution/2", now)
		q.command("settings/2/4", now)
		q.command("net/0/19/41/3/730/1000", now)
		q.command("net/0/19/32/0/612/1000", now.Add(1100*time.Millisecond))
		now = now.Add(2200 * time.Millisecond)
		q.command("stalled/1", now)
		// The receiver sends the sample that triggered the rescue right after
		// the request, before the first frame at 30 FPS can be displayed.
		first, next := "net/0/32/58/2/515/1000", "net/0/32/127/2/370/1000"
		if network {
			first, next = "net/90/98/88/30/480/1000", "net/70/99/122/28/410/980"
		}
		q.command(first, now.Add(time.Millisecond))
		q.command(next, now.Add(1100*time.Millisecond))
		_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
		if network {
			if rate != 1 || fps != 1 {
				t.Fatalf("network pressure was ignored: %d/%d", rate, fps)
			}
			continue
		}
		if rate != 2 || fps != 2 {
			t.Fatalf("a stale window reduced detail again: %d/%d", rate, fps)
		}
		q.command(next, now.Add(2200*time.Millisecond))
		_, rate, fps, _, _ = q.settingsFrame(2, 2, modes)
		if rate != 1 || fps != 1 {
			t.Fatalf("persistent overload did not back off: %d/%d", rate, fps)
		}
	}
}

func TestNetworkOrStaleFeedbackStillRescuesBitrate(t *testing.T) {
	for _, next := range []string{"net/86/25/55/28/700/985", "net/0/2/51/5/0/320", "resolution/2", "stale"} {
		q := newVideoQuality()
		now := time.Unix(100, 0)
		const modes = videoIndependent | videoResize | videoQuadHD
		q.settingsFrame(2, 2, modes)
		q.command("settings/2/4", now)
		for range 2 {
			now = now.Add(time.Second)
			q.command("net/0/2/65/0/821/1000", now)
		}
		if next == "stale" {
			now = now.Add(4 * time.Second)
		} else {
			now = now.Add(time.Second)
			q.command(next, now)
		}
		q.command("stalled/1", now)
		_, rate, fps, _, _ := q.settingsFrame(2, 2, modes)
		if rate != 0 || fps != 0 {
			t.Fatalf("failed to rescue after %s: %d/%d", next, rate, fps)
		}
	}
}

func TestRepeatedStallBacksOffBeforeRetryingHighRefresh(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	q := newVideoQuality()
	q.settingsFrame(2, 2, modes)
	now := time.Unix(100, 0)
	q.command("resolution/2", now)
	q.command("settings/2/4", now)
	q.command("stalled/1", now)
	for i := 1; i <= 65; i++ {
		now = now.Add(time.Second)
		q.command("net/0/4/40/0/0", now)
		if i == 20 {
			q.command("stalled/1", now)
		}
		_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
		switch {
		case i == 19 || i == 65:
			if rate != 2 || fps != 4 {
				t.Fatalf("high refresh failed to resume at %d: %d/%d", i, rate, fps)
			}
		case i >= 28 && i < 60:
			if rate != 1 || fps != 2 {
				t.Fatalf("repeated freeze recovery at %d: %d/%d", i, rate, fps)
			}
		}
	}
}

func TestRecoveryResizeDoesNotRaiseRescueCapOnSameFrame(t *testing.T) {
	const modes = videoIndependent | videoResize | videoQuadHD
	q := newVideoQuality()
	q.settingsFrame(2, 2, modes)
	now := time.Unix(100, 0)
	q.command("settings/2/2", now)
	q.command("stalled/1", now)
	// Replay the end of an emulator loss run. Four clean windows after
	// two repaired ones previously raised the size and rescue cap together.
	for _, nacks := range []int{7, 4, 0, 0, 0, 0} {
		now = now.Add(time.Second)
		q.command("net/0/4/30/"+strconv.Itoa(nacks)+"/0", now)
	}
	_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
	_, size := q.resolutionFrame(videoFrameInfo{}, frameDuration)
	if rate != 0 || fps != 0 || size != 1 {
		t.Fatalf("combined resize and bitrate recovery: rate=%d fps=%d size=%d", rate, fps, size)
	}
}

func TestIntermittentRepairsDoNotStrandOrInflateQuality(t *testing.T) {
	const modes = videoIndependent | videoResize | videoFullHD
	for _, interval := range []int{2, 5} {
		q := newVideoQuality()
		q.settingsFrame(2, 2, modes)
		for i := range 26 {
			sample := "net/0/55/46/0/0"
			if i < 10 {
				sample = "net/80/120/230/40/0"
			} else if (i-9)%interval == 0 {
				sample = "net/0/55/110/3/0"
			}
			q.command(sample, time.Unix(100+int64(i), 0))
		}
		_, rate, fps, _, _ := q.settingsFrame(0, 0, modes)
		if rate != fps || (interval == 2 && rate != 0) || (interval == 5 && rate == 0) {
			t.Fatalf("repair interval=%d rate=%d fps=%d", interval, rate, fps)
		}
	}
}

func TestSlowHighRefreshEncoderCanRecoverCadence(t *testing.T) {
	const modes = videoIndependent | videoResize | videoUltraHD | videoUltraHD60 | videoUltraHD120
	for _, mode := range []string{"a", "2"} {
		q := newVideoQuality()
		now := time.Unix(100, 0)
		q.settingsFrame(2, 2, modes)
		q.command("settings/2/3", now)
		q.command("resolution/"+mode, now)
		sample := func(frames int, gap time.Duration) int {
			var size int
			for range frames {
				_, size = q.resolutionFrame(videoFrameInfo{encoderTimed: true, gap: gap}, time.Second/120)
			}
			now = now.Add(time.Second)
			q.command("net/0/8/30/0/0", now)
			return size
		}
		for range 8 {
			if sample(4, 242*time.Millisecond) != 2 {
				t.Fatal("idle desktop was mistaken for a slow encoder")
			}
		}
		for range 5 {
			if sample(32, 23*time.Millisecond) != 2 {
				t.Fatal("resolution reduced before five overloaded windows")
			}
		}
		want := 1
		if mode == "2" {
			want = 2
		}
		for range 21 {
			if got := sample(120, 0); got != want {
				t.Fatalf("resolution %s selected %d, expected %d during hold", mode, got, want)
			}
		}
		for range 5 {
			sample(120, 0)
		}
		_, rate, fps, _, _ := q.settingsFrame(3, 2, modes)
		if sample(120, 0) != 2 || rate != 2 || fps != 3 {
			t.Fatal("failed to restore full size or changed manual selections")
		}
	}
}
func TestAtomicVideoProfile(t *testing.T) {
	const resize = videoIndependent | videoFullHD | videoResize
	now := time.Now()
	for _, modes := range []videoModes{resize, videoIndependent | videoFullHD, videoFullHD} {
		q := newVideoQuality()
		q.settingsFrame(2, 2, modes)
		for _, command := range []string{"profile", "profile/", "profile/4/4", "profile/4/5/0",
			"profile/3/4/0", "profile/4/4/3", "profile/4/4/0/", "profile/4,4,0", "profile/4/4/00"} {
			q.command(command, now)
			if q.revision != 0 || q.rateChoice != 'a' || q.fpsChoice != 'a' || q.resolution != 'a' {
				t.Fatalf("part of invalid profile %q applied", command)
			}
		}
		q.command("profile/4/4/1", now)
		if modes != resize {
			if q.revision != 0 || q.rateChoice != 'a' || q.fpsChoice != 'a' || q.resolution != 'a' {
				t.Fatal("profile requires the negotiated resize and independent settings")
			}
			continue
		}
		if q.revision != 1 || q.rateChoice != '4' || q.fpsChoice != '4' || q.resolution != '1' {
			t.Fatal("valid settings were not applied as one profile")
		}
		q.decoderOverruns = 2
		q.encoder.elapsed = time.Second
		q.command("profile/4/4/1", now)
		if q.decoderOverruns != 2 || q.encoder.elapsed != time.Second {
			t.Fatal("a duplicate profile erased active pressure")
		}
		q.command("profile/a/a/a", now)
		if q.rateChoice != 'a' || q.fpsChoice != 'a' || q.resolution != 'a' {
			t.Fatal("automatic profile not restored")
		}
	}
}

func TestEncoderNeverMixesProfiles(t *testing.T) {
	const modes = videoIndependent | videoFullHD | videoResize
	q := newVideoQuality()
	now := time.Now()
	full := videoFrameInfo{width: 1920, height: 1080, resolution: 2, encoderTimed: true}
	q.planEncoder(full, frameDuration, 8000, 2, 2, modes, 2, now)
	q.command("profile/4/4/2", now)
	start := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-start
		for i := 0; i < 5000; i++ {
			q.command("profile/1/0/0", now)
			q.command("profile/4/4/2", now)
		}
	}()
	close(start)
	defer func() { <-done }()
	for i := 0; i < 5000; i++ {
		p := q.planEncoder(full, frameDuration, 8000, 2, 2, modes, 2, now)
		high := p.rate == 4 && p.fps == 4 && p.size == 2
		low := p.rate == 1 && p.fps == 0 && p.size == 0
		if !high && !low {
			t.Fatalf("encoder saw intermediate selectors: %+v", p)
		}
		q.issuedResize(p.resize)
	}
}
