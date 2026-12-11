package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

const (
	opusFrameDuration     = 20 * time.Millisecond
	opusSamplesPerFrame   = 960
	audioControlAttribute = "x-romate-audio-control"
)

var opusCodec = webrtc.RTPCodecCapability{
	MimeType:    webrtc.MimeTypeOpus,
	ClockRate:   48000,
	Channels:    2,
	SDPFmtpLine: "sprop-stereo=1",
}

func acceptsSystemAudio(raw string) (accepts, onDemand, routing bool) {
	var offer sdp.SessionDescription
	if offer.UnmarshalString(raw) != nil {
		return false, false, false
	}
	controlVersion, _ := offer.Attribute(audioControlAttribute)
	routeVersion, _ := offer.Attribute("x-romate-audio-route")
	for _, stream := range offer.MediaDescriptions {
		if stream.MediaName.Media != "audio" || stream.MediaName.Port.Value == 0 {
			continue
		}
		if _, receives := stream.Attribute("recvonly"); !receives {
			continue
		}
		for _, attribute := range stream.Attributes {
			if attribute.Key != "rtpmap" {
				continue
			}
			fields := strings.Fields(attribute.Value)
			if len(fields) == 2 && slices.Contains(stream.MediaName.Formats, fields[0]) &&
				strings.EqualFold(fields[1], "opus/48000/2") {
				return true, controlVersion == "1", controlVersion == "1" && routeVersion == "1"
			}
		}
	}
	return false, false, false
}

func readAudio(input io.Reader, write func(media.Sample) error) error {
	var header [4]byte
	if _, err := io.ReadFull(input, header[:]); err != nil {
		return fmt.Errorf("read audio header: %w", err)
	}
	if string(header[:]) != "RMO1" {
		return errors.New("invalid audio header")
	}
	var length [2]byte
	for {
		if _, err := io.ReadFull(input, length[:]); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint16(length[:])
		if size == 0 || size > 1275 {
			return errors.New("invalid Opus packet length")
		}
		packet := make([]byte, size)
		if _, err := io.ReadFull(input, packet); err != nil {
			return fmt.Errorf("read Opus packet: %w", err)
		}
		if err := write(media.Sample{Data: packet, Duration: opusFrameDuration}); err != nil {
			return err
		}
	}
}

type audioRequest struct {
	sequence uint32
	enabled  bool
}

type sessionAudio struct {
	onDemand bool
	routed   bool
	capture  func(context.Context) error
	wake     chan struct{}

	mu      sync.Mutex
	request audioRequest
	paused  bool
}

func newSessionAudio(onDemand bool, capture func(context.Context) error) *sessionAudio {
	return &sessionAudio{onDemand: onDemand, capture: capture, wake: make(chan struct{}, 1),
		request: audioRequest{enabled: !onDemand}}
}

func (a *sessionAudio) command(message string) {
	if !a.onDemand {
		return
	}
	command, value, ok := strings.Cut(message, "/")
	if !ok || (command != "on" && command != "off") {
		return
	}
	sequence, err := strconv.ParseUint(value, 10, 32)
	if err != nil || sequence == 0 || strconv.FormatUint(sequence, 10) != value {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if uint32(sequence) > a.request.sequence {
		a.request = audioRequest{uint32(sequence), command == "on"}
		a.changed()
	}
}

func (a *sessionAudio) setPaused(paused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.paused != paused {
		a.paused = paused
		a.changed()
	}
}

func (a *sessionAudio) changed() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *sessionAudio) state() (audioRequest, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.request, a.paused
}

func (a *sessionAudio) run(ctx context.Context, send func(string)) {
	if a.onDemand {
		send("audio/1")
		if a.routed {
			send("audio/route/1")
		}
	}
	var active <-chan error
	var cancel context.CancelFunc
	var failed bool
	var activeRequest, failedRequest, stoppedRequest uint32
	defer func() {
		if cancel != nil {
			cancel()
		}
		if active != nil {
			<-active
		}
	}()
	for ctx.Err() == nil {
		request, paused := a.state()
		wantsCapture := request.enabled && !paused && (!failed || failedRequest != request.sequence)
		switch {
		case active == nil && wantsCapture:
			captureContext, stopCapture := context.WithCancel(ctx)
			finished := make(chan error, 1)
			active = finished
			activeRequest = request.sequence
			cancel = stopCapture
			go func() {
				defer stopCapture()
				finished <- a.capture(captureContext)
			}()
		case cancel != nil && !wantsCapture:
			cancel()
			cancel = nil
		case active == nil && !request.enabled && request.sequence > stoppedRequest:
			stoppedRequest = request.sequence
			send(fmt.Sprintf("audio/stopped/%d", stoppedRequest))
		}
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
		case err := <-active:
			active = nil
			if cancel != nil {
				cancel()
				cancel = nil
				failed, failedRequest = true, activeRequest
				if ctx.Err() == nil {
					log.Printf("System audio stopped: %v", err)
					if a.onDemand {
						send(fmt.Sprintf("audio/failed/%d", failedRequest))
					}
				}
			}
		}
	}
}

// The packetizer survives capture restarts. A mute gap advances the media clock
// while RTP sequence numbers still advance only for transmitted packets.
func captureOpus(track *webrtc.TrackLocalStaticRTP, source mediaSource) func(context.Context) error {
	packetizer := rtp.NewPacketizer(1200, 0, 0, &codecs.OpusPayloader{}, rtp.NewRandomSequencer(), opusCodec.ClockRate)
	return captureOpusPackets(packetizer, track.WriteRTP, source, time.Now)
}

func captureOpusPackets(packetizer rtp.Packetizer, write func(*rtp.Packet) error, source mediaSource,
	now func() time.Time) func(context.Context) error {
	var lastSample time.Time
	return func(ctx context.Context) error {
		first := true
		defer func() {
			if !first {
				log.Print("Windows system audio sharing stopped.")
			}
		}()
		return source(ctx, func(sample media.Sample) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			instant := now()
			if first && !lastSample.IsZero() {
				if missed := instant.Sub(lastSample)/opusFrameDuration - 1; missed > 0 {
					packetizer.SkipSamples(uint32(missed) * opusSamplesPerFrame)
				}
			}
			packets := packetizer.Packetize(sample.Data, opusSamplesPerFrame)
			for _, packet := range packets {
				packet.Marker = first
				if err := write(packet); err != nil {
					return err
				}
			}
			if first {
				log.Print("Windows system audio sharing is active.")
			}
			first, lastSample = false, instant
			return nil
		})
	}
}
