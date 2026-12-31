package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishKeepsPreviousReleaseUntilBothPackagesValidate(t *testing.T) {
	root := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "key.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key),
	}), 0600); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(root, "notes")
	if err := os.WriteFile(notes, []byte("Remote release"), 0600); err != nil {
		t.Fatal(err)
	}
	prepare := func(version string, code int) string {
		t.Helper()
		dir := filepath.Join(root, version)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, suffix := range []string{"x64.msi", "Android.apk"} {
			if err := os.WriteFile(filepath.Join(dir, "Remote-"+version+"-"+suffix), []byte(version+" "+suffix), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := sign(keyPath, dir, version, code, notes); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	old := prepare("0.1.20", 20)
	next := prepare("0.1.21", 21)
	web := filepath.Join(root, "web")
	if err := os.Mkdir(web, 0700); err != nil {
		t.Fatal(err)
	}
	if err := publish(&key.PublicKey, old, web); err != nil {
		t.Fatal(err)
	}
	assertManifest := func(dir string) {
		t.Helper()
		active, err := os.ReadFile(filepath.Join(web, "latest.rmu"))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(dir, "latest.rmu"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(active, want) {
			t.Fatal("unexpected public manifest")
		}
	}
	apk := filepath.Join(next, "Remote-0.1.21-Android.apk")
	if err := os.WriteFile(apk, []byte("0.1.21 Android.axx"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(&key.PublicKey, next, web); err == nil {
		t.Fatal("tampered package was accepted")
	}
	assertManifest(old)
	if _, err := os.Stat(filepath.Join(web, "Remote-0.1.21-x64.msi")); !os.IsNotExist(err) {
		t.Fatalf("valid sibling package was exposed before the corrupted package was rejected: %v", err)
	}
	if err := os.WriteFile(apk, []byte("0.1.21 Android.apk"), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(web, "Romate-0.1.21-Android.apk")
	if err := os.WriteFile(legacy, []byte("different old package"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(&key.PublicKey, next, web); err == nil {
		t.Fatal("publishing under a new name changed an immutable legacy URL")
	}
	assertManifest(old)
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	if err := publish(&key.PublicKey, next, web); err != nil {
		t.Fatal(err)
	}
	assertManifest(next)
	if err := publish(&key.PublicKey, next, web); err != nil {
		t.Fatalf("exact retry failed: %v", err)
	}
	if err := publish(&key.PublicKey, old, web); err == nil {
		t.Fatal("older release was accepted")
	}
	assertManifest(next)
}
