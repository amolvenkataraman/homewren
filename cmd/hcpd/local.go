// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"log"

	"hcpd/internal/api"
	"hcpd/internal/localaccess"
)

// logLocal says where the server answers without the internet, and the
// fingerprint a person compares when a phone first signs in there (spec
// §4.1).
func logLocal(ctx context.Context, s *api.Server, a *localaccess.Access) {
	addrs := a.Addresses()
	if len(addrs) == 0 {
		if a.Listens() {
			log.Print("local access: listening, but this machine has no LAN or VPN address yet (HCP_LOCAL_URLS names them by hand)")
		} else {
			log.Print("local access: off, so apps can't reach this server while the internet is down (HCP_LOCAL_LISTEN, HCP_LOCAL_PROXY; docs/11-LOCAL-ACCESS.md)")
		}
		return
	}
	for _, ad := range addrs {
		if ad.Kind == localaccess.Pinned {
			log.Printf("local access: %s, with this server's own certificate", ad.URL)
		} else {
			log.Printf("local access: %s at %s, with its normal certificate", ad.URL, ad.Connect)
		}
	}
	if fp, err := s.Fingerprint(ctx); err == nil {
		log.Printf("local access: the server's code is %s. A phone signing in at a local address for the first time shows it: compare them", fp)
	}
}
