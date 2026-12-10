package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestDesktopSettingsReadUTF8WithOrWithoutPreamble(t *testing.T) {
	for _, prefix := range []string{"", "\xef\xbb\xbf"} {
		input := bufio.NewReader(strings.NewReader(prefix + `{"address":"127.0.0.1:8443","deviceDir":"设备","clipboard":true}` + "\r\nstop\r\n"))
		options, err := readDesktopOptions(input)
		if err != nil || options.Address != "127.0.0.1:8443" || options.DeviceDir != "设备" || !options.Clipboard {
			t.Fatalf("desktop settings with prefix %q: %+v (%v)", prefix, options, err)
		}
		command, err := input.ReadString('\n')
		if command != "stop\r\n" || err != nil {
			t.Fatalf("next command was not preserved: %q (%v)", command, err)
		}
	}
}

func TestDesktopSettingsRejectUnexpectedInput(t *testing.T) {
	for _, input := range []string{"{} {}\n", "{\"password\":\"unrecognized\"}\n", strings.Repeat(" ", maxDesktopSettings) + "\n"} {
		var output bytes.Buffer
		if err := runDesktop(context.Background(), strings.NewReader(input), &output); err == nil {
			t.Fatal("invalid startup settings were accepted")
		}
		decoder := json.NewDecoder(&output)
		for _, want := range []string{"error", "closed"} {
			var event hostEvent
			if err := decoder.Decode(&event); err != nil || event.Type != want {
				t.Fatalf("expected event %q, got %+v (%v)", want, event, err)
			}
		}
		if err := decoder.Decode(new(hostEvent)); err != io.EOF {
			t.Fatal("unexpected extra desktop output")
		}
	}
}

func TestDesktopApprovalUsesBackendScope(t *testing.T) {
	for _, command := range []string{"control deadbeef", "allow-clipboard deadbeef", "allow-files deadbeef", "allow f00dcafe"} {
		commands := make(chan string, 1)
		commands <- command
		var events []hostEvent
		approval, allowed := approveSession(context.Background(), "fixture", "deadbeef", false, sessionSources{}, commands,
			func(event hostEvent) { events = append(events, event) })
		if allowed || approval.input != nil || approval.audio || approval.clipboard || approval.files || len(events) != 2 ||
			events[0].Type != "request" || events[0].Code != "deadbeef" || events[0].Control ||
			events[0].Audio || events[0].Clipboard || events[0].Files || events[1].Type != "declined" {
			t.Fatalf("command %q bypassed a permission boundary: %+v", command, events)
		}
	}
	commands := make(chan string, 1)
	commands <- "control-clipboard-files deadbeef"
	sources := sessionSources{clipboard: &desktopClipboard{}, files: &desktopFiles{}}
	approval, allowed := approveSession(context.Background(), "fixture", "deadbeef", true, sources, commands, nil)
	if !allowed || approval.input == nil || approval.audio || !approval.clipboard || !approval.files {
		t.Fatal("combined approval dropped an authorized capability")
	}
}
