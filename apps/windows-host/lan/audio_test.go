package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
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
		var sources sessionSources
		if test.enabled {
			sources.audio = func(context.Context, func(media.Sample) error) error { return nil }
		}
		approval, allowed := approveSession(context.Background(), "test", "abc12345", true, sources, commands, nil)
		if allowed != test.accepted || approval.audio != test.shares {
			t.Errorf("%q (audio available %t): approved=%t audio=%t", test.command, test.enabled, allowed, approval.audio)
		}
	}
}

func TestAudioOfferMatchesOpus(t *testing.T) {
	offer := "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n" +
		"m=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=recvonly\r\na=rtpmap:111 opus/48000/2\r\n"
	if accepts, onDemand, route := acceptsSystemAudio(offer); !accepts || onDemand || route {
		t.Fatal("legacy Opus receiver was not recognized")
	}
	withControl := strings.Replace(offer, "m=audio", "a=x-romate-audio-control:1\r\nm=audio", 1)
	if accepts, onDemand, route := acceptsSystemAudio(withControl); !accepts || !onDemand || route {
		t.Fatal("on-demand Opus receiver was not recognized")
	}
	withRoute := strings.Replace(withControl, "m=audio", "a=x-romate-audio-route:1\r\nm=audio", 1)
	if accepts, onDemand, route := acceptsSystemAudio(withRoute); !accepts || !onDemand || !route {
		t.Fatal("routed Opus receiver was not recognized")
	}
	for _, invalid := range []string{
		strings.Replace(offer, "a=recvonly", "a=sendonly", 1),
		strings.Replace(offer, "opus/48000/2", "PCMU/8000", 1),
		strings.Replace(offer, "m=audio 9", "m=audio 0", 1),
	} {
		if accepts, _, _ := acceptsSystemAudio(invalid); accepts {
			t.Fatal("unexpected approval for incompatible audio offer")
		}
	}
}

func TestOnDemandAudioCapture(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started, stopped := make(chan struct{}, 8), make(chan struct{}, 8)
	messages := make(chan string, 16)
	audio := newSessionAudio(true, func(ctx context.Context) error {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return ctx.Err()
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		audio.run(ctx, func(message string) { messages <- message })
	}()
	wait := func(events <-chan struct{}, name string) {
		t.Helper()
		select {
		case <-events:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", name)
		}
	}
	message := func(want string) {
		t.Helper()
		select {
		case got := <-messages:
			if got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", want)
		}
	}
	message("audio/1")
	audio.command("on/01")
	if request, _ := audio.state(); request.enabled || request.sequence != 0 {
		t.Fatal("capture started without a valid request")
	}
	audio.command("on/1")
	wait(started, "capture start")
	audio.setPaused(true)
	wait(stopped, "network suspension")
	audio.setPaused(false)
	wait(started, "audio recovery with the existing enable request")
	audio.setPaused(true)
	wait(stopped, "a second network suspension")
	audio.command("off/2")
	message("audio/stopped/2")
	audio.setPaused(false)
	audio.command("on/1")
	if request, _ := audio.state(); request.enabled || request.sequence != 2 {
		t.Fatal("stale enable replaced the mute request")
	}
	audio.command("on/3")
	wait(started, "capture restart")
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("capture outlived its session")
	}
	select {
	case <-stopped:
	default:
		t.Fatal("session closed before capture stopped")
	}
}

func TestOpusMuteGapAdvancesTimestampWithoutPacketLoss(t *testing.T) {
	packetizer := rtp.NewPacketizer(1200, 0, 0, &codecs.OpusPayloader{}, rtp.NewFixedSequencer(41), opusCodec.ClockRate)
	var timestamps []uint32
	var sequences []uint16
	var markers []bool
	now := time.Unix(0, 0)
	capture := captureOpusPackets(packetizer, func(packet *rtp.Packet) error {
		timestamps = append(timestamps, packet.Timestamp)
		sequences = append(sequences, packet.SequenceNumber)
		markers = append(markers, packet.Marker)
		return nil
	}, func(_ context.Context, write func(media.Sample) error) error {
		for range 2 {
			if err := write(media.Sample{Data: []byte{0xFC, 0xFF, 0xFE}, Duration: opusFrameDuration}); err != nil {
				return err
			}
			now = now.Add(opusFrameDuration)
		}
		return nil
	}, func() time.Time { return now })
	if err := capture(context.Background()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if err := capture(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sequences, []uint16{41, 42, 43, 44}) || !slices.Equal(markers, []bool{true, false, true, false}) {
		t.Fatalf("RTP transitions sequences=%v markers=%v", sequences, markers)
	}
	if gap := timestamps[2] - timestamps[1]; gap != opusCodec.ClockRate+opusSamplesPerFrame {
		t.Fatalf("RTP timestamp gap=%d", gap)
	}
}

func TestAudioFailureAllowsNewRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	audio := newSessionAudio(true, func(context.Context) error { return errors.New("audio device unavailable") })
	messages := make(chan string, 4)
	go audio.run(ctx, func(message string) { messages <- message })
	requireMessage := func(want string) {
		t.Helper()
		select {
		case message := <-messages:
			if message != want {
				t.Fatalf("got %q, want %q", message, want)
			}
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %q", want)
		}
	}
	requireMessage("audio/1")
	audio.command("on/1")
	requireMessage("audio/failed/1")
	audio.setPaused(true)
	audio.setPaused(false)
	audio.command("on/1")
	audio.command("on/2")
	requireMessage("audio/failed/2")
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
