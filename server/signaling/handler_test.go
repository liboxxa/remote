package signaling

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func token(t *testing.T) string {
	t.Helper()
	result, err := rendezvous.RandomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSessionOverTLS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	enrollment, host, secret := token(t), token(t), token(t)
	ice, err := NewICE("stun:example.org:3478", "turn:example.org:3478?transport=udp", secret)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(enrollment, ice, nil)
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
	registration := rendezvous.Registration{Host: host, Guest: guest}
	if err := client.Register(ctx, invite.ID, guest, registration); err == nil {
		t.Fatal("guest registered a room")
	}
	if err := client.Register(ctx, invite.ID, enrollment, registration); err != nil {
		t.Fatal(err)
	}
	if err := client.Register(ctx, invite.ID, enrollment, registration); err == nil {
		t.Fatal("registration replaced an existing room")
	}
	if _, err := client.Candidates(ctx, invite.ID, enrollment); err == nil {
		t.Fatal("enrollment accessed room ICE credentials")
	}

	hc, err := client.Candidates(ctx, invite.ID, host)
	if err != nil {
		t.Fatal(err)
	}
	gc, err := client.Candidates(ctx, invite.ID, guest)
	if err != nil {
		t.Fatal(err)
	}
	if len(hc.Servers) != 2 || len(gc.Servers) != 2 || hc.Servers[1].Username == gc.Servers[1].Username {
		t.Fatal("missing or shared TURN credentials")
	}
	cred := gc.Servers[1]
	expectedUser := "1700001080:" + invite.ID + "-guest"
	if cred.Username != expectedUser {
		t.Fatalf("unexpected temporary TURN identity: %q", cred.Username)
	}
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(expectedUser))
	if cred.Credential != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("incorrect Coturn REST credential")
	}

	answer, err := invite.Seal(rendezvous.Answer, "v=0\r\ns=answer")
	if err != nil {
		t.Fatal(err)
	}
	if client.Publish(ctx, invite.ID, rendezvous.Answer, host, answer) == nil {
		t.Fatal("answer published before offer")
	}
	offer, err := invite.Seal(rendezvous.Offer, "v=0\r\ns=offer")
	if err != nil {
		t.Fatal(err)
	}
	if client.Publish(ctx, invite.ID, rendezvous.Offer, host, offer) == nil {
		t.Fatal("host wrote guest role")
	}
	answerResult := make(chan error, 1)
	go func() {
		data, err := client.Await(ctx, invite.ID, rendezvous.Answer, guest)
		if err == nil && !bytes.Equal(data, answer) {
			err = errors.New("answer was changed in flight")
		}
		answerResult <- err
	}()
	if err := client.Publish(ctx, invite.ID, rendezvous.Offer, guest, offer); err != nil {
		t.Fatal(err)
	}
	if err := client.Publish(ctx, invite.ID, rendezvous.Offer, guest, offer); err != nil {
		t.Fatal("exact retry rejected:", err)
	}
	changed := append([]byte(nil), offer...)
	changed[0] ^= 1
	if client.Publish(ctx, invite.ID, rendezvous.Offer, guest, changed) == nil {
		t.Fatal("offer overwritten")
	}
	if client.Publish(ctx, invite.ID, rendezvous.Answer, guest, answer) == nil {
		t.Fatal("guest wrote host role")
	}
	box, err := client.Await(ctx, invite.ID, rendezvous.Offer, host)
	if err != nil || !bytes.Equal(box, offer) {
		t.Fatalf("offer forwarding: %v", err)
	}
	if err := client.Publish(ctx, invite.ID, rendezvous.Answer, host, answer); err != nil {
		t.Fatal(err)
	}
	if err := <-answerResult; err != nil {
		t.Fatal(err)
	}

	seconds.Add(int64(rendezvous.TTL.Seconds()))
	handler.Sweep()
	if _, err := client.Candidates(ctx, invite.ID, guest); err == nil {
		t.Fatal("expired room still available")
	}
}

func TestTLSRequiredAndEnrollmentValidated(t *testing.T) {
	if _, err := New(strings.Repeat("!", 43), ICE{}, nil); err == nil {
		t.Fatal("invalid enrollment token accepted")
	}
	handler, err := New(token(t), ICE{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result := httptest.NewRecorder()
	handler.ServeHTTP(result, httptest.NewRequest(http.MethodGet, "http://example.org/healthz", nil))
	if result.Code != http.StatusNotFound {
		t.Fatal("plaintext HTTP accepted")
	}
}
