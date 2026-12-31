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
	routes := newSessionRoutes(&sessionPeer{PeerConnection: host}, &sessionRecovery{ctx: ctx}, nil, "")
	routes.bind(host, func(stream *routeStream, reliable, _ bool) bool {
		if !reliable || stream.label != fileChannel {
			return false
		}
		files.bind(stream)
		return true
	})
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

	// Default peers retain a single block. After an explicit echo of the
	// current grant, four blocks can leave before any reply, never five.
	send(fileSignal{Op: "options", Epoch: epoch, Version: 2})
	event("file-expanded")
	extended := bytes.Repeat([]byte{77}, fileWindow*fileInFlight+1)
	if err := os.WriteFile(path, extended, 0600); err != nil {
		t.Fatal(err)
	}
	desktop.command("send " + epoch + " " + encode(path))
	v2 := nextSignal("offer")
	event("file-offered")
	send(fileSignal{Op: "accept", ID: v2.ID, Version: 2})
	for i := 0; i < fileInFlight*fileWindow/fileChunk; i++ {
		frame := nextFrame()
		if len(frame.Data) != fileIDSize+fileChunk || string(frame.Data[:fileIDSize]) != v2.ID {
			t.Fatal("file credit changed")
		}
	}
	send(fileSignal{Op: "ack", ID: v2.ID, Offset: fileWindow * 2})
	select {
	case <-frames:
		t.Fatal("skipped a receipt")
	case <-time.After(100 * time.Millisecond):
	}
	send(fileSignal{Op: "ack", ID: v2.ID, Offset: fileWindow})
	if len(nextFrame().Data) != fileIDSize+1 {
		t.Fatal("did not release final byte")
	}
	for i := 2; i <= fileInFlight; i++ {
		send(fileSignal{Op: "ack", ID: v2.ID, Offset: int64(i * fileWindow)})
	}
	send(fileSignal{Op: "ack", ID: v2.ID, Offset: int64(len(extended))})
	if nextSignal("finish").Digest != fmt.Sprintf("%x", sha256.Sum256(extended)) {
		t.Fatal("pipelined content digest mismatch")
	}
	send(fileSignal{Op: "done", ID: v2.ID})
	event("file-sent")
	// Exercise the negotiated bound without allocating or transferring
	// gigabytes. A local decline must not create a destination.
	id := newFileID()
	send(fileSignal{Op: "offer", Epoch: epoch, ID: id, Name: "large.bin", Size: fileLargeMax})
	if event("file-request").Size != fileLargeMax {
		t.Fatal("truncated size")
	}
	desktop.command("cancel " + id)
	nextSignal("cancel")
	event("file-canceled")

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
			send(fileSignal{Op: "options", Epoch: epoch, Version: 2})
			desktop.mu.Lock()
			files.lastOffer = time.Time{}
			desktop.mu.Unlock()
			send(fileSignal{Op: "offer", Epoch: updated, ID: id, Name: "large.bin", Size: fileLimit + 1})
			nextSignal("cancel")
			epoch = updated
		case "complete":
			send(fileSignal{Op: "finish", ID: id, Digest: digest})
			nextSignal("done")
			event("file-saved")
			// A second local selection can follow a small, approved file
			// inside one second. It needs its own visible approval.
			second := newFileID()
			send(fileSignal{Op: "offer", Epoch: epoch, ID: second, Name: "another.png", Size: 40})
			if prompt := event("file-request"); prompt.Code != second {
				t.Fatal("second file did not get a separate prompt")
			}
			desktop.command("cancel " + second)
			nextSignal("cancel")
			event("file-canceled")
			third := newFileID()
			send(fileSignal{Op: "offer", Epoch: epoch, ID: third, Name: "retry.png", Size: 40})
			if nextSignal("cancel").ID != third {
				t.Fatal("rate-limited offer left the sender waiting")
			}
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
		if partials, _ := filepath.Glob(filepath.Join(folder, ".remote-*.part")); len(partials) != 0 {
			t.Fatal("the receiver retained partial files")
		}
	}
}

func TestFilePacingYieldsToControl(t *testing.T) {
	now := time.Now()
	q := &videoQuality{lastFeedback: now, stableWindows: 3, budget: videoBudget{kbps: 55000, measured: now}}
	if _, n, g := q.fileBudget(now); n != 12 || g != 0 {
		t.Fatal(n, g)
	}
	q.lastInteraction.Store(now.UnixMilli())
	if _, n, g := q.fileBudget(now); n != 1 || g < 20*time.Millisecond {
		t.Fatal(n, g)
	}
	q.budget.kbps = 550
	q.budget.measured = now.Add(-10 * time.Second)
	if _, n, g := q.fileBudget(now); n != 1 || g < 100*time.Millisecond {
		t.Fatal(n, g)
	}
	q.budget.kbps = 55000
	if _, n, g := q.fileBudget(now); n != 1 || g < 60*time.Millisecond {
		t.Fatal("missing reports were treated as a clear link", n, g)
	}
}

func TestFilePacingUsesFreshStorageReceipts(t *testing.T) {
	now := time.Now()
	transfer := &fileTransfer{expanded: true}
	const packet = fileChunk + fileIDSize
	if transfer.bufferLimit(3, 0) != 3*packet {
		t.Fatal("large initial window")
	}
	transfer.acked = 2 * fileWindow
	if transfer.bufferLimit(3, 0) != 12*packet || transfer.bufferLimit(1, 20*time.Millisecond) != packet {
		t.Fatal("SCTP flight limit not independent of burst")
	}
	m := &deliveryMeter{kbps: 15000, seenAt: now, sentBytes: 44 * 1024}
	if m.fileHeadroom(now, 12*packet) || !m.fileHeadroom(now, packet) || m.waitForReport(now, 82) != nil {
		t.Fatal("file traffic did not give priority to video")
	}
	m.noteFileTraffic(now, 2000, 12*packet)
	if m.protection.debt == 0 || m.sentBytes != 44*1024 || m.seenBytes != 0 {
		t.Fatal("file data modified TWCC receipts or escaped the repair budget")
	}
	if m.waitForReport(now, 82) == nil || m.waitForReport(now.Add(400*time.Millisecond), 82) != nil {
		t.Fatal("stale or absent SCTP pressure on a long path")
	}
	m.seenBytes = 10 * 1024
	if !m.fileHeadroom(now, 12*packet) {
		t.Fatal("charged the same SCTP bytes twice")
	}
	m.seenBytes = 0
	m.fastReport = now
	if m.waitForReport(now, 82) != nil {
		t.Fatal("reduced a local media window")
	}
	m.reset()
	if !m.fileUntil.IsZero() || m.fileBytes != 0 {
		t.Fatal("an old file budget crossed a route change")
	}
	for i := 0; i < 8; i++ {
		if _, _, pace := transfer.pace(now, 12, 0); pace != filePace {
			t.Fatal("early fast path")
		}
		transfer.sentAt[i%fileInFlight] = now.Add(-10 * time.Millisecond)
		transfer.received(int64(i+1)*fileWindow, now)
	}
	if _, _, pace := transfer.pace(now, 12, 0); pace != filePace/2 {
		t.Fatal("no fast path")
	}
	if n, g, pace := transfer.pace(now, 1, 20*time.Millisecond); n != 1 || g < 20*time.Millisecond || pace != filePace {
		t.Fatal("interaction did not slow the transfer")
	}
	transfer.sentAt[0] = now.Add(-500 * time.Millisecond)
	transfer.received(9*fileWindow, now)
	if n, g, pace := transfer.pace(now, 12, 0); n != 1 || g < 60*time.Millisecond || pace != filePace {
		t.Fatal("ignored blocked storage or transport")
	}
	if _, g, pace := transfer.pace(now.Add(3*time.Second), 12, 0); g != 0 || pace != filePace {
		t.Fatal("stale ACKs granted acceleration")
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
