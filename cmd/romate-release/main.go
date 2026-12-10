// romate-release 生成离线签名清单，并发布和分发已签名的安装包。
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxPackageSize = 128 << 20

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$`)
var fingerprintPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

const publicKeyPinPrefix = "spki-sha256:"

type packageInfo struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type release struct {
	Schema      int         `json:"schema"`
	Version     string      `json:"version"`
	AndroidCode int         `json:"androidCode"`
	Notes       string      `json:"notes"`
	Windows     packageInfo `json:"windows"`
	Android     packageInfo `json:"android"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("use romate-release init, config, sign, publish, or serve (append -h for options)")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	if args[0] == "serve" {
		return serveCommand(flags, args[1:])
	}
	if args[0] == "publish" {
		return publishCommand(flags, args[1:])
	}
	keyPath := flags.String("key", "", "path to the private RSA release key")
	switch args[0] {
	case "init":
		if err := parse(flags, args[1:], keyPath); err != nil {
			return err
		}
		return createKey(*keyPath)
	case "config":
		base := flags.String("base", "", "HTTPS release directory with a trailing slash")
		pin := flags.String("pin", "", "optional SHA-256 of the exact HTTPS test certificate")
		spkiCert := flags.String("spki-cert", "", "optional public PEM certificate to pin its TLS public key")
		if err := parse(flags, args[1:], keyPath); err != nil {
			return err
		}
		certificatePin := *pin
		if certificatePin != "" && !fingerprintPattern.MatchString(certificatePin) {
			return errors.New("invalid TLS certificate fingerprint")
		}
		if *spkiCert != "" {
			if certificatePin != "" {
				return errors.New("use only one of -pin and -spki-cert")
			}
			var err error
			certificatePin, err = certificatePublicKeyPin(*spkiCert)
			if err != nil {
				return err
			}
		}
		key, err := readKey(*keyPath)
		if err != nil {
			return err
		}
		return writeConfig(os.Stdout, key.PublicKey, *base, certificatePin)
	case "sign":
		dir := flags.String("packages", "", "directory containing both installer packages")
		version := flags.String("version", "", "three-part release version")
		code := flags.Int("android-code", 0, "versionCode embedded in the Android package")
		notes := flags.String("notes", "", "UTF-8 release notes file")
		if err := parse(flags, args[1:], keyPath); err != nil {
			return err
		}
		return sign(*keyPath, *dir, *version, *code, *notes)
	default:
		return errors.New("unknown command")
	}
}

func parse(flags *flag.FlagSet, args []string, keyPath *string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *keyPath == "" || flags.NArg() != 0 {
		return errors.New("specify -key and use named options")
	}
	return nil
}

func createKey(path string) error {
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return err
	}
	keyFile, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = pem.Encode(keyFile, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return errors.Join(err, keyFile.Close())
}

func readKey(path string) (*rsa.PrivateKey, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	bytes, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil {
		return nil, err
	}
	block, remaining := pem.Decode(bytes)
	if len(bytes) > 8192 || block == nil || block.Type != "RSA PRIVATE KEY" || strings.TrimSpace(string(remaining)) != "" {
		return nil, errors.New("invalid release key")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil || key.N.BitLen() != 3072 || key.E != 65537 {
		return nil, errors.New("expected a 3072-bit RSA release key with exponent 65537")
	}
	return key, nil
}

func certificatePublicKeyPin(path string) (string, error) {
	input, err := readBounded(path, 64<<10)
	if err != nil {
		return "", err
	}
	block, remaining := pem.Decode(input)
	if block == nil || block.Type != "CERTIFICATE" || strings.TrimSpace(string(remaining)) != "" {
		return "", errors.New("expected one public PEM certificate")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(certificate.RawSubjectPublicKeyInfo)
	return publicKeyPinPrefix + hex.EncodeToString(digest[:]), nil
}

func writeConfig(out io.Writer, key rsa.PublicKey, base, pin string) error {
	endpoint, err := url.Parse(base)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		len(base) > 512 || !strings.HasSuffix(endpoint.EscapedPath(), "/") {
		return errors.New("expected an HTTPS release directory with a trailing slash")
	}
	return json.NewEncoder(out).Encode(map[string]string{
		"base": base, "modulus": base64.StdEncoding.EncodeToString(key.N.Bytes()), "pin": pin,
	})
}

func sign(keyPath, dir, version string, code int, notesPath string) error {
	if _, err := versionOrder(version); err != nil || dir == "" || code < 1 || code > 2100000000 {
		return errors.New("specify the packages directory, a valid installer version, and an Android versionCode")
	}
	key, err := readKey(keyPath)
	if err != nil {
		return err
	}
	f, err := os.Open(notesPath)
	if err != nil {
		return err
	}
	notes, err := io.ReadAll(io.LimitReader(f, 4097))
	f.Close()
	if err != nil || len(notes) > 4096 || !utf8.Valid(notes) || strings.ContainsRune(string(notes), 0) {
		return errors.New("release notes must be at most 4096 bytes of UTF-8 text")
	}
	windows, err := describe(filepath.Join(dir, "Romate-"+version+"-x64.msi"))
	if err != nil {
		return err
	}
	android, err := describe(filepath.Join(dir, "Romate-"+version+"-Android.apk"))
	if err != nil {
		return err
	}
	payload, err := json.Marshal(release{
		Schema: 1, Version: version, AndroidCode: code, Notes: string(notes), Windows: windows, Android: android,
	})
	if err != nil {
		return err
	}
	hash := sha256.Sum256(payload)
	signature, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, hash[:])
	if err != nil {
		return err
	}
	candidate, err := os.CreateTemp(dir, ".latest-*")
	if err != nil {
		return err
	}
	defer os.Remove(candidate.Name())
	_, err = fmt.Fprintf(candidate, "%s\n%s", base64.StdEncoding.EncodeToString(signature), payload)
	if err = errors.Join(err, candidate.Close()); err != nil {
		return err
	}
	return os.Rename(candidate.Name(), filepath.Join(dir, "latest.rmu"))
}

func versionOrder(version string) (uint32, error) {
	if !versionPattern.MatchString(version) {
		return 0, errors.New("invalid release version")
	}
	var code uint32
	for i, part := range strings.Split(version, ".") {
		number, _ := strconv.Atoi(part)
		if number > [...]int{255, 255, 65535}[i] {
			return 0, errors.New("version exceeds Windows Installer limits")
		}
		code |= uint32(number) << [...]uint{24, 16, 0}[i]
	}
	return code, nil
}

func describe(path string) (packageInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return packageInfo{}, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, maxPackageSize+1))
	if err != nil {
		return packageInfo{}, err
	}
	if size == 0 || size > maxPackageSize {
		return packageInfo{}, errors.New("package is empty or exceeds 128 MiB")
	}
	return packageInfo{Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}
