package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

var opusCodec = webrtc.RTPCodecCapability{
	MimeType:    webrtc.MimeTypeOpus,
	ClockRate:   48000,
	Channels:    2,
	SDPFmtpLine: "sprop-stereo=1",
}

func acceptsSystemAudio(raw string) bool {
	var offer sdp.SessionDescription
	if offer.UnmarshalString(raw) != nil {
		return false
	}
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
				return true
			}
		}
	}
	return false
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
		if err := write(media.Sample{Data: packet, Duration: 20 * time.Millisecond}); err != nil {
			return err
		}
	}
}
