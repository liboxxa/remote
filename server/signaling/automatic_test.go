package signaling

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func TestAutomaticRegistrationAndScopedDeviceLinks(t *testing.T) {
	d, err := OpenDirectory(filepath.Join(t.TempDir(), "directory.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.EnableAutomaticDevices()
	handler, err := New("", ICE{}, d)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	client := rendezvous.Client{Origin: server.URL, HTTP: server.Client()}
	random := func(size int) string {
		t.Helper()
		token, err := rendezvous.RandomToken(size)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	request := func(method, path, token, payload string, want int, reply any) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if payload != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		result, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer result.Body.Close()
		if result.StatusCode != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, result.StatusCode, want)
		}
		if reply != nil {
			if err := json.NewDecoder(result.Body).Decode(reply); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx := context.Background()
	firstID := random(16)
	firstToken, secondToken := firstID+"."+random(32), random(16)+"."+random(32)
	var dashboards []rendezvous.HostDashboard
	for _, token := range []string{firstToken, secondToken, firstToken} {
		if err := client.EnrollHost(ctx, token); err != nil {
			t.Fatal(err)
		}
		dashboard, err := client.Dashboard(ctx, token)
		if err != nil || !numericDeviceCode.MatchString(dashboard.Code) || len(dashboard.Devices) != 0 {
			t.Fatalf("unexpected automatic device dashboard: %+v %v", dashboard, err)
		}
		dashboards = append(dashboards, dashboard)
	}
	if dashboards[0].Code == dashboards[1].Code || dashboards[0].Code != dashboards[2].Code {
		t.Fatal("automatic registration replaced a previous ID or reused another host's ID")
	}
	request("PUT", rendezvous.HostEnrollmentPath, firstID+"."+random(32), "", http.StatusConflict, nil)
	firstLease, secondLease := random(16), random(16)
	for i, lease := range []string{firstLease, secondLease} {
		token := []string{firstToken, secondToken}[i]
		if err := client.Presence(ctx, token, lease, "fixture-proof", true); err != nil {
			t.Fatal(err)
		}
	}
	var linked struct {
		deviceSummary
		Token string
	}
	request("POST", rendezvous.LinkPath, "", `{"code":"`+dashboards[0].Code+`"}`, http.StatusOK, &linked)
	if linked.ID != firstID || linked.Lease != firstLease || !rendezvous.ValidToken(linked.Token, 32) {
		t.Fatal("incorrect link credentials")
	}
	request("GET", "/v1/devices", linked.Token, "", http.StatusUnauthorized, nil)
	if _, err := client.Dashboard(ctx, linked.Token); err == nil {
		t.Fatal("a link token can act as a host")
	}
	room := random(16)
	queue := rendezvous.LinkPath + "/connections"
	request("POST", queue, linked.Token, `{"id":"`+room+`","lease":"`+secondLease+`","proof":"fixture"}`,
		http.StatusConflict, nil)
	request("POST", queue, linked.Token, `{"id":"`+room+`","lease":"`+firstLease+`","proof":"fixture"}`,
		http.StatusCreated, nil)
	if err := client.DirectoryDecide(ctx, firstToken, firstLease, room, true); err != nil {
		t.Fatal(err)
	}
	request("GET", queue+"/"+room, linked.Token, "", http.StatusOK, nil)
	request("DELETE", queue+"/"+room, linked.Token, "", http.StatusNoContent, nil)
}
