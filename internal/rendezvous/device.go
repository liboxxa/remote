package rendezvous

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ValidDeviceID(id string) bool {
	raw, err := hex.DecodeString(id)
	return err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == id
}

func DeviceTranscript(kind, mode, room, sender, recipient, description string) [32]byte {
	return sha256.Sum256([]byte(strings.Join([]string{
		"romate-device/1", kind, mode, room, sender, recipient, SHA256Hex([]byte(description)),
	}, "\n")))
}

func SignDevice(key *ecdsa.PrivateKey, kind, mode, room, recipient, description string) (string, error) {
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	digest := DeviceTranscript(kind, mode, room, SHA256Hex(public), recipient, description)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	encoding := base64.RawURLEncoding
	return encoding.EncodeToString(public) + "\n" + encoding.EncodeToString(signature) + "\n" + description, nil
}

func VerifyDevice(packet, kind, mode, room, recipient string) (id, description string, err error) {
	fields := strings.SplitN(packet, "\n", 3)
	if len(fields) != 3 || len(fields[0]) != 122 || len(fields[1]) > 96 || fields[2] == "" {
		return "", "", errors.New("invalid device message")
	}
	encoding := base64.RawURLEncoding.Strict()
	public, err := encoding.DecodeString(fields[0])
	if err != nil {
		return "", "", err
	}
	parsed, err := x509.ParsePKIXPublicKey(public)
	if err != nil {
		return "", "", err
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return "", "", errors.New("device key must use P-256")
	}
	signature, err := encoding.DecodeString(fields[1])
	if err != nil {
		return "", "", err
	}
	id = SHA256Hex(public)
	digest := DeviceTranscript(kind, mode, room, id, recipient, fields[2])
	if !ecdsa.VerifyASN1(key, digest[:], signature) {
		return "", "", errors.New("device identity verification failed")
	}
	return id, fields[2], nil
}
