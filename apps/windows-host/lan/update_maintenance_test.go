package main

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func TestUpdatePauseDefersActiveDirectoryRequest(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	gate := new(updateMaintenance)
	events := make(chan hostEvent, 2)
	readConsole(ctx, stop, reader, sessionSources{maintenance: gate}, func(event hostEvent) { events <- event })
	request := func(want string) {
		t.Helper()
		code, err := rendezvous.RandomToken(16)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintln(writer, "pause-for-update "+code); err != nil {
			t.Fatal(err)
		}
		select {
		case event := <-events:
			if event.Type != want || event.Code != code {
				t.Fatalf("unexpected maintenance reply: %v", event)
			}
		case <-time.After(time.Second):
			t.Fatal("missing maintenance reply")
		}
	}
	if !gate.begin() {
		t.Fatal("initial request failed to claim the host")
	}
	request("update-busy")
	if ctx.Err() != nil {
		t.Fatal("update canceled an active request")
	}
	gate.end()
	request("update-idle")
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("idle host did not stop")
	}
	if gate.begin() {
		t.Fatal("a request entered after the host agreed to stop for an update")
	}
}
