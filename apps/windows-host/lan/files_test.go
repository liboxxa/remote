package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestFileTransferThroughReliableChannel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ip := net.IPv4(127, 0, 0, 1)
	host, err := newLANPeer(ip, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	events := make(chan hostEvent, 32)
	desktop := &desktopFiles{report: func(event hostEvent) { events <- event }}
	files := &sessionFiles{ctx: ctx, desktop: desktop}
	defer files.close()
	host.OnDataChannel(files.bind)
	files.start()
	guest, err := newLANPeer(ip, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	channel, err := guest.CreateDataChannel(fileChannel, nil)
	if err != nil {
		t.Fatal(err)
	}
	frames := make(chan webrtc.DataChannelMessage, 32)
	channel.OnMessage(func(message webrtc.DataChannelMessage) { frames <- message })
	offer, err := guest.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(guest)
	if err := guest.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	answer, err := answerPeer(ctx, host, guest.LocalDescription().SDP)
	if err != nil {
		t.Fatal(err)
	}
	if err := guest.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	nextFrame := func() webrtc.DataChannelMessage {
		t.Helper()
		select {
		case message := <-frames:
			return message
		case <-ctx.Done():
			t.Fatal("file frame timeout")
			return webrtc.DataChannelMessage{}
		}
	}
	nextSignal := func(op string) fileSignal {
		t.Helper()
		message := nextFrame()
		var signal fileSignal
		if !message.IsString || json.Unmarshal(message.Data, &signal) != nil || signal.Op != op {
			t.Fatalf("wanted %s, got %+v", op, signal)
		}
		return signal
	}
	send := func(signal fileSignal) {
		t.Helper()
		data, err := json.Marshal(signal)
		if err != nil {
			t.Fatal(err)
		}
		if err := channel.SendText(string(data)); err != nil {
			t.Fatal(err)
		}
	}
	event := func(kind string) hostEvent {
		t.Helper()
		for {
			select {
			case event := <-events:
				if event.Type == kind {
					return event
				}
				if event.Type != "file-progress" {
					t.Fatalf("waiting for %s, got %s", kind, event.Type)
				}
			case <-ctx.Done():
				t.Fatalf("missing event %s", kind)
			}
		}
	}
	epoch := nextSignal("ready").Epoch
	if !validFileID(epoch) || event("file-ready").Code != epoch {
		t.Fatal("inconsistent transfer epoch")
	}
	folder := t.TempDir()
	path := filepath.Join(folder, "测试.bin")
	payload := bytes.Repeat([]byte{0, 3, 17, 0xff}, 5348)
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	encode := func(path string) string { return base64.StdEncoding.EncodeToString([]byte(path)) }
	desktop.command("send " + epoch + " " + encode(path))
	outbound := nextSignal("offer")
	if outbound.Name != "测试.bin" || outbound.Size != int64(len(payload)) || outbound.ID != event("file-offered").Code {
		t.Fatal("outbound offer did not include the selected file")
	}
	send(fileSignal{Op: "accept", ID: outbound.ID})
	var delivered []byte
	for len(delivered) < len(payload) {
		message := nextFrame()
		if message.IsString || len(message.Data) <= fileIDSize || string(message.Data[:fileIDSize]) != outbound.ID {
			t.Fatal("invalid file chunk")
		}
		delivered = append(delivered, message.Data[fileIDSize:]...)
		if len(delivered)%fileWindow == 0 || len(delivered) == len(payload) {
			send(fileSignal{Op: "ack", ID: outbound.ID, Offset: int64(len(delivered))})
		}
	}
	if !bytes.Equal(delivered, payload) || nextSignal("finish").Digest != digest {
		t.Fatal("outbound bytes changed")
	}
	send(fileSignal{Op: "done", ID: outbound.ID})
	event("file-sent")

	// More than one receive round on the same channel covers abort, cleanup and a
	// destination created by another process after the initial approval.
	for _, scenario := range []string{"invalid-digest", "concurrent-target", "network-loss", "complete"} {
		desktop.mu.Lock()
		files.lastOffer = time.Time{}
		desktop.mu.Unlock()
		id := newFileID()
		target := filepath.Join(folder, scenario+".bin")
		send(fileSignal{Op: "offer", Epoch: epoch, ID: id, Name: "incoming.bin", Size: int64(len(payload))})
		event("file-request")
		desktop.command("accept " + id + " " + encode(target))
		nextSignal("accept")
		for start := 0; start < len(payload); start += fileChunk {
			end := min(start+fileChunk, len(payload))
			if err := channel.Send(append([]byte(id), payload[start:end]...)); err != nil {
				t.Fatal(err)
			}
			if end%fileWindow == 0 || end == len(payload) {
				if nextSignal("ack").Offset != int64(end) {
					t.Fatal("wrong acknowledgement")
				}
			}
		}
		switch scenario {
		case "invalid-digest":
			send(fileSignal{Op: "finish", ID: id, Digest: "invalid"})
			nextSignal("cancel")
			event("file-error")
		case "concurrent-target":
			if err := os.WriteFile(target, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			send(fileSignal{Op: "finish", ID: id, Digest: digest})
			nextSignal("cancel")
			event("file-error")
		case "network-loss":
			files.suspend(true)
			nextSignal("paused")
			event("file-unavailable")
			files.suspend(false)
			updated := nextSignal("ready").Epoch
			if updated == epoch || event("file-ready").Code != updated {
				t.Fatal("file transfers kept their old epoch after recovery")
			}
			epoch = updated
		case "complete":
			send(fileSignal{Op: "finish", ID: id, Digest: digest})
			nextSignal("done")
			event("file-saved")
		}
		got, err := os.ReadFile(target)
		switch scenario {
		case "complete":
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatal("received file did not match")
			}
		case "concurrent-target":
			if err != nil || string(got) != "untouched" {
				t.Fatal("the receiver overwrote an existing file")
			}
		default:
			if !os.IsNotExist(err) {
				t.Fatal("an incomplete transfer left a published file")
			}
		}
		if partials, _ := filepath.Glob(filepath.Join(folder, ".romate-*.part")); len(partials) != 0 {
			t.Fatal("the receiver retained partial files")
		}
	}
}

func TestFileNamesArePortableBasenames(t *testing.T) {
	for _, name := range []string{"../test.bin", "a\\b", "C:drive", "café\u202Eexe", "NUL.txt", "LPT¹.bin", ".", "..", "a."} {
		if safeFileName(name) {
			t.Errorf("accepted %q", name)
		}
	}
	if !safeFileName("资料 🧪.bin") {
		t.Fatal("rejected an ordinary Unicode filename")
	}
}
