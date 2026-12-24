package main

import (
	"context"
	"log"
	"net"
	"sync"
	"sync/atomic"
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
	ready := make(chan *webrtc.DataChannel, 1)
	controls := make(chan *webrtc.DataChannel, 1)
	input := newRemoteInput(lifetime)
	recovery := &sessionRecovery{ctx: lifetime, stop: stop, input: input, restart: restart, report: report}
	if factory != nil {
		recovery.video = track
	}
	if sources.displays != nil {
		if displays := sources.displays(request); len(displays) != 0 {
			recovery.display = &displayState{displays: displays, list: sources.displays, pending: -1}
		}
	}
	var keyframe func(time.Time)
	if sources.encoder != nil {
		recovery.quality = newVideoQuality()
		recovery.quality.delivery = &link.delivery
		track.delivery = &link.delivery
		track.ctx = lifetime
		// ICE can nominate another pair without a full restart.
		if sctp := peer.SCTP(); sctp != nil && sctp.Transport() != nil && sctp.Transport().ICETransport() != nil {
			sctp.Transport().ICETransport().OnSelectedCandidatePairChange(func(*webrtc.ICECandidatePair) {
				recovery.quality.resetPathFeedback()
			})
		}
		keyframe = recovery.quality.requestKeyframe
	}
	if err := addSessionTrack(link, track, keyframe); err != nil {
		return "", nil, err
	}
	if sources.clipboard != nil {
		recovery.clipboard = &sessionClipboard{desktop: sources.clipboard, ctx: lifetime}
	}
	if sources.files != nil {
		recovery.files = &sessionFiles{desktop: sources.files, ctx: lifetime}
	}
	if accepts, onDemand, routing := acceptsSystemAudio(offerSDP); sources.audio != nil && accepts {
		audio, err := webrtc.NewTrackLocalStaticRTP(opusCodec, "system-audio", "romate")
		if err != nil {
			return "", nil, err
		}
		if err := addSessionTrack(link, audio, nil); err != nil {
			return "", nil, err
		}
		source := sources.audio
		routed := routing && factory != nil && sources.routedAudio != nil
		if routed {
			source = sources.routedAudio
		}
		recovery.audio = newSessionAudio(onDemand, captureOpus(audio, source))
		recovery.audio.routed = routed
	}
	peer.OnConnectionStateChange(recovery.state)
	videoModes := receiverVideoModes(offerSDP)
	bindSessionChannels(peer, stop, ready, controls, recovery, factory != nil, videoModes&videoEmbeddedCursor != 0)
	var firstVideo sync.Once
	writeVideo := func(sample media.Sample) (uint32, error) {
		stamp, err := track.write(sample)
		err = recovery.videoResult(err, time.Now())
		if err == nil {
			firstVideo.Do(func() { report.send(hostEvent{Type: "video-started"}) })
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
		var audioDone <-chan struct{}
		defer func() {
			stop()
			if recovery.clipboard != nil {
				recovery.clipboard.close()
			}
			if recovery.files != nil {
				recovery.files.close()
			}
			if err := input.close(); err != nil {
				log.Printf("Could not release all remote input: %v", err)
			}
			_ = peer.Close()
			if audioDone != nil {
				<-audioDone
			}
		}()
		timeout, cancel := context.WithTimeout(lifetime, 30*time.Second)
		defer cancel()
		var session *webrtc.DataChannel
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

		var channel *webrtc.DataChannel
		select {
		case <-timeout.Done():
			return
		case channel = <-controls:
		}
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
			return encoder(name)(modes, recovery.quality, status)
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

func addSessionTrack(peer *sessionPeer, track webrtc.TrackLocal, keyframe func(time.Time)) error {
	sender, err := peer.AddTrack(track)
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
	ready chan<- *webrtc.DataChannel, controls chan<- *webrtc.DataChannel, recovery *sessionRecovery, canControl, embeddedCursor bool) {
	var hasSession, hasHealth, hasInput, hasMotion, hasClipboard, hasFiles, hasCursor atomic.Bool
	peer.OnDataChannel(func(channel *webrtc.DataChannel) {
		reliable := channel.Ordered() && channel.MaxRetransmits() == nil && channel.MaxPacketLifeTime() == nil
		retransmits := channel.MaxRetransmits()
		unreliable := !channel.Ordered() && retransmits != nil && *retransmits == 0 &&
			channel.MaxPacketLifeTime() == nil
		switch channel.Label() {
		case sessionChannel:
			if reliable && hasSession.CompareAndSwap(false, true) {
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
				return
			}
		case healthChannel:
			if unreliable && hasHealth.CompareAndSwap(false, true) {
				channel.OnOpen(func() { recovery.attachPulse(channel) })
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if message.IsString && len(message.Data) <= 32 {
						recovery.pulseReply(string(message.Data), time.Now())
					}
				})
				return
			}
		case clipboardChannel:
			if recovery.clipboard != nil && reliable && hasClipboard.CompareAndSwap(false, true) {
				recovery.clipboard.bind(channel)
				return
			}
		case cursorChannel:
			if recovery.display != nil && unreliable && hasCursor.CompareAndSwap(false, true) {
				channel.OnOpen(func() { go recovery.publishCursor(channel) })
				return
			}
		case cursorShapeChannel:
			if !embeddedCursor && recovery.display != nil && reliable && recovery.cursorShape.CompareAndSwap(nil, channel) {
				return
			}
		case fileChannel:
			if recovery.files != nil && reliable && hasFiles.CompareAndSwap(false, true) {
				recovery.files.bind(channel)
				return
			}
		case inputChannel:
			if canControl && reliable && hasInput.CompareAndSwap(false, true) {
				channel.OnOpen(func() { controls <- channel })
				channel.OnClose(stop)
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if message.IsString {
						recovery.inputMessage(string(message.Data))
						return
					}
					if err := recovery.input.reliable(message.Data); err != nil {
						log.Printf("Remote keyboard or mouse stopped: %v", err)
						stop()
					}
				})
				return
			}
		case motionChannel:
			if canControl && unreliable && hasMotion.CompareAndSwap(false, true) {
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if !message.IsString {
						if err := recovery.input.motion(message.Data); err != nil {
							log.Printf("Remote pointer stopped: %v", err)
							stop()
						}
					}
				})
				return
			}
		}
		_ = channel.Close()
	})
}
