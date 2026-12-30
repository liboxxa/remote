package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
	"golang.org/x/net/proxy"
)

// The proxy is a local desktop preference. Limit its TCP use to TURN
// endpoints announced by the configured, authenticated signaling service.
type turnProxy struct {
	server       *url.URL
	destinations atomic.Pointer[map[string]stun.SchemeType]
}

func newTurnProxy(server *url.URL, ice []webrtc.ICEServer) *turnProxy {
	if server == nil {
		return nil
	}
	p := &turnProxy{server: server}
	p.refresh(ice)
	return p
}

func (p *turnProxy) refresh(ice []webrtc.ICEServer) {
	if p == nil {
		return
	}
	allowed := make(map[string]stun.SchemeType)
	for _, entry := range ice {
		for _, raw := range entry.URLs {
			u, err := stun.ParseURI(raw)
			if err != nil || (u.Scheme != stun.SchemeTypeTURN && u.Scheme != stun.SchemeTypeTURNS) ||
				u.Proto != stun.ProtoTypeTCP || u.Port < 1 || u.Port > 65535 || len(u.Host) > 253 || strings.ContainsAny(u.Host, "\r\n\t /\\@#?%") {
				continue
			}
			address := net.JoinHostPort(u.Host, strconv.Itoa(u.Port))
			if prior, ok := allowed[address]; ok && prior != u.Scheme {
				// The Pion dialer receives host:port only. Fail closed on
				// conflicting transport policies for an identical endpoint.
				allowed[address] = stun.SchemeTypeUnknown
			} else {
				allowed[address] = u.Scheme
			}
		}
	}
	p.destinations.Store(&allowed)
}

func (p *turnProxy) Dial(network, address string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, errors.New("expected TCP relay")
	}
	scheme := (*p.destinations.Load())[address]
	if scheme != stun.SchemeTypeTURN && scheme != stun.SchemeTypeTURNS {
		return nil, errors.New("no matching TCP relay")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3200*time.Millisecond)
	defer cancel()
	deadline, _ := ctx.Deadline()
	dialer := &net.Dialer{Deadline: deadline}
	var c net.Conn
	var err error
	switch p.server.Scheme {
	case "socks5":
		via, e := proxy.SOCKS5("tcp", p.server.Host, nil, dialer)
		if e != nil {
			return nil, e
		}
		contextual, ok := via.(proxy.ContextDialer)
		if !ok {
			return nil, errors.New("SOCKS5 deadlines unavailable")
		}
		c, err = contextual.DialContext(ctx, "tcp", address)
	case "http":
		c, err = dialer.DialContext(ctx, "tcp", p.server.Host)
	default:
		return nil, errors.New("unsupported proxy")
	}
	if err != nil {
		return nil, err
	}
	if err = c.SetDeadline(deadline); err == nil && p.server.Scheme == "http" {
		err = connectTURN(c, address)
	}
	// SetICEProxyDialer supplies the final byte stream for both TURN and
	// TURNS. Preserve TLS verification when traversing either kind of proxy.
	if err == nil && scheme == stun.SchemeTypeTURNS {
		host, _, _ := net.SplitHostPort(address)
		secured := tls.Client(c, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		err = secured.HandshakeContext(ctx)
		if err == nil {
			c = secured
		}
	}
	if err == nil {
		err = c.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func connectTURN(c net.Conn, address string) error {
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address}
	if err := request.Write(c); err != nil {
		return err
	}
	// No peer data is expected until our TURN allocation or TLS hello.
	reader := bufio.NewReader(io.LimitReader(c, 8192))
	reply, err := http.ReadResponse(reader, request)
	if err != nil || reply.StatusCode != http.StatusOK || reader.Buffered() != 0 ||
		reply.ContentLength > 0 || len(reply.TransferEncoding) > 0 {
		return errors.New("proxy rejected TURN connection")
	}
	return nil
}
