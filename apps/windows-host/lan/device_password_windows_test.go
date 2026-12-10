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
	ok, grant := original.authenticate(first, "android-a", false)
	if !ok || len(grant) != 47 {
		t.Fatal("a successful fixed password did not issue a device grant")
	}
	locked, err := os.ReadFile(filepath.Join(folder, "connection-password.dpapi"))
	if err != nil || bytes.Contains(locked, first) {
		t.Fatal("the verifier file was missing or contained plaintext")
	}
	restarted, err := configureDevicePassword(folder, nil)
	if err != nil || !restarted.matches(first) {
		t.Fatal("the protected verifier was not restored")
	}
	if ok, replacement := restarted.authenticate([]byte(grant), "android-a", true); !ok || replacement != "" {
		t.Fatal("the bound device grant did not survive a restart")
	}
	if ok, _ := restarted.authenticate([]byte(grant), "android-b", true); ok {
		t.Fatal("a different device redeemed the grant")
	}
	if ok, _ := restarted.authenticate([]byte(grant), "android-a", false); ok {
		t.Fatal("a revoked device redeemed the grant")
	}
	updated, err := configureDevicePassword(folder, second)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := updated.authenticate([]byte(grant), "android-a", true); ok {
		t.Fatal("rotating the fixed password retained its device grants")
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
