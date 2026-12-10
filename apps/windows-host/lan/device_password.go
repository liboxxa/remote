package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	"golang.org/x/crypto/argon2"
	"golang.org/x/time/rate"
)

const devicePasswordRecord = "ROMATEP1"

type devicePassword struct {
	salt  [16]byte
	hash  [32]byte
	limit *rate.Limiter
}

func configureDevicePassword(directory string, password []byte) (*devicePassword, error) {
	path := filepath.Join(directory, "connection-password.dpapi")
	verifier := &devicePassword{limit: rate.NewLimiter(rate.Every(10*time.Second), 6)}
	if len(password) != 0 {
		if !rendezvous.ValidDirectoryPassword(password) {
			return nil, errors.New("device password requires at least 12 characters and at most 128 UTF-8 bytes, without control characters")
		}
		if _, err := rand.Read(verifier.salt[:]); err != nil {
			return nil, err
		}
		hash := verifier.derive(password)
		copy(verifier.hash[:], hash)
		clear(hash)
		if err := verifier.save(path); err != nil {
			return nil, err
		}
		return verifier, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("set a device password before enabling password connections")
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	sealed, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil {
		return nil, err
	}
	plain, err := protectDeviceKey(sealed, true)
	if err != nil {
		return nil, errors.New("cannot open the device password verifier for this Windows user")
	}
	defer clear(plain)
	data, ok := bytes.CutPrefix(plain, []byte(devicePasswordRecord))
	if !ok || len(data) != len(verifier.salt)+len(verifier.hash) {
		return nil, errors.New("invalid device password verifier")
	}
	copy(verifier.salt[:], data[:len(verifier.salt)])
	copy(verifier.hash[:], data[len(verifier.salt):])
	return verifier, nil
}

func (d *devicePassword) derive(password []byte) []byte {
	return argon2.IDKey(password, d.salt[:], 2, 19*1024, 1, 32)
}

func (d *devicePassword) matches(password []byte) bool {
	if !rendezvous.ValidDirectoryPassword(password) || !d.limit.Allow() {
		return false
	}
	hash := d.derive(password)
	defer clear(hash)
	return subtle.ConstantTimeCompare(hash, d.hash[:]) == 1
}

func (d *devicePassword) rememberedAccess(guest string) string {
	grant := hmac.New(sha256.New, d.hash[:])
	_, _ = io.WriteString(grant, "romate-fixed-password-access/1\n"+guest)
	_, _ = grant.Write(d.salt[:])
	return "rg1-" + base64.RawURLEncoding.EncodeToString(grant.Sum(nil))
}

func (d *devicePassword) authenticate(password []byte, guest string, known bool) (bool, string) {
	grant := d.rememberedAccess(guest)
	if known && subtle.ConstantTimeCompare(password, []byte(grant)) == 1 {
		return true, ""
	}
	if d.matches(password) {
		return true, grant
	}
	return false, ""
}

func (d *devicePassword) save(path string) error {
	raw := make([]byte, 0, len(devicePasswordRecord)+len(d.salt)+len(d.hash))
	raw = append(raw, devicePasswordRecord...)
	raw = append(raw, d.salt[:]...)
	raw = append(raw, d.hash[:]...)
	defer clear(raw)
	sealed, err := protectDeviceKey(raw, false)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "connection-password-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(sealed)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
