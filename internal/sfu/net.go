// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"fmt"
	"net"
	"net/netip"
	"slices"

	"github.com/pion/ice/v4"
)

// announceIPs: the configured addresses, or this machine's interface
// addresses (no loopback unless it is all there is). There is no STUN, so a
// server behind NAT must list its public address itself.
func announceIPs(conf []string) ([]net.IP, error) {
	var out []net.IP
	for _, s := range conf {
		ip := net.ParseIP(s)
		if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
			return nil, fmt.Errorf("media address %q is not a usable IP address", s)
		}
		out = append(out, ip)
	}
	if len(out) > 0 {
		return out, nil
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var loop []net.IP
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := n.IP
		switch {
		case ip.IsLoopback():
			loop = append(loop, ip)
		case ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified():
		case ip.To4() != nil:
			out = append(out, ip.To4())
		}
	}
	if len(out) == 0 {
		out = loop
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no address to announce for media; set HOMEWREN_MEDIA_IPS")
	}
	return out, nil
}

func udpAddrs(ips []net.IP, port int) []net.Addr {
	out := make([]net.Addr, len(ips))
	for i, ip := range ips {
		out[i] = &net.UDPAddr{IP: ip, Port: port}
	}
	return out
}

// fixedMux is Pion's UDP mux on an unspecified address (one socket for
// everything), announcing exactly the configured addresses as host
// candidates instead of whatever interfaces the machine has.
type fixedMux struct {
	ice.UDPMux
	addrs []net.Addr
}

func (m *fixedMux) GetListenAddresses() []net.Addr { return m.addrs }

// mediaIPs: announceIPs plus the server's local access addresses (spec
// §4.1), so calls at home work without the internet even when HOMEWREN_MEDIA_IPS
// names only a public address.
func (c *Config) mediaIPs() ([]net.IP, error) {
	ips, err := announceIPs(c.IPs)
	if c.Local == nil {
		return ips, err
	}
	for _, ip := range c.Local() {
		if !slices.ContainsFunc(ips, ip.Equal) {
			ips = append(ips, ip)
		}
	}
	if len(ips) > 0 {
		err = nil
	}
	return ips, err
}

// PublicIP is set to federation's rule for addresses servers nobody paired
// may be reached at (internal/fed).
var PublicIP = func(ip netip.Addr) bool { return ip.IsGlobalUnicast() && !ip.IsPrivate() }
