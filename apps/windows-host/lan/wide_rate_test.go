package main

import (
	"strings"
	"testing"
	"time"
)

func TestWideRateRequiresExtensionAndLocalSupport(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"a=x-romate-video-settings:1\r\na=x-romate-resolution:1\r\na=x-romate-wide-rate:1\r\na=x-romate-uhd:1\r\n" +
		"m=video 9 UDP/TLS/RTP/SAVPF 102\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\n" +
		"a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f;max-recv-level=e033\r\n"
	if receiverVideoModes(offer)&videoWideRate == 0 {
		t.Fatal("missing rate extension")
	}
	for _, v := range []string{"wide-rate:1", "resolution:1", "video-settings:1", "uhd:1", "max-recv-level=e033"} {
		if receiverVideoModes(strings.Replace(offer, v, v+"0", 1))&videoWideRate != 0 {
			t.Fatal("missing capability", v)
		}
	}
	for _, tc := range []struct {
		m    videoModes
		want int
	}{
		{videoUltraHD, 36000},
		{videoUltraHD | videoWideRate, 150000},
		{videoQuadHD | videoWideRate, 240000},
		{videoQuadHD | videoWideRate | videoColorActive, 300000},
		{videoUltraHD | videoUltraHD60 | videoUltraHD120 | videoWideRate | videoColorActive, 500000},
	} {
		if got := (tc.m | videoIndependent | videoResize).maximumKbps(); got != tc.want {
			t.Fatalf("%d want %d", got, tc.want)
		}
	}
	for _, rate := range []int{26, 80, 81, 127, 128, 240, 300, 500} {
		raw := appendCeiling(nil, 11, rate)
		if len(raw) != 2 || raw[1]&128 == 0 || (int(raw[0])-1)*128+int(raw[1]&127) != rate {
			t.Fatal(rate, raw)
		}
	}
	for _, rate := range []int{0, -10, 501} {
		if got := appendCeiling(nil, 11, rate); len(got) != 1 || got[0] != 139 {
			t.Fatal("plain limit", got)
		}
	}
}

func TestWideRateBoundedByFeedbackAndIndependentChoices(t *testing.T) {
	now := time.Unix(1400, 0)
	q := newVideoQuality()
	m := videoIndependent | videoResize | videoUltraHD | videoUltraHD60 | videoUltraHD120 | videoWideRate | videoColorCap | videoColorActive
	q.delivery = &deliveryMeter{}
	q.settingsFrame(3, 3, m)
	q.command("settings/3/3", now)
	q.command("resolution/2", now)
	tick := func(report string) int {
		now = now.Add(time.Second)
		q.delivery.kbps, q.delivery.updated, q.delivery.fastReport = 700000, now, now
		q.command(report, now)
		return q.wideRate(m, 3, 3, 2, now)
	}
	const clean = "net/0/8/10/0/0/200"
	for range 4 {
		if tick(clean) != 0 {
			t.Fatal("unrequested high rate")
		}
	}
	q.command("limit/500000", now)
	q.command("limit/501000", now)
	if got := q.limitStatus(); got != "quality/limit/500000/500000" {
		t.Fatal(got)
	}
	if first := tick(clean); first <= 80 || first > 107 {
		t.Fatal("large initial jump", first)
	}
	for range 12 {
		tick(clean)
	}
	if got := q.wideRate(m, 3, 3, 2, now); got != 500 {
		t.Fatal("high ceiling", got)
	}
	if q.wideRate(m, 3, 2, 2, now) != 150 || q.wideRate(m, 3, 4, 2, now) != 300 ||
		q.wideRate(m, 3, 3, 0, now) != 0 || q.wideRate(m, 1, 3, 2, now) != 0 ||
		q.wideRate(m, 3, 3, 2, now.Add(3*time.Second)) != 0 {
		t.Fatal("extended rate exceeded cadence, size, selected tier or stale feedback")
	}
	if tick("net/4/9/85/4/0/300") != 0 {
		t.Fatal("kept wide rate on pressure")
	}
	for range 6 {
		tick(clean)
	}
	q.delivery.kbps = 500
	if q.wideRate(m, 3, 3, 2, now) != 0 {
		t.Fatal("unconfirmed capacity")
	}
	q.resetPathFeedback()
	if q.budget.wideKbps != 0 || !q.delivery.wideUntil.IsZero() {
		t.Fatal("wide flight credit crossed into a new path")
	}
	q.settingsFrame(3, 3, m&^videoColorActive)
	if got := q.limitStatus(); got != "quality/limit/240000/240000" {
		t.Fatal("inherited higher ceiling after color change", got)
	}
}
