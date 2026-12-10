package rendezvous

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"strings"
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
	opened, password, err := OpenDirectoryEnvelope(host, encode(), digest, false)
	if err != nil || opened != seed || password != nil {
		t.Fatalf("could not open the valid directory invitation: %v", err)
	}
	if opened, password, err := OpenDirectoryEnvelope(host, encode(), digest, true); err != nil || opened != seed || password != nil {
		t.Fatal("a password-enabled host must still accept a separate attended request")
	}
	for _, alternate := range [][32]byte{
		DirectorySeedContext("lease-b", "room-a", "host-a", "guest-a"),
		DirectorySeedContext("lease-a", "room-b", "host-a", "guest-a"),
		DirectorySeedContext("lease-a", "room-a", "host-b", "guest-a"),
		DirectorySeedContext("lease-a", "room-a", "host-a", "guest-b"),
	} {
		if _, _, err := OpenDirectoryEnvelope(host, encode(), alternate, false); err == nil {
			t.Fatal("seed accepted under the wrong lease, room or identity")
		}
	}
	box[len(box)-1] ^= 1
	if _, _, err := OpenDirectoryEnvelope(host, encode(), digest, false); err == nil {
		t.Fatal("tampered directory seed accepted")
	}
	if _, _, err := OpenDirectoryEnvelope(host, guestPublic+"\n"+strings.Repeat("\n", 80), digest, false); err == nil {
		t.Fatal("invalid decoded ciphertext length accepted")
	}
}

func TestDirectoryPasswordEnvelopeIsBoundAndIsNeverAnInvite(t *testing.T) {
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
	public, err := DirectoryPublicKey(guest)
	if err != nil {
		t.Fatal(err)
	}
	digest := DirectorySeedContext("lease", "room", "host", "guest")
	aead, err := directoryCipher(guest, hostPublic, digest)
	if err != nil {
		t.Fatal(err)
	}
	message := make([]byte, 32+1+DirectoryPasswordMax)
	if _, err := rand.Read(message[:32]); err != nil {
		t.Fatal(err)
	}
	password := []byte("Password-合成-123🧪")
	message[32] = byte(len(password))
	copy(message[33:], password)
	encode := func() string {
		nonce := make([]byte, aead.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			t.Fatal(err)
		}
		return public + "\n" + base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, message, digest[:]))
	}
	envelope := encode()
	seed, supplied, err := OpenDirectoryEnvelope(host, envelope, digest, true)
	if err != nil || !bytes.Equal(seed[:], message[:32]) || !bytes.Equal(supplied, password) {
		t.Fatal("password envelope did not open with its bound context")
	}
	if _, _, err := OpenDirectoryEnvelope(host, envelope, digest, false); err == nil {
		t.Fatal("password envelope fell back to the attended protocol")
	}
	otherLease := DirectorySeedContext("other", "room", "host", "guest")
	if _, _, err := OpenDirectoryEnvelope(host, envelope, otherLease, true); err == nil {
		t.Fatal("password envelope replayed against another lease")
	}
	message[32] = 255
	if _, _, err := OpenDirectoryEnvelope(host, encode(), digest, true); err == nil {
		t.Fatal("invalid password length was accepted")
	}
}
