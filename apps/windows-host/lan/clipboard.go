package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"
)

const (
	clipboardChannel = "romate-clipboard/1"
	clipboardLimit   = 1000
	clipboardEpoch   = 16 // ASCII hex, below the 1024-byte SCTP limit with the payload
	clipboardGap     = 250 * time.Millisecond
)

// The desktop side has one private command stream, even when waiting for
// multiple consecutive sessions in directory mode.
type desktopClipboard struct {
	mu     sync.Mutex
	report hostEvents
	active *sessionClipboard
}

type sessionClipboard struct {
	desktop     *desktopClipboard
	ctx         context.Context
	channel     *webrtc.DataChannel
	epoch       string
	sharing     bool
	suspended   bool
	closed      bool
	peerSync    bool
	lastReceive time.Time
	lastSend    time.Time
}

func (c *sessionClipboard) bind(channel *webrtc.DataChannel) {
	channel.OnOpen(func() {
		c.desktop.mu.Lock()
		defer c.desktop.mu.Unlock()
		if !c.closed {
			c.channel = channel
			c.activate()
		}
	})
	channel.OnMessage(func(message webrtc.DataChannelMessage) {
		c.desktop.mu.Lock()
		defer c.desktop.mu.Unlock()
		if c.desktop.active != c || c.ctx.Err() != nil {
			return
		}
		if message.IsString {
			if enabled, ok := clipboardSyncChoice(string(message.Data), c.epoch); ok && c.peerSync != enabled {
				c.peerSync = enabled
				c.desktop.report.send(hostEvent{Type: "clipboard-sync", Code: c.epoch, Clipboard: enabled})
			}
			return
		}
		if len(message.Data) <= clipboardEpoch || len(message.Data) > clipboardEpoch+clipboardLimit ||
			string(message.Data[:clipboardEpoch]) != c.epoch {
			return
		}
		text := message.Data[clipboardEpoch:]
		now := time.Now()
		if now.Sub(c.lastReceive) >= clipboardGap && validClipboard(text) {
			c.lastReceive = now
			c.desktop.report.send(hostEvent{Type: "clipboard-text", Text: string(text)})
		}
	})
	channel.OnClose(c.close)
}

func (c *sessionClipboard) start() {
	c.desktop.mu.Lock()
	defer c.desktop.mu.Unlock()
	c.sharing = true
	c.activate()
}

func (c *sessionClipboard) setSuspended(suspended bool) {
	c.desktop.mu.Lock()
	defer c.desktop.mu.Unlock()
	c.suspended = suspended
	if suspended {
		c.clear()
	} else {
		c.activate()
	}
}

func (c *sessionClipboard) close() {
	c.desktop.mu.Lock()
	defer c.desktop.mu.Unlock()
	c.closed = true
	c.channel = nil
	c.clear()
}

// Caller holds the desktop lock. A fresh epoch discards frames queued before
// network recovery and commands queued by an earlier desktop window state.
func (c *sessionClipboard) activate() {
	if c.closed || c.suspended || !c.sharing || c.ctx.Err() != nil || c.channel == nil ||
		c.channel.ReadyState() != webrtc.DataChannelStateOpen || c.desktop.active != nil {
		return
	}
	var random [clipboardEpoch / 2]byte
	if _, err := rand.Read(random[:]); err != nil {
		return
	}
	epoch := hex.EncodeToString(random[:])
	if c.channel.SendText("ready/"+epoch) == nil {
		c.epoch = epoch
		c.lastReceive, c.lastSend = time.Time{}, time.Time{}
		c.desktop.active = c
		c.desktop.report.send(hostEvent{Type: "clipboard-ready", Code: epoch})
	}
}

func (c *sessionClipboard) clear() {
	if c.desktop.active == c {
		if c.suspended && c.channel != nil && c.channel.ReadyState() == webrtc.DataChannelStateOpen &&
			c.channel.BufferedAmount() <= clipboardEpoch+clipboardLimit {
			_ = c.channel.SendText("paused/" + c.epoch)
		}
		c.desktop.active = nil
		c.desktop.report.send(hostEvent{Type: "clipboard-unavailable"})
	}
	c.epoch = ""
	c.peerSync = false
}

func clipboardSyncChoice(message, epoch string) (bool, bool) {
	if len(epoch) != clipboardEpoch || len(message) != len("sync/")+clipboardEpoch+2 {
		return false, false
	}
	choice, ok := strings.CutPrefix(message, "sync/"+epoch+"/")
	return choice == "1", ok && (choice == "0" || choice == "1")
}

func (d *desktopClipboard) advertiseSync(ctx context.Context, payload string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.active
	if c == nil || c.ctx.Err() != nil || ctx.Err() != nil || c.channel.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	message := "sync/" + payload
	if _, ok := clipboardSyncChoice(message, c.epoch); ok {
		_ = c.channel.SendText(message)
	}
}

func (d *desktopClipboard) sendLocal(ctx context.Context, payload string) {
	epoch, encoded, ok := strings.Cut(payload, " ")
	if !ok || len(epoch) != clipboardEpoch || len(encoded) > base64.StdEncoding.EncodedLen(clipboardLimit) {
		return
	}
	text, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || !validClipboard(text) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.active
	if c == nil || c.epoch != epoch || c.ctx.Err() != nil || ctx.Err() != nil {
		return
	}
	now := time.Now()
	if now.Sub(c.lastSend) < clipboardGap || c.channel.ReadyState() != webrtc.DataChannelStateOpen ||
		c.channel.BufferedAmount() > clipboardEpoch+clipboardLimit ||
		c.channel.Send(append([]byte(epoch), text...)) != nil {
		d.report.send(hostEvent{Type: "clipboard-busy"})
		return
	}
	c.lastSend = now
	d.report.send(hostEvent{Type: "clipboard-sent"})
}

func validClipboard(text []byte) bool {
	return len(text) > 0 && len(text) <= clipboardLimit && utf8.Valid(text) && bytes.IndexByte(text, 0) < 0
}
