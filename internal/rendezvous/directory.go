package rendezvous

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DirectoryMode         = "bound"
	DirectoryKeyKind      = "directory-key"
	DirectoryRequestKind  = "directory-request"
	DirectoryPairKind     = "directory-pair"
	HostConnectionPath    = "/v1/host/connections/"
	MaxDirectoryProof     = 768
	DirectoryPasswordMode = "password/1"
	DirectoryPasswordMax  = 128
)

type DirectoryPublication struct {
	Proof string `json:"proof"`
}

type DirectoryRequest struct {
	ID    string `json:"id"`
	Proof string `json:"proof"`
}

type DirectoryDecision struct {
	Ready bool `json:"ready"`
}

func DirectoryPublicKey(key *ecdh.PrivateKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(key.PublicKey())
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(der), nil
}

func DirectorySeedContext(lease, room, host, guest string) [32]byte {
	return sha256.Sum256([]byte(strings.Join([]string{"romate-directory-seed/1", lease, room, host, guest}, "\n")))
}

func directoryCipher(key *ecdh.PrivateKey, public string, digest [32]byte) (cipher.AEAD, error) {
	if len(public) != 122 {
		return nil, errors.New("invalid directory ephemeral key length")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(public)
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		return nil, err
	}
	peer, ok := parsed.(*ecdsa.PublicKey)
	if !ok || peer.Curve.Params().BitSize != 256 {
		return nil, errors.New("invalid directory key type")
	}
	ecdhKey, err := peer.ECDH()
	if err != nil {
		return nil, err
	}
	secret, err := key.ECDH(ecdhKey)
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	material, err := hkdf.Key(sha256.New, secret, digest[:], "romate-directory-seed/1", 32)
	if err != nil {
		return nil, err
	}
	defer clear(material)
	block, err := aes.NewCipher(material)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ValidDirectoryPassword applies the same policy to enrollment and received passwords.
func ValidDirectoryPassword(password []byte) bool {
	if len(password) > DirectoryPasswordMax || !utf8.Valid(password) || utf8.RuneCount(password) < 12 {
		return false
	}
	for len(password) != 0 {
		character, size := utf8.DecodeRune(password)
		if unicode.IsControl(character) {
			return false
		}
		password = password[size:]
	}
	return true
}

func SealDirectoryEnvelope(key *ecdh.PrivateKey, public string, digest [32]byte, seed [32]byte, password []byte) (string, error) {
	if len(password) != 0 && !ValidDirectoryPassword(password) {
		return "", errors.New("invalid device connection password")
	}
	aead, err := directoryCipher(key, public, digest)
	if err != nil {
		return "", err
	}
	ephemeral, err := DirectoryPublicKey(key)
	if err != nil {
		return "", err
	}
	size := len(seed)
	if len(password) != 0 {
		size += 1 + DirectoryPasswordMax
	}
	message := make([]byte, size)
	copy(message, seed[:])
	if len(password) != 0 {
		message[len(seed)] = byte(len(password))
		copy(message[len(seed)+1:], password)
	}
	defer clear(message)
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	box := aead.Seal(nonce, nonce, message, digest[:])
	return ephemeral + "\n" + base64.RawURLEncoding.EncodeToString(box), nil
}

func OpenDirectoryEnvelope(key *ecdh.PrivateKey, envelope string, digest [32]byte, allowPassword bool) ([32]byte, []byte, error) {
	var seed [32]byte
	public, box, ok := strings.Cut(envelope, "\n")
	const nonceAndTagSize = 12 + 16
	passwordMode := len(box) != base64.RawURLEncoding.EncodedLen(len(seed)+nonceAndTagSize)
	if !ok || passwordMode && !allowPassword {
		return seed, nil, errors.New("invalid directory envelope mode")
	}
	size := len(seed)
	if passwordMode {
		size += 1 + DirectoryPasswordMax
	}
	if len(box) != base64.RawURLEncoding.EncodedLen(size+nonceAndTagSize) {
		return seed, nil, errors.New("invalid directory envelope length")
	}
	encrypted, err := base64.RawURLEncoding.Strict().DecodeString(box)
	if err != nil {
		return seed, nil, err
	}
	if len(encrypted) != size+nonceAndTagSize {
		return seed, nil, errors.New("invalid directory ciphertext length")
	}
	aead, err := directoryCipher(key, public, digest)
	if err != nil {
		return seed, nil, err
	}
	nonceSize := aead.NonceSize()
	raw, err := aead.Open(nil, encrypted[:nonceSize], encrypted[nonceSize:], digest[:])
	if err != nil || len(raw) != size {
		clear(raw)
		return seed, nil, errors.New("could not authenticate directory envelope")
	}
	defer clear(raw)
	var password []byte
	if passwordMode {
		count := int(raw[len(seed)])
		if count < 12 || count > DirectoryPasswordMax {
			return seed, nil, errors.New("invalid device connection password")
		}
		field := raw[len(seed)+1 : len(seed)+1+count]
		if !ValidDirectoryPassword(field) {
			return seed, nil, errors.New("invalid device connection password")
		}
		password = append(password, field...)
	}
	copy(seed[:], raw)
	return seed, password, nil
}
