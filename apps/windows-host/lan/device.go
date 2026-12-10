package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/liboxxa/romate/internal/rendezvous"
)

type hostDevice struct {
	key             *ecdsa.PrivateKey
	id              string
	bindings        string
	mode            string
	password        *devicePassword
	temporaryAccess bool
	registration    string
}

func loadHostDevice(directory string, pair bool) (*hostDevice, error) {
	bindings := filepath.Join(directory, "controllers")
	if err := os.MkdirAll(bindings, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(directory, "identity.dpapi")
	key, err := loadDeviceKey(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := createDeviceKey(path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		key, err = loadDeviceKey(path)
	}
	if err != nil {
		return nil, err
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	mode := "bound"
	if pair {
		mode = "pair"
	}
	return &hostDevice{key: key, id: rendezvous.SHA256Hex(public), bindings: bindings, mode: mode}, nil
}

func loadDeviceKey(path string) (*ecdsa.PrivateKey, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	ciphertext, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil {
		return nil, err
	}
	raw, err := protectDeviceKey(ciphertext, true)
	if err != nil {
		return nil, fmt.Errorf("open Windows device identity: %w", err)
	}
	defer clear(raw)
	key, err := x509.ParseECPrivateKey(raw)
	if err != nil {
		return nil, err
	}
	if key.Curve != elliptic.P256() {
		return nil, errors.New("invalid Windows device identity curve")
	}
	return key, nil
}

func createDeviceKey(path string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	raw, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	defer clear(raw)
	ciphertext, err := protectDeviceKey(raw, false)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "identity-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(ciphertext)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	// 同卷硬链接原子发布，避免并行启动时替换已有身份。
	return os.Link(file.Name(), path)
}

func (d *hostDevice) knows(id string) (bool, error) {
	info, err := os.Lstat(filepath.Join(d.bindings, id))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.Mode().IsRegular(), err
}

func (d *hostDevice) bind(id string) error {
	file, err := os.OpenFile(filepath.Join(d.bindings, id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		known, err := d.knows(id)
		if known || err != nil {
			return err
		}
		return errors.New("device binding path is not a regular file")
	}
	if err != nil {
		return err
	}
	return file.Close()
}

func manageDevices(directory, forget string, list bool) error {
	if directory == "" || (list && forget != "") || (forget != "" && !rendezvous.ValidDeviceID(forget)) {
		return errors.New("use -device-dir with either -list-devices or -forget-device <64-hex ID>")
	}
	bindings := filepath.Join(directory, "controllers")
	if forget != "" {
		return os.Remove(filepath.Join(bindings, forget))
	}
	files, err := os.ReadDir(bindings)
	if err != nil {
		return err
	}
	for _, entry := range files {
		if entry.Type().IsRegular() && rendezvous.ValidDeviceID(entry.Name()) {
			fmt.Println(entry.Name())
		}
	}
	return nil
}
