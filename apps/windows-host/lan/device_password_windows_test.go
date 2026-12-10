package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDevicePasswordVerifierSurvivesRestartAndCanRotate(t *testing.T) {
	folder := t.TempDir()
	if _, err := configureDevicePassword(folder, nil); err == nil {
		t.Fatal("password access started without a verifier")
	}
	if _, err := configureDevicePassword(folder, []byte("weak")); err == nil {
		t.Fatal("a short device password was accepted")
	}
	first := []byte("Romate-verifier-one")
	second := []byte("Romate-verifier-two")
	original, err := configureDevicePassword(folder, first)
	if err != nil {
		t.Fatal(err)
	}
	if !original.matches(first) || original.matches(second) {
		t.Fatal("password verification returned the wrong result")
	}
	locked, err := os.ReadFile(filepath.Join(folder, "connection-password.dpapi"))
	if err != nil || bytes.Contains(locked, first) {
		t.Fatal("the verifier file was missing or contained plaintext")
	}
	restarted, err := configureDevicePassword(folder, nil)
	if err != nil || !restarted.matches(first) {
		t.Fatal("the protected verifier was not restored")
	}
	if _, err := configureDevicePassword(folder, second); err != nil {
		t.Fatal(err)
	}
	rotated, err := configureDevicePassword(folder, nil)
	if err != nil || rotated.matches(first) || !rotated.matches(second) {
		t.Fatal("replacing the password left the previous credential valid")
	}
	for range 4 {
		rotated.matches(first)
	}
	if rotated.matches(second) {
		t.Fatal("the password checker accepted a request after its burst limit")
	}
}
