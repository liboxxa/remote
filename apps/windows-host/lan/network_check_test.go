package main

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestDesktopProxySettings(t *testing.T) {
	for _, address := range []string{"http://127.0.0.1:8080", "http://[::1]:80", "socks5://lan-proxy.local:1080"} {
		p, err := parseNetworkProxy(address)
		if err != nil || p == nil || p.String() != address {
			t.Errorf("rejected %q", address)
		}
	}
	for _, address := range []string{"http://user:secret@localhost:80", "http://localhost", "http://localhost:0",
		"http://localhost:65536", "http://localhost:080", "http://-x:12", "socks4://x:1080", "http://a..b:3128",
		"http://x:80/?", "http://x:88/", "http://x:80#", "http://x:80?#", "http://a:1\nx", "socks5://[fe80::1%25eth0]:8"} {
		if _, err := parseNetworkProxy(address); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	c, _, err := signalingClient("", "")
	if err != nil || c.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("default mode must remain direct")
	}
}

// Bind the test forwarder to one local TLS listener. No network targets
// are obtained from a test request or passed on to another network.
func TestCheckSignalingNetwork(t *testing.T) {
	var heads, connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.URL.RequestURI() != "/" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected request")
		}
		heads.Add(1)
		w.Header().Set("Location", "/must-not-follow")
		w.WriteHeader(http.StatusFound)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	server.StartTLS()
	defer server.Close()
	cert := filepath.Join(t.TempDir(), "fixture.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	endpoint := server.Listener.Addr().String()
	localProxy := localConnectionFixture(t, endpoint, &connections)
	defer localProxy.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, path := range []string{"", localProxy.URL} {
		result, err := checkSignalingNetwork(ctx, networkOptions{Signal: server.URL, Certificate: cert, Proxy: path})
		if err != nil || result.TotalMS < 0 || result.TLSMS < 0 || result.TotalMS < result.TLSMS {
			t.Fatalf("check failed: %+v %v", result, err)
		}
	}
	if heads.Load() != 2 || connections.Load() != 1 {
		t.Fatal("path or redirect policy changed")
	}
	if _, err := checkSignalingNetwork(ctx, networkOptions{Signal: server.URL, Proxy: localProxy.URL}); err == nil {
		t.Fatal("accepted unknown certificate")
	}
	if _, err := checkSignalingNetwork(ctx, networkOptions{Signal: server.URL, Certificate: cert, Proxy: "http://localhost:0"}); err == nil {
		t.Fatal("invalid proxy fell back to direct")
	}
	cancel()
	if _, err := checkSignalingNetwork(ctx, networkOptions{Signal: server.URL, Certificate: cert}); err == nil {
		t.Fatal("ignored cancellation")
	}
	if heads.Load() != 2 {
		t.Fatal("unexpected request after failure")
	}
}

func localConnectionFixture(t *testing.T, endpoint string, connections *atomic.Int32) *httptest.Server {
	t.Helper()
	ip, _, err := net.SplitHostPort(endpoint)
	if err != nil || !net.ParseIP(ip).IsLoopback() {
		t.Fatal("fixture requires a dedicated loopback listener")
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != endpoint || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy is not scoped to fixture")
			http.Error(w, "unexpected endpoint", http.StatusForbidden)
			return
		}
		connections.Add(1)
		remote, err := net.DialTimeout("tcp", endpoint, time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		defer remote.Close()
		client, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		deadline := time.Now().Add(5 * time.Second)
		client.SetDeadline(deadline)
		remote.SetDeadline(deadline)
		fmt.Fprint(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { _, _ = io.Copy(remote, rw.Reader); remote.Close() }()
		io.Copy(client, remote)
	}))
}
