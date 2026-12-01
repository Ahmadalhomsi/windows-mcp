// Package netbird finds the local NetBird (WireGuard) overlay address.
package netbird

import (
	"net"
	"net/netip"
	"strings"
)

// cgnat is the 100.64.0.0/10 range NetBird assigns peer addresses from.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Interface describes a detected overlay interface.
type Interface struct {
	Name string
	IP   netip.Addr
}

// Detect returns the NetBird interface address, or ok=false if NetBird is not up.
// Interfaces named like NetBird's (wt0, "netbird") win over any other interface
// that happens to carry a 100.64.0.0/10 address.
func Detect() (Interface, bool) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return Interface{}, false
	}
	var fallback *Interface
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is4() || !cgnat.Contains(ip) {
				continue
			}
			found := Interface{Name: ifc.Name, IP: ip}
			if isNetBirdName(ifc.Name) {
				return found, true
			}
			if fallback == nil {
				fallback = &found
			}
		}
	}
	if fallback != nil {
		return *fallback, true
	}
	return Interface{}, false
}

func isNetBirdName(name string) bool {
	n := strings.ToLower(name)
	return strings.HasPrefix(n, "wt") || strings.Contains(n, "netbird")
}
