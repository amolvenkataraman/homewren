// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"encoding/binary"
	"net"
	"net/netip"
	"time"
)

// stunConn is the media port. It also answers plain STUN binding requests
// ("which address do you see me at?"), and nothing else of STUN or TURN.
// HFCP apps never ask. Dino and Monal do ask a server of their maker's
// unless the user's own server names one (spec §14.14), so this one is it.
type stunConn struct {
	*net.UDPConn
	budget bucket // answers; only the mux's one reader uses it
}

const stunCookie = 0x2112A442

// ReadFrom is here so that nothing reads around the filter.
func (c *stunConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, from, err := c.ReadFromAddrPort(b)
	if err != nil {
		return n, nil, err
	}
	return n, net.UDPAddrFromAddrPort(from), nil
}

// WriteToAddrPort and ReadFromAddrPort are what the engine uses: they don't
// allocate for every packet of every call.
func (c *stunConn) WriteToAddrPort(b []byte, to netip.AddrPort) (int, error) {
	return c.UDPConn.WriteToUDPAddrPort(b, to)
}

func (c *stunConn) ReadFromAddrPort(b []byte) (int, netip.AddrPort, error) {
	for {
		n, from, err := c.UDPConn.ReadFromUDPAddrPort(b)
		if err != nil {
			return n, from, err
		}
		if !plainBinding(b[:n]) {
			return n, from, nil
		}
		if c.budget.rate == 0 {
			c.budget.init(200 * 8) // 200 a second in all
		}
		if c.budget.take(time.Now(), 1) {
			_, _ = c.UDPConn.WriteToUDPAddrPort(bindingAnswer(b[:20], net.UDPAddrFromAddrPort(from)), from)
		}
	}
}

// plainBinding: a binding request without a USERNAME, so not one of a call's
// own connectivity checks.
func plainBinding(b []byte) bool {
	if len(b) < 20 || b[0] != 0 || b[1] != 1 || binary.BigEndian.Uint32(b[4:]) != stunCookie ||
		int(binary.BigEndian.Uint16(b[2:])) != len(b)-20 {
		return false
	}
	for i := 20; i+4 <= len(b); {
		if binary.BigEndian.Uint16(b[i:]) == 0x0006 {
			return false
		}
		i += 4 + (int(binary.BigEndian.Uint16(b[i+2:]))+3)&^3
	}
	return true
}

func bindingAnswer(req []byte, a *net.UDPAddr) []byte {
	ip, family := a.IP.To4(), byte(1)
	if ip == nil {
		ip, family = a.IP.To16(), 2
	}
	out := make([]byte, 20, 20+8+len(ip))
	out[0], out[1] = 1, 1
	binary.BigEndian.PutUint16(out[2:], uint16(8+len(ip)))
	copy(out[4:], req[4:20]) // the cookie and the transaction id, which mask the address
	out = append(out, 0, 0x20, 0, byte(4+len(ip)), 0, family)
	out = binary.BigEndian.AppendUint16(out, uint16(a.Port)^(stunCookie>>16))
	for i, x := range ip {
		out = append(out, x^req[4+i])
	}
	return out
}
