package rendezvous

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"strings"
	"testing"
)

func TestDeviceProofBindsSessionAndSDP(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	packet, err := SignDevice(key, Offer, "pair", "room-a", "host-a", "v=0\r\n")
	if err != nil {
		t.Fatal(err)
	}
	id, sdp, err := VerifyDevice(packet, Offer, "pair", "room-a", "host-a")
	if err != nil || id != SHA256Hex(public) || sdp != "v=0\r\n" || !ValidDeviceID(id) {
		t.Fatalf("expected the signed device and SDP, got %q %q %v", id, sdp, err)
	}
	for _, test := range []struct{ packet, kind, mode, room, recipient string }{
		{packet, Answer, "pair", "room-a", "host-a"},
		{packet, Offer, "bound", "room-a", "host-a"},
		{packet, Offer, "pair", "room-b", "host-a"},
		{packet, Offer, "pair", "room-a", "host-b"},
		{strings.Replace(packet, "v=0", "v=1", 1), Offer, "pair", "room-a", "host-a"},
		{"v=0\r\n", Offer, "pair", "room-a", "host-a"},
	} {
		if _, _, err := VerifyDevice(test.packet, test.kind, test.mode, test.room, test.recipient); err == nil {
			t.Errorf("accepted altered device proof for %s %s %s %s", test.kind, test.mode, test.room, test.recipient)
		}
	}
}
