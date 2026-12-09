package signaling

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func TestRestartLeaseAndRoundOverTLS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	enrollment, host := token(t), token(t)
	handler, err := New(enrollment, ICE{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var seconds atomic.Int64
	seconds.Store(1700000000)
	handler.now = func() time.Time { return time.Unix(seconds.Load(), 0) }
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	client := rendezvous.Client{Origin: server.URL, HTTP: server.Client()}
	invite, err := rendezvous.NewInvitation()
	if err != nil {
		t.Fatal(err)
	}
	guest, err := invite.GuestToken()
	if err != nil {
		t.Fatal(err)
	}
	requireStatus := func(err error, expected int) {
		t.Helper()
		var status *rendezvous.StatusError
		if !errors.As(err, &status) || status.Code != expected {
			t.Fatalf("expected HTTP %d, got %v", expected, err)
		}
	}
	if err := client.Register(ctx, invite.ID, enrollment, rendezvous.Registration{Host: host, Guest: guest}); err != nil {
		t.Fatal(err)
	}
	requireStatus(client.SetRestartLease(ctx, invite.ID, guest, true), http.StatusForbidden)
	requireStatus(client.SetRestartLease(ctx, invite.ID, host, true), http.StatusConflict)
	for _, part := range []struct{ direction, credential string }{{rendezvous.Offer, guest}, {rendezvous.Answer, host}} {
		box, err := invite.Seal(part.direction, "v=0\r\ns="+part.direction)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.Publish(ctx, invite.ID, part.direction, part.credential, box); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.SetRestartLease(ctx, invite.ID, host, true); err != nil {
		t.Fatal(err)
	}
	key, err := rendezvous.NewInvitation()
	if err != nil {
		t.Fatal(err)
	}
	key.ID = invite.ID
	seal := func(direction, sdp string) []byte {
		t.Helper()
		box, err := key.Seal(direction, "v=0\r\ns="+sdp)
		if err != nil {
			t.Fatal(err)
		}
		return box
	}
	offer1 := rendezvous.RestartDirection(1, rendezvous.Offer)
	answer1 := rendezvous.RestartDirection(1, rendezvous.Answer)
	offer2 := rendezvous.RestartDirection(2, rendezvous.Offer)
	box := seal(offer1, "restart offer")
	if _, err := invite.Open(offer1, box); err == nil {
		t.Fatal("the original invitation opened a restart message")
	}
	for _, direction := range []string{answer1, offer2} {
		if _, err := key.Open(direction, box); err == nil {
			t.Fatalf("restart message was accepted as %s", direction)
		}
	}
	requireStatus(client.Publish(ctx, invite.ID, offer1, host, box), http.StatusForbidden)
	requireStatus(client.Publish(ctx, invite.ID, offer2, guest, seal(offer2, "skipped offer")), http.StatusConflict)
	awaited := make(chan error, 1)
	go func() {
		delivered, err := client.PollRestart(ctx, invite.ID, offer1, host)
		if err == nil && !bytes.Equal(box, delivered) {
			err = errors.New("restart offer changed in flight")
		}
		awaited <- err
	}()
	for range 2 {
		if err := client.Publish(ctx, invite.ID, offer1, guest, box); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-awaited; err != nil {
		t.Fatal(err)
	}
	requireStatus(client.Publish(ctx, invite.ID, offer1, guest, seal(offer1, "replacement")), http.StatusConflict)
	requireStatus(client.Publish(ctx, invite.ID, offer2, guest, seal(offer2, "premature")), http.StatusConflict)
	if err := client.Publish(ctx, invite.ID, answer1, host, seal(answer1, "restart answer")); err != nil {
		t.Fatal(err)
	}
	if err := client.Publish(ctx, invite.ID, offer2, guest, seal(offer2, "next offer")); err != nil {
		t.Fatal(err)
	}
	_, err = client.PollRestart(ctx, invite.ID, answer1, guest)
	requireStatus(err, http.StatusConflict)
	seconds.Add(int64((restartTTL - time.Second) / time.Second))
	if err := client.SetRestartLease(ctx, invite.ID, host, true); err != nil {
		t.Fatal(err)
	}
	seconds.Add(2)
	if _, err := client.Candidates(ctx, invite.ID, guest); err != nil {
		t.Fatalf("room expired despite renewal: %v", err)
	}
	seconds.Add(int64(restartTTL / time.Second))
	_, err = client.PollRestart(ctx, invite.ID, offer2, host)
	requireStatus(err, http.StatusNotFound)
}
