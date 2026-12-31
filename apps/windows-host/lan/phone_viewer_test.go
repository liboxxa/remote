package main

import (
	"context"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"remote/internal/rendezvous"
)

func TestPhoneViewerScope(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	certificate := filepath.Join(t.TempDir(), "signal.pem")
	der := server.Certificate().Raw
	if err := os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	room, err := rendezvous.NewInvitation()
	if err != nil {
		t.Fatal(err)
	}
	pin := rendezvous.SHA256Hex(der)
	invitation := strings.Replace(room.Code(server.URL, pin), "remote2 ", "remote-view ", 1)
	options := controllerOptions{Signal: server.URL, Certificate: certificate, PhoneInvitation: invitation}
	viewer, err := prepareWindowsController(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.client.HTTP.CloseIdleConnections()
	guest, err := room.GuestToken()
	if err != nil || viewer.token != guest || !viewer.phone || viewer.identity != nil || viewer.recordPath != "" || viewer.invite.ID != room.ID {
		t.Fatal("unexpected viewing identity or token")
	}
	if _, err := viewer.answer(context.Background(), "v=0", 1); err == nil {
		t.Fatal("phone invite accepted a desktop restart")
	}
	previous := options
	previous.PhoneInvitation = strings.Replace(invitation, "remote-view ", "romate-view ", 1)
	legacy, err := prepareWindowsController(context.Background(), previous)
	if err != nil || !legacy.phone || legacy.token != guest || legacy.identity != nil {
		t.Fatal("legacy invitation did not give the same view-only scope")
	}
	legacy.client.HTTP.CloseIdleConnections()
	for _, wrong := range []string{
		room.Code(server.URL, pin), invitation + " extra", strings.Replace(invitation, pin, "-", 1),
		strings.Replace(invitation, pin, strings.Repeat("0", 64), 1),
		strings.Replace(invitation, server.URL, "https://example.invalid", 1),
		strings.Replace(invitation, room.ID, "bad", 1), strings.Repeat("x", 513),
	} {
		modified := options
		modified.PhoneInvitation = wrong
		if _, err := prepareWindowsController(context.Background(), modified); err == nil {
			t.Fatal("accepted an unrecognized or untrusted invitation")
		}
	}
	for _, option := range []string{"code", "password", "automatic", "certificate"} {
		modified := options
		switch option {
		case "code":
			modified.Code = "123456789"
		case "password":
			modified.Password = "test"
		case "automatic":
			modified.Automatic = true
		case "certificate":
			modified.Certificate = ""
		}
		if _, err := prepareWindowsController(context.Background(), modified); err == nil {
			t.Errorf("viewer accepted an incompatible setting: %s", option)
		}
	}
}
