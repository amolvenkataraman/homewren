// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"log"
	"strings"

	"homewren/internal/api"
	"homewren/internal/config"
)

// checkProxyPins checks at startup that GET /tls-binding can pin the
// reverse proxy's key (finding 7). Without the pins every app shows a red
// lock. It warns rather than refuses: on a first boot the proxy may not have
// its certificate yet (homewren rereads the file within a minute), and discovery
// reports tls.proxy_pins, so the apps can say why the lock is red.
func checkProxyPins(s *api.Server, cfg config.Config) {
	switch st, err := s.ProxyPinState(); st {
	case api.ProxyPinsMissing:
		log.Print("WARNING: behind a reverse proxy, but HOMEWREN_TLS_PROXY_CERT isn't set: every app will show a RED lock (they can't tell your proxy from a third party that decrypts). Set it to the proxy's certificate file(s); discovery reports tls.proxy_pins=missing until then")
	case api.ProxyPinsUnreadable:
		log.Printf("WARNING: HOMEWREN_TLS_PROXY_CERT: %v: every app will show a RED lock until homewren can read it (it retries within a minute); discovery reports tls.proxy_pins=unreadable", err)
	case api.ProxyPinsOK:
		log.Printf("tls-binding: pinning the proxy's certificate from %s", strings.Join(cfg.TLSProxyCerts, ", "))
	}
}
