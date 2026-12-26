// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"log"
	"net"
	"slices"
	"strings"

	"homewren/internal/api"
	"homewren/internal/localaccess"
)

// logLocal says where the server answers without the internet, and the
// fingerprint a person compares when a phone first signs in there (spec
// §4.1).
func logLocal(ctx context.Context, s *api.Server, a *localaccess.Access) {
	addrs := a.Addresses()
	if len(addrs) == 0 {
		if a.Listens() {
			log.Print("local access: listening, but this machine has no LAN or VPN address yet (HOMEWREN_LOCAL_URLS names them by hand)")
		} else {
			log.Print("local access: off, so apps can't reach this server while the internet is down (HOMEWREN_LOCAL_LISTEN, HOMEWREN_LOCAL_PROXY; docs/12-LOCAL-ACCESS.md)")
		}
		return
	}
	for _, ad := range addrs {
		if ad.Kind == localaccess.Pinned {
			log.Printf("local access: %s, with this server's own certificate (SHA-256 %s)", ad.URL, ad.CertSHA256)
		} else {
			log.Printf("local access: %s at %s, with its normal certificate", ad.URL, ad.Connect)
		}
	}
	if fp, err := s.Fingerprint(ctx); err == nil {
		log.Printf("local access: the server's code is %s. A phone signing in at a local address for the first time shows it: compare them", fp)
	}
}

// unheard are the local addresses calls can't use: people are told to
// connect there, but the media server doesn't answer on them (it is bound to
// one address, HOMEWREN_MEDIA_UDP), so a call from the LAN or a VPN would connect
// and stay silent.
func unheard(a *localaccess.Access, candidates []string) (out []string) {
	for _, ip := range a.IPs() {
		if !slices.ContainsFunc(candidates, func(c string) bool {
			_, hostport, _ := strings.Cut(c, " ")
			h, _, err := net.SplitHostPort(hostport)
			return err == nil && ip.Equal(net.ParseIP(h))
		}) {
			out = append(out, ip.String())
		}
	}
	return out
}

// bound narrows the media addresses to what a listener bound to one address
// (host:port) can answer on.
func bound(listen string, candidates []string) []string {
	h, _, err := net.SplitHostPort(listen)
	ip := net.ParseIP(h)
	if err != nil || ip == nil || ip.IsUnspecified() {
		return candidates
	}
	return []string{"udp " + net.JoinHostPort(h, "0")}
}
