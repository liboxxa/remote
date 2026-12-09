package main

import (
	"strings"
	"testing"
)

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
