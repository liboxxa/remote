package main

import (
	"context"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

const (
	sessionChannel = "romate-session/1"
	inputChannel   = "romate-input/1"
	motionChannel  = "romate-motion/1"
)

func prepareSession(request, lifetime context.Context, stop context.CancelFunc, ip net.IP,
	source videoSource, offerSDP string, factory inputFactory) (string, <-chan struct{}, error) {
	peer, err := newLANPeer(ip)
	if err != nil {
		return "", nil, err
	}
	return prepareSessionWithPeer(request, lifetime, stop, peer, source, offerSDP, factory)
}

func prepareSessionWithPeer(request, lifetime context.Context, stop context.CancelFunc, peer *webrtc.PeerConnection,
	source videoSource, offerSDP string, factory inputFactory) (string, <-chan struct{}, error) {
	negotiated := false
	defer func() {
		if !negotiated {
			_ = peer.Close()
		}
	}()
	track, err := webrtc.NewTrackLocalStaticSample(h264Codec, "screen", "romate")
	if err != nil {
		return "", nil, err
	}
	sender, err := peer.AddTrack(track)
	if err != nil {
		return "", nil, err
	}
	go func() {
		for {
			if _, _, err := sender.ReadRTCP(); err != nil {
				return
			}
		}
	}()
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateDisconnected || state == webrtc.PeerConnectionStateFailed {
			stop()
		}
	})

	ready := make(chan struct{})
	controls := make(chan *webrtc.DataChannel, 1)
	input := newRemoteInput(lifetime)
	bindSessionChannels(peer, stop, ready, controls, input, factory != nil)
	answer, err := answerPeer(request, peer, offerSDP)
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
		defer peer.Close()
		defer func() {
			stop()
			if err := input.close(); err != nil {
				log.Printf("Could not release all remote input: %v", err)
			}
		}()
		timeout, cancel := context.WithTimeout(lifetime, 15*time.Second)
		defer cancel()
		select {
		case <-timeout.Done():
			return
		case <-ready:
		}
		if lifetime.Err() != nil {
			return
		}

		if factory == nil {
			log.Print("Connected. Screen sharing is active. Type 'stop' to end.")
			playSession(lifetime, source, track.WriteSample)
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
			return
		}
		input.start(device)
		log.Print("Connected. Screen sharing is active. Remote keyboard and mouse approved. Type 'stop' to end.")
		var granted sync.Once
		playSession(lifetime, source, func(sample media.Sample) error {
			if err := track.WriteSample(sample); err != nil {
				return err
			}
			var notifyErr error
			granted.Do(func() {
				if input.enable() {
					notifyErr = channel.SendText("enabled")
				}
			})
			return notifyErr
		})
	}()
	return answer, closed, nil
}

func playSession(ctx context.Context, source videoSource, sample func(media.Sample) error) {
	if err := source(ctx, sample); err != nil && ctx.Err() == nil {
		log.Printf("Video stopped: %v", err)
	}
}

func bindSessionChannels(peer *webrtc.PeerConnection, stop context.CancelFunc,
	ready chan<- struct{}, controls chan<- *webrtc.DataChannel, input *remoteInput, canControl bool) {
	var hasSession, hasInput, hasMotion atomic.Bool
	peer.OnDataChannel(func(channel *webrtc.DataChannel) {
		reliable := channel.Ordered() && channel.MaxRetransmits() == nil && channel.MaxPacketLifeTime() == nil
		switch channel.Label() {
		case sessionChannel:
			if reliable && hasSession.CompareAndSwap(false, true) {
				channel.OnOpen(func() { close(ready) })
				channel.OnClose(stop)
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if message.IsString && string(message.Data) == "stop" {
						stop()
					}
				})
				return
			}
		case inputChannel:
			if canControl && reliable && hasInput.CompareAndSwap(false, true) {
				channel.OnOpen(func() { controls <- channel })
				channel.OnClose(stop)
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if message.IsString {
						stop()
						return
					}
					if err := input.reliable(message.Data); err != nil {
						log.Printf("Remote keyboard or mouse stopped: %v", err)
						stop()
					}
				})
				return
			}
		case motionChannel:
			retransmits := channel.MaxRetransmits()
			if canControl && !channel.Ordered() && retransmits != nil && *retransmits == 0 &&
				channel.MaxPacketLifeTime() == nil && hasMotion.CompareAndSwap(false, true) {
				channel.OnMessage(func(message webrtc.DataChannelMessage) {
					if !message.IsString {
						if err := input.motion(message.Data); err != nil {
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
