package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4/pkg/media"
)

func TestAudioRequiresSeparateApproval(t *testing.T) {
	for _, test := range []struct {
		command                   string
		enabled, accepted, shares bool
	}{
		{"allow abc12345", true, true, false},
		{"control abc12345", true, true, false},
		{"allow-audio abc12345", true, true, true},
		{"control-audio abc12345", true, true, true},
		{"allow-audio abc12345", false, false, false},
		{"control-audio 123abc45", true, false, false},
	} {
		commands := make(chan string, 1)
		commands <- test.command
		approval, allowed := approveSession(context.Background(), "test", "abc12345", true, test.enabled, commands)
		if allowed != test.accepted || approval.audio != test.shares {
			t.Errorf("%q (audio available %t): approved=%t audio=%t", test.command, test.enabled, allowed, approval.audio)
		}
	}
}

func TestAudioOfferMatchesOpus(t *testing.T) {
	offer := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"m=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=recvonly\r\na=rtpmap:111 opus/48000/2\r\n"
	if !acceptsSystemAudio(offer) {
		t.Fatal("Opus receiver was not recognized")
	}
	for _, invalid := range []string{
		strings.Replace(offer, "a=recvonly", "a=sendonly", 1),
		strings.Replace(offer, "opus/48000/2", "PCMU/8000", 1),
		strings.Replace(offer, "m=audio 9", "m=audio 0", 1),
	} {
		if acceptsSystemAudio(invalid) {
			t.Fatal("unexpected approval for incompatible audio offer")
		}
	}
}

func TestReadAudioFrame(t *testing.T) {
	packet := []byte{0xFC, 0xFF, 0xFE}
	framed := append([]byte{'R', 'M', 'O', '1', 3, 0}, packet...)
	calls := 0
	err := readAudio(bytes.NewReader(framed), func(sample media.Sample) error {
		calls++
		if !bytes.Equal(sample.Data, packet) || sample.Duration != 20*time.Millisecond {
			t.Fatalf("unexpected audio sample %#v", sample)
		}
		return nil
	})
	if calls != 1 || !errors.Is(err, io.EOF) {
		t.Fatalf("samples=%d err=%v", calls, err)
	}
	for _, broken := range []string{"xxxx", "RMO1\x00\x00", "RMO1\x00\x05", "RMO1\x03\x00\xFC"} {
		if err := readAudio(strings.NewReader(broken), func(media.Sample) error {
			t.Fatal("malformed audio frame was emitted")
			return nil
		}); err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("malformed frame returned %v", err)
		}
	}
}
