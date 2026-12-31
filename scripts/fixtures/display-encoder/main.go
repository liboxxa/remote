package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"time"
)

// Replays a generated IDR at equal dimensions on two synthetic displays.
func main() {
	if len(os.Args) == 2 && os.Args[1] == "--list-displays" {
		fmt.Println("DISPLAY1 0 0 320 180 1")
		fmt.Println("DISPLAY2 -320 0 320 180 0")
		return
	}
	if len(os.Args) != 3 || os.Args[1] != "--stream" || (os.Args[2] != "DISPLAY1" && os.Args[2] != "DISPLAY2") {
		os.Exit(2)
	}
	frame, err := os.ReadFile(os.Getenv("REMOTE_DISPLAY_FIXTURE"))
	if err != nil || len(frame) < 17 || len(frame) > 1024*1024 ||
		!bytes.Equal(frame[:12], []byte{'R', 'M', 'A', '1', 64, 1, 0, 0, 180, 0, 0, 0}) ||
		binary.LittleEndian.Uint32(frame[12:16]) != uint32(len(frame)-16) {
		fmt.Fprintln(os.Stderr, "Set REMOTE_DISPLAY_FIXTURE to one generated RMA1 320x180 access unit.")
		os.Exit(1)
	}
	// Report the fixture's fixed 30 FPS tier. An RMA1 stream has no
	// applied tier, so the controller cannot display its quality label.
	frame[3] = '2'
	frame = append(frame, 0, 0, 0, 0)
	copy(frame[20:], frame[16:])
	binary.LittleEndian.PutUint32(frame[16:20], 2)
	if _, err := os.Stdout.Write(frame); err != nil {
		return
	}
	for range time.Tick(time.Second / 30) {
		if _, err := os.Stdout.Write(frame[12:]); err != nil {
			return
		}
	}
}
