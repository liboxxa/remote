package main

import (
	"context"
	"testing"

	"github.com/pion/webrtc/v4"
)

type testPrivacyInput struct {
	testInput
	screen *privacyControl
}

func (d *testPrivacyInput) privacyScreen() *privacyControl { return d.screen }

func TestPrivacyRequiresLiveInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := newRemoteInput(ctx)
	p := newPrivacyControl(true)
	s := &sessionRecovery{ctx: ctx, input: r, connected: true}
	s.inputMessage("privacy/on")
	r.start(&testPrivacyInput{screen: p})
	s.controls = &webrtc.DataChannel{}
	s.inputMessage("privacy/on")
	if p.want.Load() != 0 || r.privacy() != nil {
		t.Fatal("unapproved input reached the privacy screen")
	}
	if !r.enable() || r.privacy() != p {
		t.Fatal("screen not attached to authorized input")
	}
	s.pendingSync = "sync/00000002"
	s.inputMessage("privacy/on")
	s.pendingSync = ""
	s.connected = false
	s.inputMessage("privacy/on")
	s.connected = true
	s.inputMessage("privacy/on/extra")
	if p.want.Load() != 0 {
		t.Fatal("accepted stale or invalid privacy request")
	}
	s.inputMessage("privacy/on")
	if p.want.Load() != privacyOpen || p.status() != "off" {
		t.Fatal("expected a request without premature confirmation")
	}
	for range 10 {
		s.inputMessage("privacy/on")
	}
	s.inputMessage("privacy/off")
	if p.want.Load() != privacyClose {
		t.Fatal("rate limiting prevented release")
	}
	p.want.Store(privacyOpen)
	if err := r.suspend(); err != nil || p.want.Load() != 0 {
		t.Fatal("suspension failed to cancel pending privacy request")
	}
	p.state.Store("on")
	if !r.resumeAt(9) || r.suspend() != nil || p.want.Load() != 0 || p.status() != "on" {
		t.Fatal("an automatic resolution change must not uncover the desktop")
	}
	if !r.resumeAt(10) {
		t.Fatal("input did not resume")
	}
	cancel()
	if r.privacy() != nil {
		t.Fatal("cancelled session still has access")
	}
}
