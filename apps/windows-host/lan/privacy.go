package main

import (
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

// Only the interactive Windows input device owns a screen. The window
// thread is the sole writer of the acknowledged state. A pending request
// is a desired state, never a toggle, and cannot outlive this device.
type privacyControl struct {
	want    atomic.Int32
	state   atomic.Value
	changed chan struct{}
	limit   *rate.Limiter
}

const (
	privacyOpen  = 1
	privacyClose = -1
)

func newPrivacyControl(supported bool) *privacyControl {
	p := &privacyControl{changed: make(chan struct{}, 1), limit: rate.NewLimiter(rate.Every(400*time.Millisecond), 3)}
	if supported {
		p.state.Store("off")
	} else {
		p.state.Store("unavailable")
	}
	return p
}

func (p *privacyControl) status() string { return p.state.Load().(string) }

func (p *privacyControl) report(state string) {
	p.state.Store(state)
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

func (p *privacyControl) request(on bool) {
	// A local exit is final for this session. A close always takes priority
	// over a queued open, even when the rate budget has been spent.
	if !on && (p.want.Load() == privacyOpen || p.status() == "on") {
		p.want.Store(privacyClose)
		return
	}
	if !p.limit.Allow() {
		return
	}
	if on {
		p.want.CompareAndSwap(0, privacyOpen)
	} else {
		p.want.Store(privacyClose)
	}
}

type privacyProvider interface{ privacyScreen() *privacyControl }

func (r *remoteInput) privacy() *privacyControl {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.device.(privacyProvider); ok && r.enabled && r.ctx.Err() == nil {
		return d.privacyScreen()
	}
	return nil
}

func (s *sessionRecovery) observePrivacy(p *privacyControl) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-p.changed:
			s.mu.Lock()
			if s.controls != nil && s.input.privacy() == p {
				s.send(s.controls, "privacy/"+p.status())
			}
			s.mu.Unlock()
		}
	}
}
