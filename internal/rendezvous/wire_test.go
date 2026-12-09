package rendezvous

import (
	"bytes"
	"testing"
)

func TestSealedDescriptionsAreBoundToRoomAndDirection(t *testing.T) {
	invite, err := NewInvitation()
	if err != nil {
		t.Fatal(err)
	}
	const sdp = "v=0\r\na=fingerprint:sha-256 01:02\r\n"
	sealed, err := invite.Seal(Offer, sdp)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := invite.Open(Offer, sealed)
	if err != nil || opened != sdp {
		t.Fatalf("round trip: %q %v", opened, err)
	}
	repeated, err := invite.Seal(Offer, sdp)
	if err != nil || bytes.Equal(sealed, repeated) {
		t.Fatal("a repeat must have a new nonce")
	}
	if _, err := invite.Open(Answer, sealed); err == nil {
		t.Fatal("reflected offer was accepted")
	}
	other, err := NewInvitation()
	if err != nil {
		t.Fatal(err)
	}
	other.Seed = invite.Seed
	if _, err := other.Open(Offer, sealed); err == nil {
		t.Fatal("copied offer was accepted for another room")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := invite.Open(Offer, sealed); err == nil {
		t.Fatal("modified offer was accepted")
	}
}

func TestOrigin(t *testing.T) {
	if got, err := Origin("https://example.org:8443/"); got != "https://example.org:8443" || err != nil {
		t.Fatalf("valid origin rejected: %q %v", got, err)
	}
	for _, value := range []string{
		"http://example.org", "https://example.org/path", "https://admin@example.org",
		"https://example.org?", "https://example.org#", "https://example.org/%2f",
	} {
		if _, err := Origin(value); err == nil {
			t.Fatalf("invalid origin accepted: %q", value)
		}
	}
}
