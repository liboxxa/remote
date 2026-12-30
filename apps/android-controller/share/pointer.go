package main

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

// A suggestion is a single visual point. It never enters an input device.
// Only the projecting phone can open this gate, once per viewer.
type sharePointer struct {
	mu        sync.Mutex
	enabled   bool
	withdrawn bool
	after     uint64
	point     uint64
	arrived   time.Time
}

func (m *sharePointer) allow(seq uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.enabled || m.withdrawn || seq == 0 {
		return false
	}
	m.enabled, m.after = true, seq
	return true
}

func (m *sharePointer) revoke() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled, m.withdrawn, m.point = false, true, 0
}

// The ordered stream must first echo a heartbeat sent after consent.
// Reject points queued through a long outage or a suspended projection.
func (m *sharePointer) offer(message string, sent, echo uint64, now time.Time) {
	body, ok := strings.CutPrefix(message, "point/")
	if !ok {
		return
	}
	raw, xy, ok := strings.Cut(body, "/")
	if !ok || len(xy) != 8 || len(raw) > 16 {
		return
	}
	seq, err := strconv.ParseUint(raw, 16, 64)
	if err != nil || seq != echo || seq > sent || sent-seq > 1 || raw != strconv.FormatUint(seq, 16) {
		return
	}
	pos, err := strconv.ParseUint(xy, 16, 32)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.enabled || seq <= m.after || now.Sub(m.arrived) < 350*time.Millisecond {
		return
	}
	// Offset by one, reserving zero for "no point" even at the top left.
	m.point, m.arrived = pos+1, now
}

func (m *sharePointer) take(now time.Time) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.point
	m.point = 0
	if !m.enabled || now.Before(m.arrived) || now.Sub(m.arrived) > 400*time.Millisecond {
		return 0
	}
	return p
}

func (s *share) setPointer(enabled bool) bool {
	if !enabled {
		s.pointer.revoke()
		if s.verified.Load() && s.viewer != nil {
			_ = s.viewer.SendText("point/revoked")
		}
		return true
	}
	if s.status() <= 0 || s.viewer == nil || !s.pointer.allow(s.probe.Load()) {
		return false
	}
	if s.viewer.SendText("point/1") != nil {
		s.pointer.revoke()
		return false
	}
	return true
}
