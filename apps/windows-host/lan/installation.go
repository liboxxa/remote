package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func installationCredential(directory, origin string) (string, error) {
	path := filepath.Join(directory, "registration-"+rendezvous.SHA256Hex([]byte(origin))+".dpapi")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := createInstallationCredential(path); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		file, err = os.Open(path)
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	sealed, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil {
		return "", err
	}
	token, err := protectDeviceKey(sealed, true)
	if err != nil {
		return "", err
	}
	defer clear(token)
	result := string(token)
	if _, _, ok := rendezvous.SplitDeviceToken(result); !ok {
		return "", errors.New("invalid stored Windows registration")
	}
	return result, nil
}

func createInstallationCredential(path string) error {
	id, err := rendezvous.RandomToken(16)
	if err != nil {
		return err
	}
	secret, err := rendezvous.RandomToken(32)
	if err != nil {
		return err
	}
	token := []byte(id + "." + secret)
	defer clear(token)
	sealed, err := protectDeviceKey(token, false)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "registration-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(sealed)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Link(file.Name(), path)
}
