package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

const (
	recoveryHello  = "recover/1"
	heartbeatEvery = time.Second
	heartbeatMiss  = 3 * time.Second
	recoveryLimit  = 20 * time.Second
)

type sessionRecovery struct {
	ctx          context.Context
	stop         context.CancelFunc
	input        *remoteInput
	admin        bool
	audio        *sessionAudio
	quality      *videoQuality
	video        *videoTrack
	display      *displayState
	preview      *displayPreview
	clipboard    *sessionClipboard
	files        *sessionFiles
	restart      chan<- restartRequest
	report       hostEvents
	peerRelay    atomic.Uint64
	videoBlocked atomic.Bool
	cursorShape  atomic.Pointer[routeStream]
	routes       *sessionRoutes

	mu            sync.Mutex
	connected     bool
	supported     bool
	cursorEpochs  bool
	pulse         controlStream
	healthControl controlStream
	controls      controlStream
	lastReply     time.Time
	suspended     time.Time
	probes        [3]heartbeatProbe
	sequence      uint64
	resumedProbe  uint64
	inputEpoch    uint32
	pendingSync   string
	handoffEcho   bool
	lastFocus     time.Time
	lastDrain     time.Time
	lastRefusal   time.Time
	restarting    bool
	pickerUntil   time.Time
}

type heartbeatProbe struct {
	value string
	sent  time.Time
}

func (s *sessionRecovery) attachPulse(channel controlStream) {
	s.mu.Lock()
	s.pulse = channel
	s.mu.Unlock()
}

func (s *sessionRecovery) start() {
	go func() {
		tick := time.NewTicker(heartbeatEvery)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
				// A delayed ticker carries its original deadline. Check the
				// real silence now and do not backdate the next fresh probe.
				s.tick(time.Now())
			}
		}
	}()
}

func (s *sessionRecovery) sharing(control bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.report.send(hostEvent{Type: "sharing", Control: control, Admin: control && s.admin, Audio: s.audio != nil, Clipboard: s.clipboard != nil, Files: s.files != nil})
	if s.clipboard != nil {
		s.clipboard.start()
	}
	if s.files != nil {
		s.files.start()
	}
	if !s.suspended.IsZero() {
		s.report.send(hostEvent{Type: "recovering"})
	}
}

func (s *sessionRecovery) state(state webrtc.PeerConnectionState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connected = state == webrtc.PeerConnectionStateConnected
	switch state {
	case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
		s.stop()
	case webrtc.PeerConnectionStateDisconnected:
		if !s.supported {
			s.stop()
		} else {
			s.pause(time.Now(), "ice-disconnected")
		}
	}
}

func (s *sessionRecovery) message(channel *routeStream, message string, now time.Time) {
	if value, ok := strings.CutPrefix(message, "traffic/relay/"); ok {
		if bytes, err := strconv.ParseUint(value, 10, 53); err == nil {
			s.peerRelay.Store(bytes)
		}
		return
	}
	if message == "pause" || strings.HasPrefix(message, "pause/") || strings.HasPrefix(message, "probe/") {
		s.pulseReply(message, now)
		return
	}
	if command, display := strings.CutPrefix(message, "display/"); display {
		s.displayMessage(channel, command, now)
		return
	}
	if command, audio := strings.CutPrefix(message, "audio/"); audio {
		if s.audio != nil {
			s.audio.command(command)
		}
		return
	}
	if command, quality := strings.CutPrefix(message, "quality/"); quality {
		if s.quality != nil && !s.inRecovery() {
			s.quality.command(command, now)
		}
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case message == "playout/fast" && s.video != nil:
		s.video.playoutMode.Store(playoutFast)
	case message == "playout/av" && s.video != nil:
		s.video.playoutMode.Store(playoutAudio)
	case message == "playout/auto" && s.video != nil:
		s.video.playoutMode.Store(playoutAuto)
	case message == "stop":
		s.stop()
	case message == recoveryHello:
		if !s.supported {
			s.supported, s.lastReply = true, now
			s.healthControl = channel
			s.send(channel, recoveryHello)
			s.send(channel, "recover/pause")
			s.send(channel, "recover/input")
			if s.quality != nil {
				s.send(channel, "quality/decode/1")
				s.send(channel, "quality/viewport/1")
				s.send(channel, "quality/repair/1")
				s.send(channel, "quality/profile/1")
			}
		}
	case message == "input/resync" && s.supported && s.controls != nil && s.pendingSync == "":
		// The receiver could not enqueue a press or release. Use the
		// independent session stream to fence the backlog on the input
		// stream, without tearing down audio, clipboard or file transfers.
		if !s.fenceInputLocked() {
			s.stop()
		}
	case message == "cursor/2":
		s.cursorEpochs = true
	case message == "handoff/1" && s.supported && s.routes != nil && s.routes.available:
		s.routes.negotiated.Store(true)
		s.send(channel, "handoff/1")
	case message == "restart/1" && s.restart != nil:
		s.restart <- restartRequest{channel: channel, recovery: s}
		s.restart = nil
	case message == "file-picker" && s.files != nil && s.supported && s.connected &&
		s.suspended.IsZero() && s.pickerUntil.IsZero():
		s.pickerUntil = now.Add(fileDecision)
	case message == "file-picker-end" && !s.pickerUntil.IsZero():
		s.pickerUntil = time.Time{}
		s.lastReply = now
	}
}

func (s *sessionRecovery) pulseReply(message string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.supported || message == "" {
		return
	}
	if message == "pause" {
		s.pause(now, "receiver-paused")
		return
	}
	if value, ok := strings.CutPrefix(message, "pause/"); ok {
		// The ordered channel may deliver a pre-outage pause after the
		// health channel already proved a new route. A pause at the exact
		// recovery boundary still describes a new outage and must release input.
		if seq, err := strconv.ParseUint(value, 16, 64); err == nil && len(value) <= 16 &&
			seq >= s.resumedProbe && seq <= s.sequence {
			s.pause(now, "receiver-paused")
		}
		return
	}
	for index, probe := range s.probes {
		if probe.value == message && !now.Before(probe.sent) && now.Sub(probe.sent) <= heartbeatMiss && !probe.sent.Before(s.suspended) {
			s.probes[index] = heartbeatProbe{}
			s.lastReply = now
			s.resume(probe.value)
			return
		}
	}
}

func (s *sessionRecovery) tick(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.display != nil && (!s.checkScale(now) || !s.checkColor(now)) {
		s.stop()
		return
	}
	if s.display != nil && !s.display.started.IsZero() && now.Sub(s.display.started) >= displaySwitchLimit {
		s.report.send(hostEvent{Type: "error", Text: "The selected display did not render before the switch timeout."})
		s.stop()
		return
	}
	if d := s.display; d != nil && len(d.outbox) > 0 {
		if !d.flush() {
			s.stop()
			return
		}
		s.finishPresentation()
	}
	if !s.supported {
		return
	}
	if !s.pickerUntil.IsZero() && !now.Before(s.pickerUntil) {
		s.stop()
		return
	}
	if s.pickerUntil.IsZero() && now.Sub(s.lastReply) >= heartbeatMiss {
		s.pause(now, "heartbeat-timeout")
	}
	if !s.suspended.IsZero() && now.Sub(s.suspended) >= recoveryLimit {
		log.Print("Network recovery window expired; sharing ended.")
		s.report.send(hostEvent{Type: "recovery-expired"})
		s.stop()
		return
	}
	if !s.restarting {
		s.challenge(now)
	}
}

func (s *sessionRecovery) nextProbe(now time.Time) heartbeatProbe {
	s.sequence++
	return heartbeatProbe{value: "probe/" + strconv.FormatUint(s.sequence, 16), sent: now}
}

// The session channel is ordered in each direction. Queue a fresh probe
// behind path/active so its echo can return directly behind path/ack.
// A missing ACK still leaves restarting set. Never let the unordered
// pulse outrun the receiver's switch to the new channel bindings.
func (s *sessionRecovery) challengeHandoff(now time.Time) {
	probe := s.nextProbe(now)
	if sendHeartbeat(s.healthControl, probe.value) {
		s.probes[s.sequence%uint64(len(s.probes))] = probe
	}
}

func (s *sessionRecovery) challenge(now time.Time) {
	// The last reply can arrive a few milliseconds after a tick. Testing
	// only for two full seconds of silence can then skip the one chance
	// to try the reliable stream before the three-second input fence.
	unanswered := s.probes[s.sequence%uint64(len(s.probes))].value != ""
	probe := s.nextProbe(now)
	sent := sendHeartbeat(s.pulse, probe.value)
	if !sent || unanswered || !s.suspended.IsZero() || now.Sub(s.lastReply) >= heartbeatMiss-heartbeatEvery {
		sent = sendHeartbeat(s.healthControl, probe.value) || sent
	}
	if sent {
		s.probes[s.sequence%uint64(len(s.probes))] = probe
	}
}

func sendHeartbeat(channel controlStream, probe string) bool {
	return channel != nil && channel.ReadyState() == webrtc.DataChannelStateOpen &&
		channel.BufferedAmount() < 256 && channel.SendText(probe) == nil
}

// pause and resume run under s.mu. The input receiver uses an independent lock.
func (s *sessionRecovery) pause(now time.Time, reason string) {
	// A further interruption invalidates even a matching early receipt.
	s.handoffEcho = false
	s.pendingSync = ""
	if !s.suspended.IsZero() {
		return
	}
	s.suspended = now
	// Revoke every outstanding challenge under the session lock. A new
	// exchange can complete within the same Windows clock tick as pause.
	s.probes = [3]heartbeatProbe{}
	s.pickerUntil = time.Time{}
	if s.clipboard != nil {
		s.clipboard.setSuspended(true)
	}
	if s.audio != nil {
		s.audio.setPaused(true)
	}
	if err := s.input.suspend(); err != nil {
		log.Printf("Could not suspend remote input: %v", err)
		s.stop()
		return
	}
	if s.files != nil {
		s.files.suspend(true)
	}
	if s.controls != nil && s.controls.ReadyState() == webrtc.DataChannelStateOpen &&
		s.controls.BufferedAmount() < 256 {
		_ = s.controls.SendText("paused")
	}
	log.Printf("Network interrupted; remote input suspended. Reason: %s", reason)
	s.report.send(hostEvent{Type: "recovering", Text: reason})
}

var errSkipVideo = errors.New("video route temporarily unavailable")

// A write can see the old pair disappear before Pion reports Disconnected.
// Keep draining capture but never count a failed send as a presented picture.
func (s *sessionRecovery) videoResult(err error, now time.Time) error {
	if err == nil {
		s.videoBlocked.Store(false)
		return nil
	}
	if !errors.Is(err, ice.ErrNoCandidatePairs) && !errors.Is(err, io.ErrClosedPipe) {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.supported || s.ctx.Err() != nil {
		return err
	}
	s.videoBlocked.Store(true)
	s.pause(now, "video-transport")
	return errSkipVideo
}

func (s *sessionRecovery) resume(probe string) {
	if s.suspended.IsZero() || s.restarting || s.videoBlocked.Load() || !s.connected || s.lastReply.Before(s.suspended) {
		return
	}
	// This is a previously issued, matched challenge, never an unsolicited ID.
	s.resumedProbe, _ = strconv.ParseUint(strings.TrimPrefix(probe, "probe/"), 16, 64)
	s.suspended = time.Time{}
	if s.quality != nil {
		s.quality.requestKeyframe(s.lastReply)
	}
	if s.audio != nil {
		s.audio.setPaused(false)
	}
	log.Print("Network recovered; sharing continues.")
	s.report.send(hostEvent{Type: "recovered"})
	if s.clipboard != nil {
		s.clipboard.setSuspended(false)
	}
	if s.files != nil {
		s.files.suspend(false)
	}
	if s.display == nil || s.display.started.IsZero() {
		if s.handoffEcho && s.pendingSync != "" {
			s.confirmInputSync()
		} else {
			// The heartbeat can overtake the ordered input reply. Fall
			// back to a new barrier rather than waiting on two channels.
			s.syncInput()
		}
	}
}

func (s *sessionRecovery) syncInput() {
	if s.controls != nil && s.prepareInputSync() {
		s.send(s.controls, s.pendingSync)
	}
}

func (s *sessionRecovery) prepareInputSync() bool {
	var bytes [4]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		s.stop()
		return false
	}
	s.handoffEcho = false
	s.inputEpoch = binary.LittleEndian.Uint32(bytes[:])
	s.pendingSync = fmt.Sprintf("sync/%08x", s.inputEpoch)
	return true
}

func (s *sessionRecovery) beginRestart() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restarting = true
	s.probes = [3]heartbeatProbe{}
	s.pause(time.Now(), "ice-restart")
	s.report.send(hostEvent{Type: "ice-restart"})
}

func (s *sessionRecovery) finishRestart() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.restarting = false
	if s.quality != nil {
		s.quality.resetPathFeedback()
		s.quality.startConservatively()
	}
	if s.supported {
		s.challenge(time.Now())
	}
	s.report.send(hostEvent{Type: "ice-restart-answer"})
}

func (s *sessionRecovery) grant(channel *routeStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.controls = channel
	if s.suspended.IsZero() && (s.display == nil || s.display.started.IsZero()) && s.input.enable() {
		s.announceInput()
	}
}

// SCTP may deliver a backlog of valid events together after a lost packet.
// Dropping just one event can strand a key or skip an epoch. Fence the whole
// backlog on the same ordered channel, keeping media and heartbeats live.
func (s *sessionRecovery) resyncInput(err error) bool {
	// Only the exact zero-delivery sentinel is recoverable here. A joined
	// error can also contain a partial press or failed cleanup.
	if err != errInputBurst && err != errInputRefused {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.fenceInputLocked() {
		return false
	}
	if err == errInputRefused && time.Since(s.lastRefusal) >= 5*time.Second {
		s.lastRefusal = time.Now()
		s.send(s.controls, "input/refused")
	}
	return true
}

func (s *sessionRecovery) fenceInputLocked() bool {
	if !s.supported || s.controls == nil || s.ctx.Err() != nil {
		return false
	}
	if err := s.input.suspend(); err != nil {
		return false
	}
	// An ongoing route or display transition owns the next sync.
	if s.suspended.IsZero() && s.pendingSync == "" && (s.display == nil || s.display.started.IsZero()) {
		s.syncInput()
	}
	return true
}

func (s *sessionRecovery) inputMessage(message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// This callback follows every earlier input on the same ordered
	// stream, under the live route gate. A receipt carries no user data
	// and does not mean a target application accepted an injected event.
	if id, ok := strings.CutPrefix(message, "drain/"); ok {
		if len(id) != 8 || !s.supported || s.routes == nil || !s.routes.negotiated.Load() ||
			s.controls == nil || !s.connected || !s.suspended.IsZero() || s.pendingSync != "" ||
			(s.display != nil && !s.display.started.IsZero()) || time.Since(s.lastDrain) < 100*time.Millisecond {
			return
		}
		if _, err := strconv.ParseUint(id, 16, 32); err != nil {
			return
		}
		s.lastDrain = time.Now()
		if s.controls.BufferedAmount() < 8192 {
			// The old route may disappear while a new one is warming.
			// Losing this hint must not stop the session.
			_ = s.controls.SendText(message)
		}
		return
	}
	if strings.HasPrefix(message, "privacy/") {
		if s.controls == nil || !s.connected || !s.suspended.IsZero() || s.pendingSync != "" {
			return
		}
		if p := s.input.privacy(); p != nil {
			switch message {
			case "privacy/on", "privacy/off":
				p.request(message == "privacy/on")
			case "privacy/query":
				if p.limit.Allow() {
					s.send(s.controls, "privacy/"+p.status())
				}
			}
		}
		return
	}
	if id, requested := strings.CutPrefix(message, "focus/"); requested {
		s.checkEditableFocus(id)
		return
	}
	if !s.supported || !strings.HasPrefix(message, "sync/") {
		s.stop()
		return
	}
	if s.pendingSync == "" || message != s.pendingSync || !s.connected {
		return
	}
	if !s.suspended.IsZero() {
		// Only promote sets an input challenge during suspension.
		// Save the proof, but leave the input device disabled.
		s.handoffEcho = true
		return
	}
	s.confirmInputSync()
}

func (s *sessionRecovery) confirmInputSync() {
	s.handoffEcho = false
	s.pendingSync = ""
	if s.input.resumeAt(s.inputEpoch) && s.controls != nil {
		s.announceInput()
	}
}

func (s *sessionRecovery) announceInput() {
	s.send(s.controls, "motion-end/1")
	s.send(s.controls, "ack-probe/1")
	s.send(s.controls, "tap/1")
	if s.input.captureClock != nil {
		s.send(s.controls, "picture/1")
	}
	if s.routes != nil && s.routes.available {
		s.send(s.controls, "drain/1")
	}
	if s.input.shortcuts() {
		s.send(s.controls, "shortcuts/1")
	}
	if probe, _ := s.input.focusProbe(); probe != nil {
		s.send(s.controls, "focus/1")
	}
	s.send(s.controls, "enabled")
	if p := s.input.privacy(); p != nil {
		s.send(s.controls, "privacy/"+p.status())
	}
}

// The input-channel handler holds the session lock. The provider query runs outside it.
func (s *sessionRecovery) checkEditableFocus(id string) {
	if len(id) != 8 || s.controls == nil || !s.connected || !s.suspended.IsZero() ||
		time.Since(s.lastFocus) < time.Second {
		return
	}
	if _, err := strconv.ParseUint(id, 16, 32); err != nil {
		return
	}
	probe, epoch := s.input.focusProbe()
	if probe == nil {
		return
	}
	channel := s.controls
	s.lastFocus = time.Now()
	go func() {
		query, cancel := context.WithTimeout(s.ctx, 950*time.Millisecond)
		defer cancel()
		delay := time.NewTimer(70 * time.Millisecond)
		defer delay.Stop()
		select {
		case <-query.Done():
			return
		case <-delay.C:
		}
		if !probe(query) || query.Err() != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if current, cursor := s.input.focusProbe(); current != nil && cursor == epoch && s.controls == channel {
			s.send(channel, "focus/"+id)
		}
	}()
}

func (s *sessionRecovery) inRecovery() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.suspended.IsZero()
}

func (s *sessionRecovery) send(channel controlStream, message string) {
	if err := channel.SendText(message); err != nil {
		s.stop()
	}
}
