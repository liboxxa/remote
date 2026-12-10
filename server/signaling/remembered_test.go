package signaling

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func TestRememberedLoginSurvivesRestartAndRequiresFreshDeviceProof(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	device := rendezvous.SHA256Hex(public)
	file := filepath.Join(t.TempDir(), "accounts.bolt")
	signup, err := rendezvous.RandomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	d, err := OpenDirectory(file, signup)
	if err != nil {
		t.Fatal(err)
	}
	server, err := New("", ICE{}, d)
	if err != nil {
		d.Close()
		t.Fatal(err)
	}
	send := func(method, path, token, body, remember string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "https://signaling.test"+path, bytes.NewBufferString(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if remember != "" {
			req.Header.Set("X-Romate-Remember-Device", remember)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		server.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, response.Code, want)
		}
		return response.Body.Bytes()
	}
	var tokens accountTokens
	if err := json.Unmarshal(send(http.MethodPost, "/v1/accounts/signup", signup,
		`{"user":"owner","password":"synthetic-account-password"}`, device, 200), &tokens); err != nil {
		t.Fatal(err)
	}
	if tokens.Token == tokens.Remembered || !rendezvous.ValidToken(tokens.Remembered, 32) {
		t.Fatal("account did not receive a separate remembered credential")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = OpenDirectory(file, "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	server, err = New("", ICE{}, d)
	if err != nil {
		t.Fatal(err)
	}
	send(http.MethodGet, "/v1/devices", tokens.Token, "", "", 401)
	const refresh = "/v1/accounts/refresh"
	var challenge struct{ Challenge string }
	if err := json.Unmarshal(send(http.MethodPost, refresh+"/challenge", tokens.Remembered, "", "", 200), &challenge); err != nil {
		t.Fatal(err)
	}
	sign := func(signer *ecdsa.PrivateKey) string {
		t.Helper()
		hash := sha256.Sum256([]byte(tokens.Remembered))
		proof, err := rendezvous.SignDevice(signer, "account-refresh", "remembered", challenge.Challenge,
			hex.EncodeToString(hash[:]), "login")
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string]string{"proof": proof})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	wrong, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, refresh, tokens.Remembered, sign(wrong), "", 401)
	proof := sign(key)
	var reply accountTokens
	if err := json.Unmarshal(send(http.MethodPost, refresh, tokens.Remembered, proof, "", 200), &reply); err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, refresh, tokens.Remembered, proof, "", 401)
	send(http.MethodGet, "/v1/devices", reply.Token, "", "", 200)
	send(http.MethodDelete, "/v1/accounts/session", reply.Token, "", "", 204)
	send(http.MethodPost, refresh+"/challenge", tokens.Remembered, "", "", 401)
}
