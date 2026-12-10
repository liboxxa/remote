package signaling

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func TestDirectoryRoutesSingleConnectionToAuthorizedLease(t *testing.T) {
	token := func() string {
		value, err := rendezvous.RandomToken(16)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	d, err := OpenDirectory(filepath.Join(t.TempDir(), "directory.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	handler, err := New("", ICE{}, d)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	start := func(user string) string {
		login, err := d.startAccountLogin(user, "")
		if err != nil {
			t.Fatal(err)
		}
		return login.Token
	}
	owner, second, outsider := start("owner"), start("owner"), start("outsider")
	device, host, err := d.addDevice("owner", "Test Windows")
	if err != nil {
		t.Fatal(err)
	}
	do := func(ctx context.Context, method, path, credential, body string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Header.Set("Content-Type", "application/json")
		return server.Client().Do(req)
	}
	check := func(method, path, credential, body string, status int) {
		t.Helper()
		response, err := do(context.Background(), method, path, credential, body)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("%s returned %d, want %d", method, response.StatusCode, status)
		}
	}
	lease, request := token(), token()
	queue := "/v1/devices/" + device.ID + "/connections"
	hostQueue := rendezvous.HostConnectionPath + lease
	payload := fmt.Sprintf(`{"id":"%s","lease":"%s","proof":"encrypted-request"}`, request, lease)
	check("PUT", rendezvous.PresencePath+lease, host, `{"proof":"lease-publication"}`, 204)
	check("POST", queue, outsider, payload, 404)
	check("GET", hostQueue, owner, "", 401)
	check("GET", rendezvous.HostConnectionPath+token(), host, "", 404)

	wait, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wake := make(chan error, 1)
	go func() {
		response, err := do(wait, "GET", hostQueue, host, "")
		if err == nil {
			defer response.Body.Close()
			var entry rendezvous.DirectoryRequest
			if response.StatusCode != 200 {
				err = fmt.Errorf("unexpected host poll status %d", response.StatusCode)
			} else if err = json.NewDecoder(response.Body).Decode(&entry); err == nil &&
				(entry.ID != request || entry.Proof != "encrypted-request") {
				err = fmt.Errorf("unexpected host request")
			}
		}
		wake <- err
	}()
	check("POST", queue, owner, payload, 201)
	if err := <-wake; err != nil {
		t.Fatal(err)
	}
	check("POST", queue, second, payload, 409)
	check("GET", queue+"/"+request, second, "", 404)
	check("GET", queue+"/"+request, owner, "", 204)
	check("PUT", hostQueue+"/"+request, host, `{"ready":true}`, 204)
	check("PUT", hostQueue+"/"+request, host, `{"ready":false}`, 409)
	check("GET", queue+"/"+request, owner, "", 200)
	check("DELETE", queue+"/"+request, owner, "", 204)
	check("POST", queue, owner, payload, 409)
	check("PUT", rendezvous.PresencePath+token(), host, `{"proof":"new-lease-publication"}`, 204)
	check("POST", queue, owner, payload, 409)
}
