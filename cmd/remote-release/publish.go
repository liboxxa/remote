package main

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func publishCommand(flags *flag.FlagSet, args []string) error {
	config := flags.String("config", "", "client JSON configuration containing the public release key")
	packages := flags.String("packages", "", "staging directory containing the signed manifest and both packages")
	web := flags.String("dir", "", "existing public release directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *config == "" || *packages == "" || *web == "" {
		return errors.New("publish requires -config, -packages and -dir")
	}
	key, err := publicKey(*config)
	if err != nil {
		return err
	}
	return publish(key, *packages, *web)
}

func readBounded(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds the allowed length", filepath.Base(path))
	}
	return data, nil
}

func publicKey(path string) (*rsa.PublicKey, error) {
	input, err := readBounded(path, 4096)
	if err != nil {
		return nil, err
	}
	var config struct {
		Modulus string `json:"modulus"`
	}
	if err := json.Unmarshal(input, &config); err != nil {
		return nil, err
	}
	modulus, err := base64.StdEncoding.DecodeString(config.Modulus)
	if err != nil || len(modulus) != 384 || modulus[0] < 128 || modulus[383]&1 == 0 {
		return nil, errors.New("invalid RSA release public key")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: 65537}, nil
}

func verifyManifest(data []byte, key *rsa.PublicKey) (release, error) {
	var result release
	signatureLine, payload, found := bytes.Cut(data, []byte{'\n'})
	if !found || len(signatureLine) != 512 || !utf8.Valid(payload) {
		return result, errors.New("invalid release manifest envelope")
	}
	signature, err := base64.StdEncoding.DecodeString(string(signatureLine))
	hash := sha256.Sum256(payload)
	if err != nil || rsa.VerifyPKCS1v15(key, crypto.SHA256, hash[:], signature) != nil {
		return result, errors.New("invalid release manifest signature")
	}
	if err := json.Unmarshal(payload, &result); err != nil {
		return result, err
	}
	if _, err := versionOrder(result.Version); err != nil || result.Schema != 1 || result.AndroidCode < 1 ||
		result.AndroidCode > 2100000000 || len(result.Notes) > 4096 || strings.ContainsRune(result.Notes, 0) {
		return result, errors.New("invalid release manifest fields")
	}
	for _, info := range []packageInfo{result.Windows, result.Android} {
		if info.Size < 1 || info.Size > maxPackageSize || !fingerprintPattern.MatchString(info.SHA256) {
			return result, errors.New("invalid package length or SHA-256")
		}
	}
	return result, nil
}

func publish(key *rsa.PublicKey, source, web string) error {
	input, err := readBounded(filepath.Join(source, "latest.rmu"), manifestLimit)
	if err != nil {
		return err
	}
	next, err := verifyManifest(input, key)
	if err != nil {
		return err
	}

	lockPath := filepath.Join(web, ".publish.lock")
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("acquire release publication lock: %w", err)
	}
	defer os.Remove(lockPath)
	if _, err := fmt.Fprintf(lock, "%d\n", os.Getpid()); err != nil {
		lock.Close()
		return err
	}
	if err := lock.Close(); err != nil {
		return err
	}

	activePath := filepath.Join(web, "latest.rmu")
	active, err := readBounded(activePath, manifestLimit)
	switch {
	case err == nil:
		previous, err := verifyManifest(active, key)
		if err != nil {
			return fmt.Errorf("verify published manifest: %w", err)
		}
		if !bytes.Equal(input, active) {
			currentVersion, _ := versionOrder(previous.Version)
			nextVersion, _ := versionOrder(next.Version)
			if nextVersion <= currentVersion || next.AndroidCode <= previous.AndroidCode {
				return errors.New("new publications must increase both the release version and Android versionCode")
			}
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}

	names := []string{"Remote-" + next.Version + "-x64.msi", "Remote-" + next.Version + "-Android.apk"}
	var staged [2]string
	for index, info := range []packageInfo{next.Windows, next.Android} {
		name := names[index]
		// A package that was already reachable under the legacy URL cannot
		// be replaced with different bytes by publishing its new spelling.
		legacy := "Romate-" + strings.TrimPrefix(name, "Remote-")
		if _, err := alreadyPublished(filepath.Join(web, legacy), info); err != nil {
			return fmt.Errorf("%s: %w", legacy, err)
		}
		path, err := stagePackage(filepath.Join(source, name), filepath.Join(web, name), info)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		staged[index] = path
		if path != "" {
			defer os.Remove(path)
		}
	}
	for index, path := range staged {
		if path != "" {
			if err := os.Link(path, filepath.Join(web, names[index])); err != nil {
				return fmt.Errorf("make %s available: %w", names[index], err)
			}
		}
	}
	if bytes.Equal(input, active) {
		return nil
	}

	manifest, err := os.CreateTemp(web, ".publish-manifest-*")
	if err != nil {
		return err
	}
	defer os.Remove(manifest.Name())
	_, err = manifest.Write(input)
	if err = errors.Join(err, sealPublishedFile(manifest)); err != nil {
		return err
	}
	return os.Rename(manifest.Name(), activePath)
}

func alreadyPublished(destination string, expected packageInfo) (bool, error) {
	info, err := os.Lstat(destination)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("published path is not a regular file")
	}
	actual, err := describe(destination)
	if err != nil {
		return false, err
	}
	if actual != expected {
		return false, errors.New("published package names are immutable")
	}
	return true, nil
}

func stagePackage(source, destination string, expected packageInfo) (string, error) {
	if exists, err := alreadyPublished(destination, expected); err != nil || exists {
		return "", err
	}
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if sourceInfo, err := in.Stat(); err != nil || !sourceInfo.Mode().IsRegular() || sourceInfo.Size() != expected.Size {
		return "", errors.New("installer length does not match the signed manifest")
	}
	out, err := os.CreateTemp(filepath.Dir(destination), ".publish-package-*")
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, expected.Size+1))
	if err != nil || size != expected.Size || hex.EncodeToString(hash.Sum(nil)) != expected.SHA256 {
		out.Close()
		os.Remove(out.Name())
		return "", errors.New("installer digest does not match the signed manifest")
	}
	if err := sealPublishedFile(out); err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

func sealPublishedFile(file *os.File) error {
	return errors.Join(file.Chmod(0644), file.Sync(), file.Close())
}
