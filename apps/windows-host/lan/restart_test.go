package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
)

func TestRestartRetriesOnlyTransientExchanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, err := range []error{
			&url.Error{Op: "Get", Err: &tls.CertificateVerificationError{Err: errors.New("untrusted certificate")}},
			errors.New("invalid ICE configuration"), context.Canceled,
			&rendezvous.StatusError{Code: 401}, &rendezvous.StatusError{Code: 409}, &rendezvous.StatusError{Code: 501},
		} {
			before := time.Now()
			if got := waitOnRestartError(t.Context(), err); got != err || time.Since(before) != 0 {
				t.Errorf("permanent error %v was retried", err)
			}
		}
		for _, err := range []error{io.ErrUnexpectedEOF, context.DeadlineExceeded,
			&rendezvous.StatusError{Code: 408}, &rendezvous.StatusError{Code: 503}} {
			before := time.Now()
			if got := waitOnRestartError(t.Context(), err); got != nil || time.Since(before) != 500*time.Millisecond {
				t.Errorf("transient exchange %v was not retried with backoff", err)
			}
		}
	})
}

func TestRestartPreservesApprovedDescription(t *testing.T) {
	initial := "v=0\r\na=group:BUNDLE 0 1\r\n" +
		"m=video 5000 UDP/TLS/RTP/SAVPF 102\r\na=mid:0\r\na=recvonly\r\n" +
		"a=ice-ufrag:old-user\r\na=ice-pwd:old-password\r\na=fingerprint:sha-256 11:22\r\n" +
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=mid:1\r\na=sctp-port:5000\r\n"
	offer := strings.NewReplacer("m=video 5000", "m=video 5001", "old-user", "new-user",
		"old-password", "new-password").Replace(initial)
	if err := checkRestartDescription(initial, offer); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, from, to string }{
		{"certificate", "11:22", "33:44"},
		{"media direction", "a=recvonly", "a=sendrecv"},
		{"closed media", "m=video 5001", "m=video 0"},
		{"data transport", "a=sctp-port:5000", "a=sctp-port:6000"},
		{"reused ICE credentials", "new-password", "old-password"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkRestartDescription(initial, strings.Replace(offer, tc.from, tc.to, 1)); err == nil {
				t.Fatal("accepted an invalid restart")
			}
		})
	}
}
