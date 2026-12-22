// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"hcpd/internal/thirdparty"
)

// Scoped outbound connections (spec §10.10). The worker connects out to the
// networks it bridges, but each person's account only to the hosts of that
// person's bridge: the reaches hcpd recorded (their homeserver, their
// server name for discovery and media). A refused host (§5.4) only when an
// admin approved it and the list calls it end to end encrypted (level
// middleman, such as matrix.org); a host the list calls compromised never.
// Every account shares one pool of connections per host; nothing in the
// bridge packages may use http.DefaultClient or dial by itself (a test
// checks the source).

// ErrOutOfScope is a request to a host outside the account's scope.
var ErrOutOfScope = errors.New("host outside this bridge's reaches")

// ErrNotHTTPS is a request, or a redirect, that would leave https.
var ErrNotHTTPS = errors.New("a bridge connects over https only")

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.Unmap().IsLoopback()
}

// Dialer is the worker's one way out: it resolves names itself and never
// connects to loopback, link-local (cloud metadata) or unspecified
// addresses, unless loopback is allowed (hcpd in test mode).
type Dialer struct {
	AllowLoopback bool
	Resolver      *net.Resolver
	d             net.Dialer
}

// DialContext dials addr after checking every address it resolves to.
func (d *Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if err := thirdparty.Check(host, "connect to"); err != nil && !approved(ctx, host) {
		return nil, err
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		ips = []netip.Addr{ip}
	} else {
		r := d.Resolver
		if r == nil {
			r = net.DefaultResolver
		}
		if ips, err = r.LookupNetIP(ctx, "ip", host); err != nil {
			return nil, err
		}
	}
	var firstErr error
	for _, ip := range ips {
		ip = ip.Unmap()
		if !d.allowed(ip) {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s resolves to %s, which a bridge may not reach", host, ip)
			}
			continue
		}
		d.d.Timeout = 30 * time.Second
		c, err := d.d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("%s has no address", host)
	}
	return nil, firstErr
}

func (d *Dialer) allowed(ip netip.Addr) bool {
	switch {
	case ip.IsLoopback():
		return d.AllowLoopback
	case ip.IsUnspecified(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(), ip.IsMulticast(), ip.IsInterfaceLocalMulticast():
		return false
	}
	return true // private addresses: the owner's own homeserver at home
}

// CheckHost reports whether a host's addresses are all ones a bridge may not
// reach. A name that doesn't resolve now is no error: it may later.
func (d *Dialer) CheckHost(ctx context.Context, host string) error {
	r := d.Resolver
	if r == nil {
		r = net.DefaultResolver
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := r.LookupNetIP(ctx, "ip", strings.Trim(host, "[]"))
	if err != nil || len(ips) == 0 {
		return nil
	}
	for _, ip := range ips {
		if d.allowed(ip.Unmap()) {
			return nil
		}
	}
	return fmt.Errorf("%s resolves to %s, which a bridge may not reach", host, ips[0].Unmap())
}

// NewTransport is the worker's shared connection pool.
func NewTransport(d *Dialer) *http.Transport {
	return &http.Transport{
		Proxy:                 nil, // never an environment proxy
		DialContext:           d.DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 0, // long polls; the client's timeout bounds them
		ExpectContinueTimeout: time.Second,
	}
}

type approvedKey struct{}

func approved(ctx context.Context, host string) bool {
	s, _ := ctx.Value(approvedKey{}).(*scoped)
	return s != nil && s.refusedOK(host)
}

// scoped is one account's view of the shared transport.
type scoped struct {
	base  http.RoundTripper
	scope Scope
}

// ScopedClient returns an http.Client for one account that reaches only
// the scope's hosts over the shared transport. timeout bounds a request
// (long polls included).
func ScopedClient(base http.RoundTripper, scope Scope, timeout time.Duration) *http.Client {
	s := &scoped{base: base, scope: scope}
	return &http.Client{
		Transport: s,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return nil // each hop is a new RoundTrip, checked there (host and https)
		},
	}
}

// InScope reports whether host is one of the scope's hosts.
func (sc Scope) InScope(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	for _, s := range sc.Hosts {
		s = strings.ToLower(s)
		if d, ok := strings.CutPrefix(s, "*."); ok {
			if h == d || strings.HasSuffix(h, "."+d) {
				return true
			}
		} else if h == s {
			return true
		}
	}
	return false
}

func (s *scoped) refusedOK(host string) bool {
	if !s.scope.AllowRefused || !s.scope.InScope(host) {
		return false
	}
	e, ok := thirdparty.Match(host)
	return ok && e.Level == thirdparty.Middleman
}

// RoundTrip refuses hosts outside the scope, and refused hosts unless the
// scope approves them.
func (s *scoped) RoundTrip(r *http.Request) (*http.Response, error) {
	host := r.URL.Hostname()
	if !s.scope.InScope(host) {
		return nil, fmt.Errorf("%w: %s", ErrOutOfScope, host)
	}
	// Redirects come through here too: a homeserver can't send the account's
	// token or messages over the network in the clear. http:// is only for a
	// loopback homeserver, which the dialer reaches in test mode only.
	if r.URL.Scheme != "https" && !(r.URL.Scheme == "http" && loopbackHost(host)) {
		return nil, fmt.Errorf("%w: %s://%s", ErrNotHTTPS, r.URL.Scheme, host)
	}
	if err := thirdparty.Check(host, "connect to"); err != nil && !s.refusedOK(host) {
		return nil, err
	}
	return s.base.RoundTrip(r.WithContext(context.WithValue(r.Context(), approvedKey{}, s)))
}
