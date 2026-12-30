package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// Stub only the initial proxy response on a local listener. There is no
// forwarder and nothing in this fixture contacts the example relay.
func checkTURNProxyHandshake(c net.Conn, kind string) error {
	if kind == "socks5" {
		var greeting [3]byte
		if _, err := io.ReadFull(c, greeting[:]); err != nil {
			return err
		}
		if greeting != [3]byte{5, 1, 0} {
			return errors.New("unexpected authentication method")
		}
		if _, err := c.Write([]byte{5, 0}); err != nil {
			return err
		}
		request := make([]byte, 10)
		if _, err := io.ReadFull(c, request); err != nil {
			return err
		}
		if !bytes.Equal(request, []byte{5, 1, 0, 1, 192, 0, 2, 77, 13, 150}) {
			return fmt.Errorf("SOCKS fixture destination %v", request)
		}
		_, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 13, 150})
		return err
	}
	request, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil {
		return err
	}
	if request.Method != "CONNECT" || request.Host != "192.0.2.77:3478" || request.Header.Get("Proxy-Authorization") != "" {
		return errors.New("unexpected HTTP CONNECT request")
	}
	reply := "HTTP/1.1 200 Connection Established\r\n\r\n"
	if kind == "refused" {
		reply = "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n"
	}
	if kind == "large" {
		reply = "HTTP/1.1 200 OK\r\nX-Test: " + string(bytes.Repeat([]byte{'x'}, 9000)) + "\r\n\r\n"
	}
	_, err = io.WriteString(c, reply)
	return err
}

func TestTURNProxyScopeAndHandshake(t *testing.T) {
	const endpoint = "192.0.2.77:3478"
	for _, kind := range []string{"http", "socks5", "refused", "large", "turns"} {
		t.Run(kind, func(t *testing.T) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			scheme := "http"
			if kind == "socks5" {
				scheme = "socks5"
			}
			server, err := parseNetworkProxy(scheme + "://" + listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			p := newTurnProxy(server, nil)
			expectBlocked := func(network, address string) {
				t.Helper()
				if c, err := p.Dial(network, address); err == nil {
					c.Close()
					t.Fatal("unexpected dial", address)
				}
			}
			expectBlocked("tcp", endpoint)
			refresh := func(urls ...string) { p.refresh([]webrtc.ICEServer{{URLs: urls}}) }
			refresh("turn:"+endpoint+"?transport=udp", "stun:"+endpoint)
			expectBlocked("tcp", endpoint)
			refresh("turn:"+endpoint+"?transport=tcp", "turns:"+endpoint)
			expectBlocked("tcp", endpoint)
			if kind == "turns" {
				refresh("turns:" + endpoint)
			} else {
				refresh("turn:" + endpoint + "?transport=tcp")
			}
			expectBlocked("udp", endpoint)
			expectBlocked("tcp", "192.0.2.78:3478")
			done := make(chan error, 1)
			go func() {
				c, err := listener.Accept()
				if err != nil {
					done <- err
					return
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(2 * time.Second))
				if err := checkTURNProxyHandshake(c, kind); err != nil {
					done <- err
					return
				}
				if kind == "turns" {
					// The first traffic must be a TLS handshake. Never accept
					// the raw stream or retry it without TLS on failure.
					var first [1]byte
					if _, err := io.ReadFull(c, first[:]); err != nil || first[0] != 22 {
						done <- errors.New("missing TLS handshake")
						return
					}
				} else if kind == "socks5" || kind == "http" {
					var first [1]byte
					if _, err := io.ReadFull(c, first[:]); err != nil || first[0] != 42 {
						done <- errors.New("stream not usable")
						return
					}
				}
				done <- nil
			}()
			c, err := p.Dial("tcp4", endpoint)
			if kind == "http" || kind == "socks5" {
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := c.LocalAddr().(*net.TCPAddr); !ok {
					t.Error("Pion requires a TCP local address")
				}
				if _, err = c.Write([]byte{42}); err != nil {
					t.Error(err)
				}
				c.Close()
			} else if err == nil {
				c.Close()
				t.Fatal("accepted unverified or rejected route")
			}
			select {
			case err = <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("no loopback connection")
			}
			refresh()
			expectBlocked("tcp", endpoint)
		})
	}
}
