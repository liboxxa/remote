package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"testing"
	"time"
)

func TestPreviewIsSecondaryAndYieldsToMainPicture(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := time.Unix(12345, 0)
	q := newVideoQuality()
	q.settingsFrame(2, 2, videoIndependent|videoResize|videoFullHD)
	q.delivery = &deliveryMeter{updated: now, kbps: 25_000}
	q.command("net/0/22/10/0/0/100", now)
	d := &displayState{displays: readDisplays("DISPLAY1 0 0 1080 1920 1\nDISPLAY2 -1920 0 1920 1080 0"), ready: true,
		stopCapture: func() {}, pending: -1, client: &bufferedDisplay{}}
	s := &sessionRecovery{ctx: ctx, quality: q, display: d, supported: true, connected: true, lastReply: now, preview: &displayPreview{}}
	check := func(name string, want int) {
		t.Helper()
		if _, edge := s.previewDisplay(name, now); edge != want {
			t.Fatalf("unexpected edge %s %d want %d", name, edge, want)
		}
	}
	check("DISPLAY1", 0)
	check("DISPLAY3", 0)
	check("DISPLAY2", 896)
	q.lastInteraction.Store(now.UnixMilli())
	check("DISPLAY2", 480)
	s.suspended = now
	check("DISPLAY2", 0)
	s.suspended = time.Time{}
	d.pending = 1
	check("DISPLAY2", 0)
	d.pending = -1
	s.files = &sessionFiles{desktop: &desktopFiles{}, transfer: &fileTransfer{}}
	check("DISPLAY2", 0)
	s.files = nil
	s.restarting = true
	check("DISPLAY2", 0)
	s.restarting = false
	q.delivery.kbps = 4000
	check("DISPLAY2", 0)
	q.delivery.kbps = 25_000
	check("DISPLAY2", 480)
	now = now.Add(4 * time.Second)
	s.lastReply = now
	check("DISPLAY2", 0)
	q.command("net/0/22/10/0/0/100", now)
	check("DISPLAY2", 896)
	cancel()
	check("DISPLAY2", 0)
}

func TestPreviewSizeIsBounded(t *testing.T) {
	if encodePreview(nil) != nil || encodePreview(image.NewRGBA(image.Rect(0, 0, 1, 897))) != nil {
		t.Fatal("bad shape admitted")
	}
	p := image.NewRGBA(image.Rect(0, 0, 896, 896))
	rng := rand.New(rand.NewPCG(7, 19))
	for i := range p.Pix {
		p.Pix[i] = byte(rng.Uint32())
	}
	b := encodePreview(p)
	if len(b) > previewBlock*previewParts || len(b) < 160 {
		t.Fatal("unbounded JPEG", len(b))
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || config.Width != config.Height || config.Width > 448 {
		t.Fatal("invalid preview", err)
	}
}
