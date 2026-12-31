package icegather

import (
	"strings"
	"testing"
)

func TestMissingIPv4Mapping(t *testing.T) {
	const host = "a=candidate:1 1 udp 10 10.0.0.1 53000 typ host\r\n"
	const mapping = "a=candidate:2 1 udp 10 192.0.2.7 53001 typ srflx raddr 10.0.0.1 rport 53000\r\n"
	second := strings.Replace(host, "10.0.0.1", "10.0.0.2", 1)
	sibling := strings.Replace(mapping, "10.0.0.1", "10.0.0.2", 1)
	for _, tc := range []struct {
		name, local string
		want        bool
	}{
		{"one pending", host + second + mapping, true},
		{"reordered", sibling + host + second, true},
		{"two replies on one address", host + second + mapping + mapping, true},
		{"complete", host + second + mapping + sibling, false},
		{"single", host + host + mapping, false},
		{"no mapping", host + second, false},
		{"hidden", host + second + strings.Replace(mapping, "10.0.0.1", "0.0.0.0", 1), false},
		{"v6", host + mapping + strings.Replace(second, "10.0.0.2", "2001:db8::2", 1), false},
		{"mDNS", host + mapping + strings.Replace(second, "10.0.0.2", "masked.local", 1), false},
		{"component", host + mapping + strings.Replace(second, " 1 udp ", " 2 udp ", 1), false},
		{"tcp", host + mapping + strings.Replace(second, "udp", "tcp", 1), false},
		{"truncated", host + second + "a=candidate:2 1 udp 10 192.0.2.7 53001 typ srflx raddr", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if missingIPv4Mapping(tc.local) != tc.want {
				t.Fatal("unexpected partial mapping decision")
			}
		})
	}
}
