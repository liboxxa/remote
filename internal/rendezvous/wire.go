package rendezvous

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	Path         = "/v1/rendezvous/"
	TTL          = 3 * time.Minute
	PollWait     = 10 * time.Second
	MaxSDP       = 48 * 1024
	MaxBox       = MaxSDP + 12 + 16
	Offer        = "offer"
	Answer       = "answer"
	ICE          = "ice"
	RestartLease = "lease"
	Binary       = "application/octet-stream"
)

func RestartDirection(round uint32, part string) string {
	return "restart/" + strconv.FormatUint(uint64(round), 10) + "/" + part
}

func ParseRestartDirection(value string) (uint32, string, bool) {
	path, matched := strings.CutPrefix(value, "restart/")
	count, part, separated := strings.Cut(path, "/")
	round, err := strconv.ParseUint(count, 10, 32)
	return uint32(round), part, matched && separated && err == nil && round != 0 &&
		strconv.FormatUint(round, 10) == count && (part == Offer || part == Answer)
}

type Registration struct {
	Host  string `json:"host"`
	Guest string `json:"guest"`
}

type Configuration struct {
	Servers []ICEServer `json:"iceServers"`
}

type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

type Invitation struct {
	ID   string
	Seed [32]byte
}

func NewInvitation() (Invitation, error) {
	id, err := RandomToken(16)
	invite := Invitation{ID: id}
	if err != nil {
		return Invitation{}, err
	}
	if _, err := rand.Read(invite.Seed[:]); err != nil {
		return Invitation{}, err
	}
	return invite, nil
}

func RandomToken(size int) (string, error) {
	raw := make([]byte, size)
	_, err := rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw), err
}

func ValidToken(value string, size int) bool {
	if len(value) != base64.RawURLEncoding.EncodedLen(size) {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(raw) == size
}

func Origin(value string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.ForceQuery || parsed.RawQuery != "" ||
		parsed.Fragment != "" || strings.Contains(value, "#") || parsed.RawPath != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("signaling URL must be an HTTPS origin without credentials, path or query")
	}
	return "https://" + parsed.Host, nil
}

func (i Invitation) GuestToken() (string, error) {
	key, err := i.derive("guest")
	return base64.RawURLEncoding.EncodeToString(key), err
}

func (i Invitation) Code(origin, pin string) string {
	return strings.Join([]string{
		"romate2", origin, i.ID, base64.RawURLEncoding.EncodeToString(i.Seed[:]), pin,
	}, " ")
}

func (i Invitation) derive(label string) ([]byte, error) {
	return hkdf.Key(sha256.New, i.Seed[:], []byte(i.ID), "romate2/"+label, 32)
}

func (i Invitation) cipher(direction string) (cipher.AEAD, []byte, error) {
	if _, _, restart := ParseRestartDirection(direction); direction != Offer && direction != Answer && !restart {
		return nil, nil, errors.New("unknown signaling direction")
	}
	key, err := i.derive(direction)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	return aead, []byte("romate2/" + i.ID + "/" + direction), err
}

func (i Invitation) Seal(direction, description string) ([]byte, error) {
	if len(description) == 0 || len(description) > MaxSDP {
		return nil, errors.New("invalid SDP length")
	}
	aead, aad, err := i.cipher(direction)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, []byte(description), aad), nil
}

func (i Invitation) Open(direction string, box []byte) (string, error) {
	if len(box) <= 28 || len(box) > MaxBox {
		return "", errors.New("invalid sealed SDP length")
	}
	aead, aad, err := i.cipher(direction)
	if err != nil {
		return "", err
	}
	nonce := aead.NonceSize()
	raw, err := aead.Open(nil, box[:nonce], box[nonce:], aad)
	if err != nil {
		return "", errors.New("could not authenticate encrypted SDP")
	}
	return string(raw), nil
}
