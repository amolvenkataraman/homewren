// SPDX-License-Identifier: AGPL-3.0-or-later

package push

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"homewren/internal/thirdparty"
)

// Hosts are the push services this server may send to: the operator's own
// UnifiedPush distributor (for example ntfy on the home server), never a
// vendor's. HFCP is a secure channel, not a wiretap: nothing inside the
// protocol may route through a third party, and browser Web Push always goes
// through the browser vendor (Google, Mozilla, Apple, Microsoft). An empty
// Hosts means the Push profile is off.
type Hosts map[string]bool

// IsVendorHost reports whether host falls under a refused category of the
// third-party list (spec §5.4): vendor push services, big-tech services and
// the like. They are refused even when an operator lists them. A distributor
// on rented cloud or a tunnel is the operator's choice (a warning).
func IsVendorHost(host string) bool {
	return thirdparty.Check(host, "send push through") != nil
}

// ParseHosts reads a comma-separated list of host or host:port entries.
func ParseHosts(list string) (Hosts, error) {
	hs := Hosts{}
	for _, e := range strings.Split(list, ",") {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if strings.ContainsAny(e, "/@?#") {
			return nil, fmt.Errorf("push host %q: give a host or host:port, not a URL", e)
		}
		host := e
		if h, _, err := net.SplitHostPort(e); err == nil {
			host = h
		}
		if IsVendorHost(host) {
			return nil, fmt.Errorf("push host %q: %w", e, thirdparty.Check(host, "send push through"))
		}
		hs[e] = true
	}
	return hs, nil
}

// ErrHostNotAllowed is returned for an endpoint outside the allowlist.
var ErrHostNotAllowed = errors.New("push: endpoint is not on this server's own push service")

// Check reports whether endpoint is on an allowed host. An entry without a
// port matches the host on any port; host:port matches only that port.
func (h Hosts) Check(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("push: bad endpoint: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if IsVendorHost(host) {
		return ErrHostNotAllowed
	}
	if h[host] || h[strings.ToLower(u.Host)] {
		return nil
	}
	return ErrHostNotAllowed
}
