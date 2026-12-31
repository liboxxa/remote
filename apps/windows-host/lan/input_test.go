package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

type testInput struct {
	seen    []string
	failUp  bool
	keyDown chan struct{}
}

type pairedTapDevice struct {
	testInput
	reject     bool
	releaseErr bool
}

func (d *pairedTapDevice) button(index byte, down bool, at *inputPoint) (bool, error) {
	if down && d.reject {
		return false, nil
	}
	if !down && d.releaseErr {
		d.releaseErr = false
		return false, errors.New("temporary release failure")
	}
	return d.testInput.button(index, down, at)
}

func TestClickFrameFollowup(t *testing.T) {
	device := new(pairedTapDevice)
	input := newRemoteInput(context.Background())
	input.start(device)
	input.captureClock = func() uint64 { return 0x1234567800000001 }
	const start = 0x1234567800000001
	receipt := func(tick uint64, stamp uint32) string {
		return input.pictureReceipt(tick, stamp, true, time.Now())
	}
	tap := []byte{8, 1, 0, 0, 0, 5, 0, 7, 0, 0}
	if input.reliable(tap) != nil || receipt(start+1, 0) != "" {
		t.Fatal("receipt for an unauthorized input")
	}
	input.enable()
	if input.reliable(tap) != nil {
		t.Fatal("tap")
	}
	for _, tick := range []uint64{0, start - 1, start} {
		if receipt(tick, 9) != "" {
			t.Fatal("attributed an old or repeated frame to a click")
		}
	}
	if receipt(start+1, 0xffffffff) != "picture/00000001/ffffffff" || receipt(start+2, 0) != "" {
		t.Fatal("need a single receipt for the first subsequent capture")
	}
	tap[1]++
	if input.reliable(tap) != nil || receipt(start+1, 11) != "" {
		t.Fatal("sampling must be limited, independently of the input")
	}
	input.nextClickSample = time.Time{}
	tap[1]++
	device.reject = true
	if input.reliable(tap) != nil || receipt(start+1, 12) != "" {
		t.Fatal("receipt for a refused tap")
	}
	device.reject = false
	button := []byte{2, 4, 0, 0, 0, 0, 0, 0, 0, 0, 1}
	if input.reliable(button) != nil || receipt(start+1, 0) != "" {
		t.Fatal("mouse down is not a completed edge")
	}
	button[1], button[10] = 5, 0
	if input.reliable(button) != nil || input.pendingClick.Load() == nil || input.suspend() != nil ||
		receipt(start+1, 0) != "" {
		t.Fatal("a release can be sampled but cannot cross an input fence")
	}
}

func TestPictureReceiptDefersOnlyTheFirstStamp(t *testing.T) {
	now := time.Unix(300, 0)
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"same", "picture/00000001/ffffffff"}, {"repeat", "picture/00000001/ffffffff"},
		{"late", ""}, {"busy", ""}, {"suspended", ""},
		{"replacement", "picture/00000002/00000000"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			r := newRemoteInput(context.Background())
			r.start(new(pairedTapDevice))
			r.enable()
			r.pendingClick.Store(&clickSample{epoch: 1, tick: 100})
			if r.pictureReceipt(100, 42, false, now) != "" || r.pictureReceipt(101, 0xffffffff, false, now) != "" {
				t.Fatal("cannot send without the session lock")
			}
			next := now.Add(100 * time.Millisecond)
			tick := uint64(103)
			switch tc.mode {
			case "repeat":
				tick = 0 // Repeated pixels can carry the previous receipt, never originate one.
			case "suspended":
				if err := r.suspend(); err != nil {
					t.Fatal(err)
				}
			case "replacement":
				r.pendingClick.Store(&clickSample{epoch: 2, tick: 102})
			case "late":
				next = next.Add(time.Millisecond)
			}
			if got := r.pictureReceipt(tick, 0, tc.mode != "busy", next); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
			if r.pendingClick.Load() != nil || r.pictureReceipt(104, 7, true, next) != "" {
				t.Fatal("kept a second pending sample")
			}
		})
	}
}

func TestSinglePacketTap(t *testing.T) {
	device := new(pairedTapDevice)
	input := newRemoteInput(context.Background())
	input.start(device)
	tap := []byte{8, 1, 0, 0, 0, 5, 0, 7, 0, 0}
	if input.reliable(tap) != nil || len(device.seen) != 0 {
		t.Fatal("unapproved tap")
	}
	input.enable()
	for _, cmd := range [][]byte{tap[:9], append(append([]byte(nil), tap...), 1), {8, 1, 0, 0, 0, 0, 0, 0, 0, 3}, {9}, {9, 0x5b}, {9, 13, 0}} {
		if !errors.Is(input.reliable(cmd), errInputPacket) {
			t.Fatalf("bad tap %v", cmd)
		}
	}
	if err := input.reliable(tap); err != nil {
		t.Fatal(err)
	}
	if err := input.reliable([]byte{9, 13}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(input.reliable(tap), errInputPacket) {
		t.Fatal("replayed tap")
	}
	if !reflect.DeepEqual(device.seen, []string{"move 5 7", "button 0 true", "move 5 7", "button 0 false", "key 13 true", "key 13 false"}) {
		t.Fatal(device.seen)
	}
	if err := input.reliable([]byte{1, 13, 1}); err != nil {
		t.Fatal(err)
	}
	if err := input.reliable([]byte{9, 13}); err != nil || !input.keys[13] {
		t.Fatal("discrete event released an existing key")
	}
	if err := input.reliable([]byte{2, 2, 0, 0, 0, 4, 0, 5, 0, 0, 1}); err != nil {
		t.Fatal(err)
	}
	tap[1] = 3
	if err := input.reliable(tap); err != nil || !input.buttons[0] {
		t.Fatal("discrete event ended an active drag")
	}
	if err := input.suspend(); err != nil {
		t.Fatal(err)
	}
	before := len(device.seen)
	tap[1] = 4
	if err := input.reliable(tap); err != nil || len(device.seen) != before {
		t.Fatal("tap during pause")
	}
	input.resumeAt(3)
	device.reject = true
	if err := input.reliable(tap); err != nil || len(device.seen) != before {
		t.Fatal("rejected down generated a release")
	}
	device.reject = false
	device.releaseErr = true
	tap[1] = 5
	if err := input.reliable(tap); err == nil || !input.buttons[0] {
		t.Fatal("lost ownership on partial tap")
	}
	if err := input.close(); err != nil || input.buttons[0] {
		t.Fatal("close did not release a partial tap")
	}
}

func TestSinglePacketTapBudget(t *testing.T) {
	input := newRemoteInput(context.Background())
	input.start(new(testInput))
	input.enable()
	input.reliableRate.SetLimit(0)
	for i := 0; i < 24; i++ {
		if err := input.reliable([]byte{9, 8}); err != nil {
			t.Fatal(err)
		}
	}
	if err := input.reliable([]byte{9, 8}); !errors.Is(err, errInputBurst) {
		t.Fatal("two edges must cost two tokens", err)
	}
}

func (t *testInput) key(code byte, down bool) (bool, error) {
	if !down && t.failUp {
		t.failUp = false
		return false, errors.New("temporary desktop transition")
	}
	t.seen = append(t.seen, fmt.Sprintf("key %d %t", code, down))
	if down && t.keyDown != nil {
		select {
		case t.keyDown <- struct{}{}:
		default:
		}
	}
	return true, nil
}

func (t *testInput) button(button byte, down bool, at *inputPoint) (bool, error) {
	if at != nil {
		_ = t.move(at.x, at.y)
	}
	t.seen = append(t.seen, fmt.Sprintf("button %d %t", button, down))
	return true, nil
}

func (t *testInput) move(x, y uint16) error {
	t.seen = append(t.seen, fmt.Sprintf("move %d %d", x, y))
	return nil
}

func (t *testInput) text(s string) error {
	t.seen = append(t.seen, "text "+s)
	return nil
}

func (t *testInput) wheel(n int8) error {
	t.seen = append(t.seen, fmt.Sprintf("wheel %d", n))
	return nil
}

func (t *testInput) close() {
	t.seen = append(t.seen, "close")
}

type shortcutFixture struct {
	testInput
	inserted int
}

func (d *shortcutFixture) shortcut(code byte) (int, error) {
	d.seen = append(d.seen, fmt.Sprintf("shortcut %d", code))
	if d.inserted != 4 {
		return d.inserted, errors.New("desktop changed")
	}
	return 4, nil
}

func TestRestrictedDesktopActions(t *testing.T) {
	d := &shortcutFixture{inserted: 4}
	input := newRemoteInput(context.Background())
	input.start(d)
	if input.shortcuts() {
		t.Fatal("shortcuts before local approval")
	}
	input.enable()
	if !input.shortcuts() {
		t.Fatal("missing shortcut capability")
	}
	for _, cmd := range [][]byte{{7}, {7, 0}, {7, 3}, {7, 2, 1}, {1, 0x5b, 1}} {
		if !errors.Is(input.reliable(cmd), errInputPacket) {
			t.Fatalf("accepted %v", cmd)
		}
	}
	for _, cmd := range [][]byte{{7, 1}, {7, 2}, {7, 1}} {
		if err := input.reliable(cmd); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(d.seen, []string{"shortcut 68", "shortcut 9"}) {
		t.Fatalf("expected exactly two rate limited actions, got %v", d.seen)
	}
	input.suspend()
	if input.shortcuts() || input.reliable([]byte{7, 1}) != nil || len(d.seen) != 2 {
		t.Fatal("acted while paused")
	}
	for n := 0; n < 4; n++ {
		device := &shortcutFixture{inserted: n}
		input := newRemoteInput(context.Background())
		input.start(device)
		input.enable()
		if err := input.reliable([]byte{7, 1}); err == nil {
			t.Fatal("partial batch reported success")
		}
		if err := input.close(); err != nil {
			t.Fatal(err)
		}
		want := []string{"shortcut 68"}
		if n == 2 {
			want = append(want, "key 68 false")
		}
		if n > 0 {
			want = append(want, "key 91 false")
		}
		if !reflect.DeepEqual(device.seen, append(want, "close")) {
			t.Fatalf("partial %d release: %v", n, device.seen)
		}
	}
}

func TestRemoteInputPermissionsAndRelease(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	device := &testInput{failUp: true}
	input := newRemoteInput(ctx)
	input.start(device)
	press := []byte{inputKey, 0x41, 1}
	if err := input.reliable(press); err != nil || len(device.seen) != 0 {
		t.Fatal("input before grant reached the desktop")
	}
	if !input.enable() {
		t.Fatal("could not enable test input")
	}

	pointer := []byte{inputButton, 1, 0, 0, 0, 12, 0, 32, 0, 0, 1}
	for _, command := range [][]byte{press, press, pointer, {inputText, 'x'}} {
		if err := input.reliable(command); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	if err := input.close(); err != nil {
		t.Fatal(err)
	}
	if err := input.reliable(press); err != nil {
		t.Fatal(err)
	}
	want := []string{"key 65 true", "move 12 32", "button 0 true", "text x",
		"button 0 false", "key 65 false", "close"}
	if !reflect.DeepEqual(device.seen, want) {
		t.Fatalf("desktop events = %q; want %q", device.seen, want)
	}
}

func TestRemoteInputDropsStaleMotion(t *testing.T) {
	input := newRemoteInput(context.Background())
	device := &testInput{}
	input.start(device)
	input.enable()
	motion := func(epoch, sequence uint32, x uint16) {
		t.Helper()
		var data [12]byte
		binary.LittleEndian.PutUint32(data[:4], epoch)
		binary.LittleEndian.PutUint32(data[4:8], sequence)
		binary.LittleEndian.PutUint16(data[8:10], x)
		if err := input.motion(data[:]); err != nil {
			t.Fatal(err)
		}
	}
	motion(0, 2, 10)
	motion(0, 1, 20)
	motion(1, 3, 30) // 先到的下一轮移动不能抢在可靠按下之前。
	if err := input.reliable([]byte{inputButton, 1, 0, 0, 0, 40, 0, 0, 0, 0, 1}); err != nil {
		t.Fatal(err)
	}
	motion(0, 4, 50)
	motion(1, 5, 60)
	if err := input.reliable([]byte{inputRelease, 2, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	motion(1, 6, 70)
	if err := input.reliable([]byte{inputMoveEnd, 3, 0, 0, 0, 80, 0, 90, 0}); err != nil {
		t.Fatal(err)
	}
	motion(2, 8, 100) // 迟到的上一轮滑动不能覆盖可靠送达的结束位置。
	motion(3, 9, 110)
	want := []string{"move 10 0", "move 40 0", "button 0 true", "move 60 0", "button 0 false", "move 80 90", "move 110 0"}
	if !reflect.DeepEqual(device.seen, want) {
		t.Fatalf("desktop events = %q; want %q", device.seen, want)
	}
}

func TestRemoteInputAcceptsLastHoverOnce(t *testing.T) {
	input := newRemoteInput(t.Context())
	device := &testInput{}
	input.start(device)
	input.enable()
	// Same sequence with changed coordinates must also be harmless.
	for _, m := range [][2]byte{{4, 24}, {4, 24}, {4, 26}, {6, 27}, {4, 24}, {6, 27}} {
		if err := input.motion([]byte{0, 0, 0, 0, m[0], 0, 0, 0, m[1], 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(device.seen, []string{"move 24 0", "move 27 0"}) {
		t.Fatalf("duplicate or reordered hover applied: %q", device.seen)
	}
}

func TestRemoteInputRejectsInvalidCommands(t *testing.T) {
	input := newRemoteInput(context.Background())
	device := &testInput{}
	input.start(device)
	input.enable()
	for _, data := range [][]byte{
		nil, {inputKey, 0x5b, 1}, {inputKey, 'A', 2}, {inputText, 0xff}, {inputText, '\n'},
		{inputButton, 1, 0, 0, 0, 0, 0, 0, 0, 3, 1}, {inputRelease, 8, 0, 0, 0},
		{inputMoveEnd, 1, 0, 0, 0}, {inputMoveEnd, 2, 0, 0, 0, 10, 0, 20, 0},
	} {
		if !errors.Is(input.reliable(data), errInputPacket) {
			t.Errorf("accepted invalid command %x", data)
		}
	}
	if len(device.seen) != 0 {
		t.Fatalf("invalid command reached the desktop: %v", device.seen)
	}
}
