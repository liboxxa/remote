package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

// Only desktop-local choices reach this parser. A path can never come from
// an invitation, a remote SDP or a peer's data channel.
func parseNetworkProxy(address string) (*url.URL, error) {
	if address == "" {
		return nil, nil
	}
	invalid := errors.New("invalid signaling proxy")
	if len(address) > 300 || strings.ContainsAny(address, "%#@?\\") {
		return nil, invalid
	}
	u, err := url.Parse(address)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "socks5") || address != u.Scheme+"://"+u.Host {
		return nil, invalid
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 || strconv.FormatUint(port, 10) != u.Port() {
		return nil, invalid
	}
	name := u.Hostname()
	if len(name) == 0 || len(name) > 253 {
		return nil, invalid
	}
	if a, err := netip.ParseAddr(name); err == nil {
		if a.IsUnspecified() || a.IsMulticast() || a.Is6() != strings.HasPrefix(u.Host, "[") {
			return nil, invalid
		}
	} else {
		if strings.ContainsAny(u.Host, "[]") {
			return nil, invalid
		}
		for _, label := range strings.Split(name, ".") {
			if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return nil, invalid
			}
			for _, c := range label {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
					return nil, invalid
				}
			}
		}
	}
	return u, nil
}

type networkOptions struct{ Signal, Certificate, Proxy string }
type networkCheck struct{ TotalMS, TLSMS int64 }

// Probe only the application's configured signaling origin. A HEAD on
// the root checks the route and TLS without enrollment or a session.
func checkSignalingNetwork(ctx context.Context, opt networkOptions) (networkCheck, error) {
	var result networkCheck
	origin, err := rendezvous.Origin(opt.Signal)
	if err != nil {
		return result, err
	}
	client, _, err := signalingClient(opt.Certificate, opt.Proxy)
	if err != nil {
		return result, err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	start := time.Now()
	var began, handshake atomic.Int64
	trace := &httptrace.ClientTrace{
		TLSHandshakeStart: func() { began.Store(time.Since(start).Nanoseconds()) },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			if err == nil {
				handshake.Store(time.Since(start).Nanoseconds() - began.Load())
			}
		},
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodHead, origin+"/", nil)
	if err != nil {
		return result, err
	}
	response, err := client.Do(req)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.TLS == nil || !response.TLS.HandshakeComplete || len(response.TLS.VerifiedChains) == 0 {
		return result, errors.New("unverified signaling connection")
	}
	return networkCheck{TotalMS: time.Since(start).Milliseconds(), TLSMS: time.Duration(handshake.Load()).Milliseconds()}, nil
}

func desktopNetworkCheck(in io.Reader, out io.Writer) bool {
	line, err := bufio.NewReaderSize(in, maxDesktopSettings).ReadSlice('\n')
	if err != nil {
		return false
	}
	var opt networkOptions
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))))
	dec.DisallowUnknownFields()
	if dec.Decode(&opt) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return false
	}
	result, err := checkSignalingNetwork(context.Background(), opt)
	return err == nil && json.NewEncoder(out).Encode(result) == nil
}
