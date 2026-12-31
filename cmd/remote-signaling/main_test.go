package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadSecretFromMountedFile(t *testing.T) {
	const name = "REMOTE_TEST_SECRET"
	t.Setenv(name, "")
	t.Setenv(name+"_FILE", "")
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("laboratory-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(name+"_FILE", path)
	if secret, err := readSecret(name); err != nil || secret != "laboratory-secret" {
		t.Fatalf("mounted secret was not read: error=%v", err)
	}
	t.Setenv(name, "ambiguous")
	if _, err := readSecret(name); err == nil {
		t.Fatal("ambiguous secret sources were accepted")
	}
	t.Setenv(name, "")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 129)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSecret(name); err == nil {
		t.Fatal("oversized secret file was accepted")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if secret, err := readSecret(name); err != nil || secret != "" {
		t.Fatalf("an empty optional secret file was rejected: %v", err)
	}
}

func TestLegacySecretDoesNotOverrideCurrentSettings(t *testing.T) {
	const key = "REMOTE_EXAMPLE_SECRET"
	t.Setenv("ROMATE_EXAMPLE_SECRET", "previous")
	if secret, err := readSecret(key); err != nil || secret != "previous" {
		t.Fatal("existing deployment lost its secret")
	}
	t.Setenv("ROMATE_EXAMPLE_SECRET_FILE", "does-not-exist")
	if _, err := readSecret(key); err == nil {
		t.Fatal("ambiguous previous settings were accepted")
	}
	t.Setenv(key, "")
	if secret, err := readSecret(key); err != nil || secret != "" {
		t.Fatal("explicitly disabled secret fell back to previous settings")
	}
	t.Setenv(key, "current")
	if secret, err := readSecret(key); err != nil || secret != "current" {
		t.Fatal("current settings did not take precedence")
	}
}
