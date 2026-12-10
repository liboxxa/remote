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
	fileIDSize   = 16
	fileChunk    = 1000
	fileWindow   = 16 * fileChunk
	fileBurst    = 4
	filePace     = 10 * time.Millisecond
	fileDecision = 90 * time.Second
	fileIdle     = 20 * time.Second
)

type fileSignal struct {
	Op     string `json:"op"`
	ID     string `json:"id,omitempty"`
	Epoch  string `json:"epoch,omitempty"`
	Name   string `json:"name,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Offset int64  `json:"offset,omitempty"`
	Digest string `json:"digest,omitempty"`
}

type desktopFiles struct {
	mu     sync.Mutex
	report hostEvents
	active *sessionFiles
}

type sessionFiles struct {
	desktop              *desktopFiles
	ctx                  context.Context
	channel              *webrtc.DataChannel
	epoch                string
	shared, paused, dead bool
	transfer             *fileTransfer
	lastOffer            time.Time
}

type fileTransfer struct {
	id, name, state     string
	offset, acked, size int64
	target, partial     string
	file                *os.File
	hash                hash.Hash
	deadline, progress  time.Time
	timer               *time.Timer
}

func (f *sessionFiles) bind(channel *webrtc.DataChannel) {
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
	if epoch != "" && f.send(fileSignal{Op: "ready", Epoch: epoch}) {
		f.epoch, f.desktop.active = epoch, f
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
	if !validFileID(signal.ID) {
		return
	}
	t := f.transfer
	if signal.Op == "offer" {
		if signal.Epoch != f.epoch || time.Since(f.lastOffer) < time.Second {
			return
		}
		f.lastOffer = time.Now()
		if t != nil || signal.Size < 0 || signal.Size > fileLimit || !safeFileName(signal.Name) {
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
		f.event("file-progress")
		go f.upload(t)
	case signal.Op == "ack" && t.state == "sending":
		if signal.Offset == min(t.acked+fileWindow, t.size) && signal.Offset > t.acked && signal.Offset == t.offset {
			t.acked, t.deadline = signal.Offset, time.Now().Add(fileIdle)
			f.progress()
		}
	case signal.Op == "finish" && t.state == "receiving":
		f.publish(signal.Digest)
	case signal.Op == "done" && t.state == "sent":
		f.finish("file-sent")
	}
}

func (f *sessionFiles) upload(t *fileTransfer) {
	ticker := time.NewTicker(filePace)
	defer ticker.Stop()
	for {
		select {
		case <-f.ctx.Done():
			return
		case <-ticker.C:
			f.desktop.mu.Lock()
			active := f.available() && f.transfer == t && t.state == "sending"
			if active {
				f.sendBurst(t)
			}
			f.desktop.mu.Unlock()
			if !active {
				return
			}
		}
	}
}

func (f *sessionFiles) sendBurst(t *fileTransfer) {
	if t.acked == t.size {
		// A file extended after approval must be offered again with its new size.
		var extra [1]byte
		if n, err := t.file.Read(extra[:]); n != 0 || err != io.EOF ||
			!f.send(fileSignal{Op: "finish", ID: t.id, Digest: hex.EncodeToString(t.hash.Sum(nil))}) {
			f.abort("file-error")
			return
		}
		t.state, t.deadline = "sent", time.Now().Add(fileIdle)
		return
	}
	end := min(t.acked+fileWindow, t.size)
	for i := 0; i < fileBurst && t.offset < end && f.channel.BufferedAmount() < fileBurst*(fileChunk+fileIDSize); i++ {
		count := min(fileChunk, end-t.offset)
		packet := make([]byte, fileIDSize+count)
		copy(packet, t.id)
		payload := packet[fileIDSize:]
		if _, err := io.ReadFull(t.file, payload); err != nil || f.channel.Send(packet) != nil {
			f.abort("file-error")
			return
		}
		_, _ = t.hash.Write(payload)
		t.offset += count
	}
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
	file, err := os.Open(path)
	if err != nil {
		f.desktop.report.send(hostEvent{Type: "file-error"})
		return
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > fileLimit ||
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
