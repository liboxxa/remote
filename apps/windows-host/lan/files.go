package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"
)

const (
	fileChannel  = "romate-file/1"
	fileLimit    = 128 * 1024 * 1024
	fileLargeMax = 1<<31 - 1 // Signed byte counters on both native control clients.
	fileInFlight = 4
	fileIDSize   = 16
	fileChunk    = 1000
	fileWindow   = 16 * fileChunk
	fileBurst    = 4
	filePace     = 10 * time.Millisecond
	fileDecision = 90 * time.Second
	fileIdle     = 20 * time.Second
)

type fileSignal struct {
	Op      string `json:"op"`
	Version int    `json:"v,omitempty"`
	ID      string `json:"id,omitempty"`
	Epoch   string `json:"epoch,omitempty"`
	Name    string `json:"name,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Offset  int64  `json:"offset,omitempty"`
	Digest  string `json:"digest,omitempty"`
}

type desktopFiles struct {
	mu     sync.Mutex
	report hostEvents
	active *sessionFiles
}

type sessionFiles struct {
	desktop              *desktopFiles
	ctx                  context.Context
	channel              *routeStream
	epoch                string
	shared, paused, dead bool
	transfer             *fileTransfer
	lastOffer            time.Time
	throttleReplied      bool
	quality              *videoQuality
	expanded             bool
}

type fileTransfer struct {
	id, name, state     string
	offset, acked, size int64
	target, partial     string
	file                *os.File
	hash                hash.Hash
	deadline, progress  time.Time
	nextBurst           time.Time
	sentAt              [fileInFlight]time.Time
	quickReceipts       int
	backOff             time.Time
	expanded            bool
	timer               *time.Timer
}

func (f *sessionFiles) bind(channel *routeStream) {
	channel.OnOpen(func() {
		f.desktop.mu.Lock()
		defer f.desktop.mu.Unlock()
		if !f.dead {
			f.channel = channel
			f.activate()
		}
	})
	channel.OnMessage(func(message webrtc.DataChannelMessage) {
		f.desktop.mu.Lock()
		defer f.desktop.mu.Unlock()
		if !f.available() || len(message.Data) > 1024 {
			return
		}
		if !message.IsString {
			f.receiveChunk(message.Data)
			return
		}
		var signal fileSignal
		if json.Unmarshal(message.Data, &signal) == nil {
			f.handle(signal)
		}
	})
	channel.OnClose(f.close)
}

func (f *sessionFiles) start() {
	f.desktop.mu.Lock()
	defer f.desktop.mu.Unlock()
	f.shared = true
	f.activate()
}

func (f *sessionFiles) suspend(paused bool) {
	f.desktop.mu.Lock()
	defer f.desktop.mu.Unlock()
	f.paused = paused
	if paused {
		if f.available() {
			f.send(fileSignal{Op: "paused", Epoch: f.epoch})
		}
		f.clear()
	} else {
		f.activate()
	}
}

func (f *sessionFiles) close() {
	f.desktop.mu.Lock()
	defer f.desktop.mu.Unlock()
	f.dead = true
	f.clear()
	f.channel = nil
}

// Network callbacks, local commands and the send loop share the desktop lock.
func (f *sessionFiles) activate() {
	if !f.shared || f.paused || f.dead || f.ctx.Err() != nil ||
		f.channel == nil || f.desktop.active != nil {
		return
	}
	epoch := newFileID()
	if epoch != "" && f.send(fileSignal{Op: "ready", Epoch: epoch, Version: 2}) {
		f.epoch, f.desktop.active = epoch, f
		f.lastOffer = time.Time{}
		f.desktop.report.send(hostEvent{Type: "file-ready", Code: epoch})
	}
}

func (f *sessionFiles) available() bool {
	return f.desktop.active == f && f.ctx.Err() == nil
}

func (f *sessionFiles) clear() {
	f.finish("")
	if f.desktop.active == f {
		f.desktop.active = nil
		f.desktop.report.send(hostEvent{Type: "file-unavailable"})
	}
	f.epoch = ""
	f.expanded = false
}

func (f *sessionFiles) limit() int64 {
	if f.expanded {
		return fileLargeMax
	}
	return fileLimit
}

func (f *sessionFiles) send(signal fileSignal) bool {
	if f.channel.ReadyState() != webrtc.DataChannelStateOpen || f.channel.BufferedAmount() > fileWindow {
		return false
	}
	data, err := json.Marshal(signal)
	return err == nil && len(data) <= 1024 && f.channel.SendText(string(data)) == nil
}

func (f *sessionFiles) track(t *fileTransfer) {
	f.transfer = t
	t.deadline = time.Now().Add(fileDecision)
	t.timer = time.AfterFunc(fileDecision, func() {
		f.desktop.mu.Lock()
		defer f.desktop.mu.Unlock()
		if f.transfer != t {
			return
		}
		if remaining := time.Until(t.deadline); remaining > 0 {
			t.timer.Reset(remaining)
			return
		}
		f.abort("file-timeout")
	})
}

func (f *sessionFiles) event(kind string) {
	t := f.transfer
	f.desktop.report.send(hostEvent{Type: kind, Code: t.id, Text: t.name, Size: t.size, Offset: t.offset})
}

func (f *sessionFiles) progress() {
	t := f.transfer
	if t.offset == t.size || time.Since(t.progress) > 250*time.Millisecond {
		t.progress = time.Now()
		f.event("file-progress")
	}
}

func (f *sessionFiles) finish(kind string) {
	t := f.transfer
	if t == nil {
		return
	}
	t.timer.Stop()
	if t.file != nil {
		_ = t.file.Close()
	}
	if t.partial != "" {
		_ = os.Remove(t.partial)
	}
	if kind != "" {
		f.event(kind)
	}
	f.transfer = nil
}

func (f *sessionFiles) abort(kind string) {
	f.send(fileSignal{Op: "cancel", ID: f.transfer.id})
	f.finish(kind)
}

func (f *sessionFiles) handle(signal fileSignal) {
	if signal.Op == "options" && signal.Version == 2 && !f.expanded && f.epoch != "" && signal.Epoch == f.epoch {
		f.expanded = true
		f.desktop.report.send(hostEvent{Type: "file-expanded", Code: f.epoch})
		return
	}
	if !validFileID(signal.ID) {
		return
	}
	t := f.transfer
	if signal.Op == "offer" {
		if signal.Epoch != f.epoch || t != nil && signal.ID == t.id {
			return
		}
		if time.Since(f.lastOffer) < time.Second {
			// Tell a legitimate second sender it was declined instead of
			// waiting for a decision that cannot arrive. Bound the replies.
			if !f.throttleReplied {
				f.throttleReplied = true
				f.send(fileSignal{Op: "cancel", ID: signal.ID})
			}
			return
		}
		f.lastOffer = time.Now()
		f.throttleReplied = false
		if t != nil || signal.Size < 0 || signal.Size > f.limit() || !safeFileName(signal.Name) {
			f.send(fileSignal{Op: "cancel", ID: signal.ID})
			return
		}
		f.track(&fileTransfer{id: signal.ID, name: signal.Name, size: signal.Size, state: "offered-receive"})
		f.event("file-request")
		return
	}
	if t == nil || signal.ID != t.id {
		return
	}
	switch {
	case signal.Op == "cancel":
		f.finish("file-canceled")
	case signal.Op == "accept" && t.state == "offered-send":
		t.state, t.deadline = "sending", time.Now().Add(fileIdle)
		t.expanded = f.expanded && signal.Version == 2
		f.event("file-progress")
		go f.upload(t)
	case signal.Op == "ack" && t.state == "sending":
		if signal.Offset == min(t.acked+fileWindow, t.size) && signal.Offset > t.acked && signal.Offset <= t.offset {
			now := time.Now()
			t.received(signal.Offset, now)
			t.acked, t.deadline = signal.Offset, now.Add(fileIdle)
			f.progress()
		}
	case signal.Op == "finish" && t.state == "receiving":
		f.publish(signal.Digest)
	case signal.Op == "done" && t.state == "sent":
		f.finish("file-sent")
	}
}

func (f *sessionFiles) upload(t *fileTransfer) {
	pace := filePace
	ticker := time.NewTicker(pace)
	defer ticker.Stop()
	for {
		select {
		case <-f.ctx.Done():
			return
		case <-ticker.C:
			f.desktop.mu.Lock()
			active := f.available() && f.transfer == t && t.state == "sending"
			if active {
				next := f.sendBurst(t)
				if next != pace {
					pace = next
					ticker.Reset(pace)
				}
			}
			f.desktop.mu.Unlock()
			if !active {
				return
			}
		}
	}
}

// Never derive the budget from the size of the file. The same transport
// carries the video and the heartbeat. Use just a fraction of a fresh
// media estimate and back off on interaction, stale reports or loss.
func (q *videoQuality) fileBudget(now time.Time) (meter *deliveryMeter, packets int, gap time.Duration) {
	if q == nil {
		return nil, fileBurst, 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	rate := q.budget.kbps
	if q.budget.playout.ceiling() > 0 || rate > 0 && rate < 1500 {
		return q.delivery, 1, 100 * time.Millisecond
	}
	if rate <= 0 || now.Sub(q.budget.measured) > 3*time.Second {
		return q.delivery, 1, 60 * time.Millisecond
	}
	if rate < 4000 || q.stableWindows < 2 || now.Sub(q.lastFeedback) > 3*time.Second {
		return q.delivery, 1, 30 * time.Millisecond
	}
	if recent := q.lastInteraction.Load(); recent > 0 && now.UnixMilli()-recent < 1500 {
		return q.delivery, 1, 20 * time.Millisecond
	}
	return q.delivery, min(12, rate/4000), 0
}

// The receipt covers a full block written to storage. Unlike video TWCC
// it also captures a blocked file picker, a slow disk and SCTP queuing.
func (t *fileTransfer) received(offset int64, now time.Time) {
	index := (offset - 1) / fileWindow % fileInFlight
	sent := t.sentAt[index]
	t.sentAt[index] = time.Time{}
	if !t.expanded || sent.IsZero() || now.Before(sent) {
		t.quickReceipts = 0
		return
	}
	if now.Sub(sent) <= 22*time.Millisecond && !now.Before(t.backOff) {
		t.quickReceipts = min(8, t.quickReceipts+1)
	} else {
		t.quickReceipts = 0
		if now.Sub(sent) > 400*time.Millisecond {
			t.backOff = now.Add(2 * time.Second)
		}
	}
}

func (t *fileTransfer) pace(now time.Time, count int, gap time.Duration) (int, time.Duration, time.Duration) {
	if now.Before(t.backOff) {
		return 1, max(60*time.Millisecond, gap), filePace
	}
	if t.expanded && t.quickReceipts >= 8 && gap == 0 && count == 12 {
		return count, 0, filePace / 2
	}
	return count, gap, filePace
}

func (t *fileTransfer) bufferLimit(count int, gap time.Duration) uint64 {
	// Pion retains an SCTP packet in BufferedAmount until it is ACKed.
	// One burst is not one flight, especially over a long-distance link.
	// Raise that bound only with a clean measurement and actual receipts.
	if t.expanded && gap == 0 && t.acked >= 2*fileWindow {
		count = min(12, 4*count)
	}
	return uint64(count * (fileChunk + fileIDSize))
}

func (f *sessionFiles) sendBurst(t *fileTransfer) time.Duration {
	if t.acked == t.size {
		// A file extended after approval must be offered again with its new size.
		var extra [1]byte
		if n, err := t.file.Read(extra[:]); n != 0 || err != io.EOF ||
			!f.send(fileSignal{Op: "finish", ID: t.id, Digest: hex.EncodeToString(t.hash.Sum(nil))}) {
			f.abort("file-error")
			return filePace
		}
		t.state, t.deadline = "sent", time.Now().Add(fileIdle)
		return filePace
	}
	now := time.Now()
	if now.Before(t.nextBurst) {
		return filePace
	}
	meter, count, gap := f.quality.fileBudget(now)
	count, gap, pace := t.pace(now, count, gap)
	windows := 1
	if t.expanded && gap == 0 {
		windows = fileInFlight
	} else {
		count = min(fileBurst, count)
	}
	end := min(t.acked+int64(fileWindow*windows), t.size)
	limit := t.bufferLimit(count, gap)
	if t.offset >= end || f.channel.BufferedAmount() >= limit {
		return pace
	}
	if meter != nil && gap == 0 && !meter.fileHeadroom(now, limit) {
		// Leave a single slow slot for progress under sustained video
		// pressure. No additional write while that packet is in flight.
		count, gap, pace = 1, 100*time.Millisecond, filePace
		limit = t.bufferLimit(count, gap)
		end = min(t.acked+fileWindow, t.size)
	}
	before := t.offset
	for i := 0; i < count && t.offset < end && f.channel.BufferedAmount() < limit; i++ {
		count := min(fileChunk, end-t.offset)
		packet := make([]byte, fileIDSize+count)
		copy(packet, t.id)
		payload := packet[fileIDSize:]
		if _, err := io.ReadFull(t.file, payload); err != nil || f.channel.Send(packet) != nil {
			f.abort("file-error")
			return filePace
		}
		_, _ = t.hash.Write(payload)
		t.offset += count
		if t.offset%fileWindow == 0 || t.offset == t.size {
			t.sentAt[(t.offset-1)/fileWindow%fileInFlight] = now
		}
		t.nextBurst = now.Add(gap)
	}
	if meter != nil && t.offset > before {
		meter.noteFileTraffic(now, int(t.offset-before), f.channel.BufferedAmount())
	}
	return pace
}

func (f *sessionFiles) receiveChunk(frame []byte) {
	t := f.transfer
	if t == nil || t.state != "receiving" || len(frame) <= fileIDSize || string(frame[:fileIDSize]) != t.id {
		return
	}
	data := frame[fileIDSize:]
	end := min(t.acked+fileWindow, t.size)
	if int64(len(data)) != min(fileChunk, end-t.offset) {
		f.abort("file-error")
		return
	}
	if _, err := t.file.Write(data); err != nil {
		f.abort("file-error")
		return
	}
	_, _ = t.hash.Write(data)
	t.offset += int64(len(data))
	if t.offset == end {
		t.acked, t.deadline = end, time.Now().Add(fileIdle)
		if !f.send(fileSignal{Op: "ack", ID: t.id, Offset: end}) {
			f.abort("file-error")
			return
		}
		f.progress()
	}
}

func (f *sessionFiles) publish(digest string) {
	t := f.transfer
	if t.offset != t.size || digest != hex.EncodeToString(t.hash.Sum(nil)) || t.file.Sync() != nil {
		f.abort("file-error")
		return
	}
	if t.file.Close() != nil || publishNewFile(t.partial, t.target) != nil {
		f.abort("file-error")
		return
	}
	f.send(fileSignal{Op: "done", ID: t.id})
	// Only a locally accepted, fully verified and published file earns
	// another immediate prompt. Declines keep the anti-spam window.
	f.lastOffer = time.Time{}
	f.finish("file-saved")
}

func (d *desktopFiles) command(command string) {
	op, tail, found := strings.Cut(command, " ")
	id, encoded, _ := strings.Cut(tail, " ")
	if !found || !validFileID(id) {
		return
	}
	var path string
	if op == "send" || op == "accept" {
		bytes, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(bytes) > 32768 || !utf8.Valid(bytes) || !filepath.IsAbs(string(bytes)) ||
			strings.IndexByte(string(bytes), 0) >= 0 {
			return
		}
		path = string(bytes)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.active
	if f == nil || !f.available() {
		return
	}
	t := f.transfer
	switch {
	case op == "send" && id == f.epoch && t == nil:
		f.offer(path)
	case op == "accept" && t != nil && id == t.id && t.state == "offered-receive":
		f.accept(t, path)
	case op == "cancel" && t != nil && id == t.id:
		f.abort("file-canceled")
	}
}

func (f *sessionFiles) offer(path string) {
	name, id := filepath.Base(path), newFileID()
	if !safeFileName(name) || id == "" {
		f.desktop.report.send(hostEvent{Type: "file-error"})
		return
	}
	file, err := openOutgoingFile(path)
	if err != nil {
		f.desktop.report.send(hostEvent{Type: "file-error"})
		return
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > f.limit() ||
		!f.send(fileSignal{Op: "offer", Epoch: f.epoch, ID: id, Name: name, Size: info.Size()}) {
		_ = file.Close()
		f.desktop.report.send(hostEvent{Type: "file-error"})
		return
	}
	f.track(&fileTransfer{id: id, name: name, state: "offered-send", size: info.Size(), file: file, hash: sha256.New()})
	f.event("file-offered")
}

func (f *sessionFiles) accept(t *fileTransfer, path string) {
	if !safeFileName(filepath.Base(path)) {
		f.abort("file-error")
		return
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		f.abort("file-exists")
		return
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".romate-*.part")
	if err != nil {
		f.abort("file-error")
		return
	}
	t.target, t.partial, t.file, t.hash = path, file.Name(), file, sha256.New()
	t.state, t.deadline = "receiving", time.Now().Add(fileIdle)
	if !f.send(fileSignal{Op: "accept", ID: t.id}) {
		f.abort("file-error")
		return
	}
	f.event("file-progress")
}

func safeFileName(name string) bool {
	if len(name) == 0 || len(name) > 128 || !utf8.ValidString(name) || !filepath.IsLocal(name) ||
		name == "." || name == ".." || strings.TrimSpace(name) != name || strings.HasSuffix(name, ".") ||
		strings.ContainsAny(name, "<>:\"/\\|?*") {
		return false
	}
	for _, character := range name {
		if unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return false
		}
	}
	base, _, _ := strings.Cut(strings.ToUpper(name), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if suffix, ok := strings.CutPrefix(base, "COM"); ok && len([]rune(suffix)) == 1 && strings.Contains("0123456789¹²³", suffix) {
		return false
	}
	if suffix, ok := strings.CutPrefix(base, "LPT"); ok && len([]rune(suffix)) == 1 && strings.Contains("0123456789¹²³", suffix) {
		return false
	}
	return true
}

func newFileID() string {
	var bytes [fileIDSize / 2]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(bytes[:])
}

func validFileID(id string) bool {
	if len(id) != fileIDSize {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
