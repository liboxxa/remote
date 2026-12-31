package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

const (
	maxDescription = 48 * 1024
	invitationTTL  = 2 * time.Minute
)

type offer struct {
	SDP     string `json:"sdp"`
	Version int    `json:"version"`
}

type pairServer struct {
	token   [32]byte
	expires time.Time
	approve func(context.Context, string, string) bool
	answer  func(context.Context, string) (string, error)
	claimed atomic.Bool
}

func newPairServer(approve func(context.Context, string, string) bool,
	answer func(context.Context, string) (string, error)) (*pairServer, error) {
	server := &pairServer{expires: time.Now().Add(invitationTTL), approve: approve, answer: answer}
	if _, err := rand.Read(server.token[:]); err != nil {
		return nil, err
	}
	return server, nil
}

func (s *pairServer) invitation(address, fingerprint string) string {
	return strings.Join([]string{
		"remote1", address, base64.RawURLEncoding.EncodeToString(s.token[:]), fingerprint,
	}, " ")
}

func (s *pairServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || r.URL.Path != "/v1/offer" || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	encoded, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(encoded) != base64.RawURLEncoding.EncodedLen(len(s.token)) {
		http.Error(w, "invalid invitation", http.StatusUnauthorized)
		return
	}
	supplied, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || subtle.ConstantTimeCompare(s.token[:], supplied) != 1 ||
		!time.Now().Before(s.expires) {
		http.Error(w, "invalid invitation", http.StatusUnauthorized)
		return
	}

	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDescription))
	decoder.DisallowUnknownFields()
	var request offer
	if err := decoder.Decode(&request); err != nil || decoder.Decode(new(any)) != io.EOF ||
		request.Version != 1 || request.SDP == "" {
		http.Error(w, "invalid offer", http.StatusBadRequest)
		return
	}

	if !time.Now().Before(s.expires) {
		http.Error(w, "invalid invitation", http.StatusUnauthorized)
		return
	}
	if !s.claimed.CompareAndSwap(false, true) {
		http.Error(w, "invitation already used", http.StatusConflict)
		return
	}

	digest := sha256.Sum256([]byte(request.SDP))
	confirm := hex.EncodeToString(digest[:4])
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !s.approve(r.Context(), peer, confirm) || r.Context().Err() != nil {
		http.Error(w, "connection declined", http.StatusForbidden)
		return
	}

	answer, err := s.answer(r.Context(), request.SDP)
	if err != nil {
		http.Error(w, "offer could not be negotiated", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(offer{SDP: answer, Version: 1})
}

func makeCertificate(ip net.IP) (tls.Certificate, string, error) {
	if ip.To4() == nil {
		return tls.Certificate{}, "", errors.New("an IPv4 address is required")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber:          serial,
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		IPAddresses:           []net.IP{ip},
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	digest := sha256.Sum256(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(digest[:]), nil
}
