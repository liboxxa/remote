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
