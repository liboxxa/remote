package rendezvous

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestDirectorySeedBoundToLeaseAndPeers(t *testing.T) {
	host, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostPublic, err := DirectoryPublicKey(host)
	if err != nil {
		t.Fatal(err)
	}
	guestPublic, err := DirectoryPublicKey(guest)
	if err != nil {
		t.Fatal(err)
	}
	digest := DirectorySeedContext("lease-a", "room-a", "host-a", "guest-a")
	aead, err := directoryCipher(guest, hostPublic, digest)
	if err != nil {
		t.Fatal(err)
	}
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, aead.NonceSize())
	box := aead.Seal(nonce, nonce, seed[:], digest[:])
	encode := func() string { return guestPublic + "\n" + base64.RawURLEncoding.EncodeToString(box) }
	opened, err := OpenDirectorySeed(host, encode(), digest)
	if err != nil || opened != seed {
		t.Fatalf("could not open the valid directory invitation: %v", err)
	}
	for _, alternate := range [][32]byte{
		DirectorySeedContext("lease-b", "room-a", "host-a", "guest-a"),
		DirectorySeedContext("lease-a", "room-b", "host-a", "guest-a"),
		DirectorySeedContext("lease-a", "room-a", "host-b", "guest-a"),
		DirectorySeedContext("lease-a", "room-a", "host-a", "guest-b"),
	} {
		if _, err := OpenDirectorySeed(host, encode(), alternate); err == nil {
			t.Fatal("seed accepted under the wrong lease, room or identity")
		}
	}
	box[len(box)-1] ^= 1
	if _, err := OpenDirectorySeed(host, encode(), digest); err == nil {
		t.Fatal("tampered directory seed accepted")
	}
}
