// Package anet implements just the two interface queries used by Pion
// stdnet on Android. Use the public bionic API instead of netlink or any
// link to internal Go IPv6 zone caches. Addresses and MACs are never logged.
package anet

/*
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/in.h>

static void *address(struct sockaddr *sa) {
    if (!sa) return NULL;
    if (sa->sa_family == AF_INET) return &((struct sockaddr_in *)sa)->sin_addr;
    if (sa->sa_family == AF_INET6) return &((struct sockaddr_in6 *)sa)->sin6_addr;
    return NULL;
}
*/
import "C"

import (
	"errors"
	"net"
)

func Interfaces() ([]net.Interface, error) {
	var all *C.struct_ifaddrs
	if n, err := C.getifaddrs(&all); n != 0 {
		return nil, err
	}
	defer C.freeifaddrs(all)
	var out []net.Interface
	seen := map[string]bool{}
	for it := all; it != nil; it = it.ifa_next {
		if it.ifa_name == nil || C.address(it.ifa_addr) == nil || it.ifa_flags&C.IFF_UP == 0 {
			continue
		}
		name := C.GoString(it.ifa_name)
		if seen[name] {
			continue
		}
		seen[name] = true
		flags := net.FlagUp
		if it.ifa_flags&C.IFF_LOOPBACK != 0 {
			flags |= net.FlagLoopback
		}
		if it.ifa_flags&C.IFF_BROADCAST != 0 {
			flags |= net.FlagBroadcast
		}
		if it.ifa_flags&C.IFF_MULTICAST != 0 {
			flags |= net.FlagMulticast
		}
		if it.ifa_flags&C.IFF_POINTOPOINT != 0 {
			flags |= net.FlagPointToPoint
		}
		if it.ifa_flags&C.IFF_RUNNING != 0 {
			flags |= net.FlagRunning
		}
		out = append(out, net.Interface{Name: name, Index: int(C.if_nametoindex(it.ifa_name)), Flags: flags})
	}
	return out, nil
}

func InterfaceAddrsByInterface(iface *net.Interface) ([]net.Addr, error) {
	if iface == nil {
		return nil, errors.New("missing network interface")
	}
	var all *C.struct_ifaddrs
	if n, err := C.getifaddrs(&all); n != 0 {
		return nil, err
	}
	defer C.freeifaddrs(all)
	var out []net.Addr
	for it := all; it != nil; it = it.ifa_next {
		raw := C.address(it.ifa_addr)
		if raw == nil || it.ifa_name == nil || C.GoString(it.ifa_name) != iface.Name {
			continue
		}
		n := C.int(net.IPv4len)
		if it.ifa_addr.sa_family == C.AF_INET6 {
			n = net.IPv6len
		}
		ip := net.IP(C.GoBytes(raw, n))
		if !ip.IsGlobalUnicast() && !ip.IsLoopback() {
			continue
		}
		mask := net.CIDRMask(int(n)*8, int(n)*8)
		if other := C.address(it.ifa_netmask); other != nil && it.ifa_netmask.sa_family == it.ifa_addr.sa_family {
			mask = net.IPMask(C.GoBytes(other, n))
		}
		out = append(out, &net.IPNet{IP: ip, Mask: mask})
	}
	return out, nil
}
