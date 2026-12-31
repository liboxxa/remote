package main

import (
	"context"
	"log"
	"net"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

const (
	sessionChannel = "romate-session/1"
	healthChannel  = "romate-health/1"
	inputChannel   = "romate-input/1"
	motionChannel  = "romate-motion/1"
)

// The unordered health channel carries probes (at most 22 bytes) and
// 25-byte picture receipts. A single in-flight heartbeat must not suppress
// the measurement. Never add a second picture receipt to the queue.
func sendPictureReceipt(channel controlStream, receipt string) {
	const maxProbe = len("probe/ffffffffffffffff")
	if channel.ReadyState() == webrtc.DataChannelStateOpen && channel.BufferedAmount() <= uint64(maxProbe) {
		_ = channel.SendText(receipt)
	}
}

func prepareSession(request, lifetime context.Context, stop context.CancelFunc, ip net.IP,
	sources sessionSources, offerSDP string, factory inputFactory, report hostEvents) (string, <-chan struct{}, error) {
	link := &sessionPeer{}
	peer, err := newLANPeer(ip, &link.delivery)
	if err != nil {
		return "", nil, err
	}
	link.PeerConnection = peer
	return prepareSessionWithPeer(request, lifetime, stop, link, sources, offerSDP, factory, nil, report)
}

func prepareSessionWithPeer(request, lifetime context.Context, stop context.CancelFunc, link *sessionPeer,
	sources sessionSources, offerSDP string, factory inputFactory, restart chan<- restartRequest,
	report hostEvents) (string, <-chan struct{}, error) {
	peer := link.PeerConnection
	negotiated := false
	defer func() {
		if !negotiated {
			_ = peer.Close()
		}
	}()
	track, err := newVideoTrack()
	if err != nil {
		return "", nil, err
	}
	ready := make(chan *routeStream, 1)
	controls := make(chan *routeStream, 1)
	input := newRemoteInput(lifetime)
	recovery := &sessionRecovery{ctx: lifetime, stop: stop, input: input, restart: restart, report: report}
	// Local UAC and confirmation must finish before we answer, send any
	// media, or attach an input channel. Never fall back on cancellation.
	var attended inputDevice
	if sources.adminCode != "" {
		if factory == nil || report == nil || !validAssistanceCode(sources.adminCode) {
			return "", nil, errAssistance
		}
		attended, err = prepareAttendedInput(request, lifetime, stop, sources.adminCode)
		if err != nil {
			return "", nil, errAssistance
		}
		defer func() {
			if !negotiated {
				attended.close()
			}
		}()
		recovery.admin = true
	}
	recovery.routes = newSessionRoutes(link, recovery, track, offerSDP)
	if factory != nil {
		recovery.video = track
	}
	if sources.displays != nil {
		if displays := sources.displays(request); len(displays) != 0 {
			recovery.display = &displayState{displays: displays, list: sources.displays, pending: -1}
			if len(displays) > 1 && sources.preview != nil {
				recovery.preview = &displayPreview{capture: sources.preview}
			}
		}
	}
	var keyframe func(time.Time)
	if sources.encoder != nil {
		recovery.quality = newVideoQuality()
		input.activity = &recovery.quality.lastInteraction
		recovery.quality.delivery = &link.delivery
		track.delivery = &link.delivery
		track.quality = recovery.quality
		track.ctx = lifetime
		// ICE can nominate another pair without a full restart.
		if sctp := peer.SCTP(); sctp != nil && sctp.Transport() != nil && sctp.Transport().ICETransport() != nil {
			sctp.Transport().ICETransport().OnSelectedCandidatePairChange(func(*webrtc.ICECandidatePair) {
				recovery.routes.changedPair(link)
			})
		}
		keyframe = recovery.quality.requestKeyframe
	}
	if err := recovery.routes.addSessionTrack(link, track, keyframe); err != nil {
		return "", nil, err
	}
	if sources.clipboard != nil {
		recovery.clipboard = &sessionClipboard{desktop: sources.clipboard, ctx: lifetime}
	}
	if sources.files != nil {
		recovery.files = &sessionFiles{desktop: sources.files, ctx: lifetime, quality: recovery.quality}
	}
	if accepts, onDemand, routing := acceptsSystemAudio(offerSDP); sources.audio != nil && accepts {
		audio, err := webrtc.NewTrackLocalStaticRTP(opusCodec, "system-audio", "remote")
		if err != nil {
			return "", nil, err
		}
		if err := recovery.routes.addSessionTrack(link, audio, nil); err != nil {
			return "", nil, err
		}
		source := sources.audio
		routed := routing && factory != nil && sources.routedAudio != nil
		if routed {
			source = sources.routedAudio
		}
		recovery.audio = newSessionAudio(onDemand, captureOpus(audio, source))
		recovery.routes.audio = audio
		recovery.audio.routed = routed
	}
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		recovery.routes.state(link, state)
	})
	videoModes := receiverVideoModes(offerSDP)
	if factory == nil || sources.encoder == nil {
		videoModes &^= videoCaptureClock
	}
	if videoModes&videoCaptureClock != 0 {
		input.captureClock = localInputTick
	}
	// A cold graphics adapter can block scheduling of both peers for
	// seconds. Finish that step before ICE starts checking candidate pairs.
	// The encoder cannot open the desktop until runCapture starts below.
	if q := recovery.quality; q != nil && recovery.display != nil && sources.prepareEncoder != nil {
		began := time.Now()
		sources.prepareEncoder(request, lifetime, q, videoModes, recovery.display.displays[0].name)
		defer func() {
			if !negotiated {
				q.discardPrepared()
			}
		}()
		if request.Err() != nil {
			return "", nil, request.Err()
		}
		if lifetime.Err() != nil {
			return "", nil, lifetime.Err()
		}
		report.send(q.preparationEvent(time.Since(began)))
	}
	bindSessionChannels(peer, stop, ready, controls, recovery, factory != nil, videoModes&videoEmbeddedCursor != 0)
	var firstVideo sync.Once
	writeVideo := func(sample media.Sample) (uint32, error) {
		stamp, err := track.write(sample)
		now := time.Now()
		err = recovery.videoResult(err, now)
		if err == nil {
			firstVideo.Do(func() { report.send(hostEvent{Type: "video-started"}) })
			if frame, ok := sample.Metadata.(videoFrameInfo); ok && input.pendingClick.Load() != nil {
				// Never wait for the recovery lock in the serial video writer.
				locked := recovery.mu.TryLock()
				receipt := input.pictureReceipt(frame.captureTick, stamp, locked, now)
				if locked {
					if p := recovery.pulse; receipt != "" && p != nil && recovery.connected && recovery.suspended.IsZero() {
						sendPictureReceipt(p, receipt)
					}
					recovery.mu.Unlock()
				}
			}
		}
		return stamp, err
	}
	answer, err := link.answer(request, offerSDP)
	if err != nil {
		return "", nil, err
	}
	if request.Err() != nil {
		return "", nil, request.Err()
	}

	negotiated = true
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		if attended != nil {
			input.start(attended)
		}
		var audioDone <-chan struct{}
		defer func() {
			stop()
			recovery.quality.discardPrepared()
			recovery.routes.close()
			if recovery.clipboard != nil {
				recovery.clipboard.close()
			}
			if recovery.files != nil {
				recovery.files.close()
			}
			if err := input.close(); err != nil {
				log.Printf("Could not release all remote input: %v", err)
			}
			if audioDone != nil {
				<-audioDone
			}
		}()
		timeout, cancel := context.WithTimeout(lifetime, 30*time.Second)
		defer cancel()
		var session *routeStream
		select {
		case <-timeout.Done():
			return
		case session = <-ready:
		}
		if lifetime.Err() != nil {
			return
		}
		if report != nil {
			defer startTrafficReport(peer, recovery)()
		}
		video := sources.video
		status := func(message string) bool {
			return session.ReadyState() == webrtc.DataChannelStateOpen && session.BufferedAmount() < 1024 &&
				session.SendText(message) == nil
		}
		if sources.rememberedAccess != "" && !offersSavedAccess(offerSDP) {
			status("remember/" + sources.rememberedAccess)
		}
		if sources.encoder != nil {
			if level := link.hevcBound.Load(); level < 153 {
				videoModes &^= videoHEVCLarge
				if level < 123 {
					videoModes &^= videoHEVCCap
				}
			}
			if level := link.av1Bound.Load(); level < 14 {
				videoModes &^= videoAV1Large
				if level < 9 {
					videoModes &^= videoAV1Cap
				}
			}
			if videoModes&videoIndependent != 0 && (videoModes&videoResize != 0 || limitedStartPath(peer)) {
				recovery.quality.startConservatively()
			}
			video = sources.encoder(videoModes, recovery.quality, status)
		}
		if recovery.audio != nil {
			done := make(chan struct{})
			audioDone = done
			go func() {
				defer close(done)
				recovery.audio.run(lifetime, func(message string) {
					if session.ReadyState() == webrtc.DataChannelStateOpen && session.BufferedAmount() < 1024 {
						_ = session.SendText(message)
					}
				})
			}()
		}

		if factory == nil {
			log.Print("Connected. Screen sharing is active. Type 'stop' to end.")
			recovery.sharing(false)
			runCapture(lifetime, video, sources.displayEncoder, videoModes, recovery, status, writeVideo, func() {}, report)
			return
		}

		var channel *routeStream
		select {
		case <-timeout.Done():
			return
		case channel = <-controls:
		}
		if attended == nil {
			device, err := factory(lifetime, stop)
			if err != nil {
				log.Printf("Remote input unavailable: %v", err)
				report.send(hostEvent{Type: "error", Text: err.Error()})
				return
			}
			input.start(device)
			if d, ok := device.(privacyProvider); ok && d.privacyScreen() != nil {
				go recovery.observePrivacy(d.privacyScreen())
			}
		}
		log.Print("Connected. Screen sharing is active. Remote keyboard and mouse approved. Type 'stop' to end.")
		recovery.sharing(true)
		var granted sync.Once
		runCapture(lifetime, video, sources.displayEncoder, videoModes, recovery, status, writeVideo,
			func() { granted.Do(func() { recovery.grant(channel) }) }, report)
	}()
	return answer, closed, nil
}

// The nominated pair is available once the session data channel opens.
func limitedStartPath(peer *webrtc.PeerConnection) bool {
	sctp := peer.SCTP()
	if sctp == nil || sctp.Transport() == nil || sctp.Transport().ICETransport() == nil {
		return false
	}
	pair, err := sctp.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		return false
	}
	remote := net.ParseIP(pair.Remote.Address)
	return pair.Local.Typ == webrtc.ICECandidateTypeRelay || pair.Remote.Typ == webrtc.ICECandidateTypeRelay ||
		(remote.IsGlobalUnicast() && !remote.IsPrivate())
}

func runCapture(ctx context.Context, source mediaSource, encoder func(string) videoEncoder, modes videoModes,
	recovery *sessionRecovery, status func(string) bool, write func(media.Sample) (uint32, error),
	firstFrame func(), report hostEvents) {
	if recovery.display != nil {
		err := recovery.playDisplays(ctx, func(name string) mediaSource {
			selected := modes
			recovery.mu.Lock()
			if recovery.display.colorWanted && modes&videoColorCap != 0 {
				selected |= videoColorActive
			} else if recovery.display.av1Wanted && modes&videoAV1Cap != 0 {
				selected |= videoAV1Active
			} else if recovery.display.hevcWanted && modes&videoHEVCCap != 0 {
				selected |= videoHEVCActive
			}
			recovery.mu.Unlock()
			return encoder(name)(selected, recovery.quality, status)
		}, write, firstFrame)
		reportVideoError(ctx, err, report)
		return
	}
	playSession(ctx, source, func(sample media.Sample) error {
		_, err := write(sample)
		if err == errSkipVideo {
			return nil
		}
		if err == nil {
			firstFrame()
		}
		return err
	}, report)
}

func (r *sessionRoutes) addSessionTrack(peer *sessionPeer, track webrtc.TrackLocal, keyframe func(time.Time)) error {
	sender, err := peer.AddTrack(routeTrack{track, r, peer})
	if err != nil {
		return err
	}
	ssrc := sender.GetParameters().Encodings[0].SSRC
	go func() {
		for {
			packets, _, err := sender.ReadRTCP()
			if err != nil {
				return
			}
			for _, packet := range packets {
				switch p := packet.(type) {
				case *rtcp.TransportLayerCC:
					if p.MediaSSRC == uint32(ssrc) {
						peer.delivery.feedback(p, time.Now())
					}
				case *rtcp.PictureLossIndication:
					if keyframe != nil && p.MediaSSRC == uint32(ssrc) {
						keyframe(time.Now())
					}
				}
			}
		}
	}()
	return nil
}

func playSession(ctx context.Context, source mediaSource, sample func(media.Sample) error, report hostEvents) {
	reportVideoError(ctx, source(ctx, sample), report)
}

func reportVideoError(ctx context.Context, err error, report hostEvents) {
	if err != nil && ctx.Err() == nil {
		log.Printf("Video stopped: %v", err)
		report.send(hostEvent{Type: "error", Text: err.Error()})
	}
}

func bindSessionChannels(peer *webrtc.PeerConnection, stop context.CancelFunc,
	ready chan<- *routeStream, controls chan<- *routeStream, recovery *sessionRecovery, canControl, embeddedCursor bool) {
	// sessionRoutes.bind serializes registration and rejects duplicate labels.
	recovery.routes.bind(peer, func(channel *routeStream, reliable, unreliable bool) bool {
		switch channel.label {
		case sessionChannel:
			if reliable {
				channel.OnOpen(func() {
					recovery.start()
					ready <- channel
				})
				channel.OnClose(stop)
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if message.IsString && len(message.Data) <= 48 {
						recovery.message(channel, string(message.Data), time.Now())
					}
				})
				return true
			}
		case previewChannel:
			if reliable && recovery.preview != nil {
				recovery.preview.bind(recovery, channel)
				return true
			}
		case healthChannel:
			if unreliable {
				channel.OnOpen(func() { recovery.attachPulse(channel) })
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if message.IsString && len(message.Data) <= 32 {
						recovery.pulseReply(string(message.Data), time.Now())
					}
				})
				return true
			}
		case clipboardChannel:
			if recovery.clipboard != nil && reliable {
				recovery.clipboard.bind(channel)
				return true
			}
		case cursorChannel:
			if recovery.display != nil && unreliable {
				channel.OnOpen(func() { go recovery.publishCursor(channel) })
				return true
			}
		case cursorShapeChannel:
			if !embeddedCursor && recovery.display != nil && reliable && recovery.cursorShape.CompareAndSwap(nil, channel) {
				return true
			}
		case fileChannel:
			if recovery.files != nil && reliable {
				recovery.files.bind(channel)
				return true
			}
		case inputChannel:
			if canControl && reliable {
				channel.OnOpen(func() { controls <- channel })
				channel.OnClose(stop)
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if message.IsString {
						recovery.inputMessage(string(message.Data))
						return
					}
					if err := recovery.input.reliable(message.Data); err != nil {
						if recovery.resyncInput(err) {
							return
						}
						log.Printf("Remote keyboard or mouse stopped: %v", err)
						stop()
					}
				})
				return true
			}
		case motionChannel:
			if canControl && unreliable {
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					// ack-probe/1 uses single-character text on this stream.
					// SCTP alone handles it. Never interpret a string as input.
					if !message.IsString {
						if err := recovery.input.motion(message.Data); err != nil {
							if recovery.resyncInput(err) {
								return
							}
							log.Printf("Remote pointer stopped: %v", err)
							stop()
						}
					}
				})
				return true
			}
		}
		return false
	})
}
