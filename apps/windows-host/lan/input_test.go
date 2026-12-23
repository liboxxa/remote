package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

type testInput struct {
	seen    []string
	failUp  bool
	keyDown chan struct{}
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
