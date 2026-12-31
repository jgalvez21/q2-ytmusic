package yt

import (
	"errors"
	"net"
	"syscall"
)

// Offline is whether err is of a request that found no network: no route, or no DNS server (without
// Wi-Fi the Q2 has none to ask, and Go tries the Q2 itself).
func Offline(err error) bool {
	var de *net.DNSError
	if errors.As(err, &de) {
		return !de.IsNotFound
	}
	for _, e := range []error{syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ENETDOWN, syscall.EADDRNOTAVAIL, syscall.EAFNOSUPPORT} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
