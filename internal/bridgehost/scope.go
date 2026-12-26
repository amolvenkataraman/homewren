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

	"homewren/internal/thirdparty"
)

// Scoped outbound connections (spec §10.10). The worker connects out to the
// networks it bridges, but each person's account only to the hosts of that
// person's bridge: the reaches homewren recorded (their homeserver, their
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
// addresses, unless loopback is allowed (homewren in test mode).
type Dialer struct {
	AllowLoopback bool
	Resolver      *net.Resolver

	dial func(ctx context.Context, network, addr string) (net.Conn, error) // tests; nil: a net.Dialer
}

const (
	dialTimeout = 30 * time.Second       // one address
	dialStagger = 250 * time.Millisecond // between addresses (RFC 8305)
)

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
	var addrs []string
	var refused error
	for _, ip := range interleave(ips) {
		if !d.allowed(ip) {
			if refused == nil {
				refused = fmt.Errorf("%s resolves to %s, which a bridge may not reach", host, ip)
			}
			continue
		}
		addrs = append(addrs, net.JoinHostPort(ip.String(), port))
	}
	switch {
	case len(addrs) > 0:
		return d.race(ctx, network, addrs)
	case refused != nil:
		return nil, refused
	}
	return nil, fmt.Errorf("%s has no address", host)
}

// interleave orders addresses for race: the resolver's order, with IPv6 and
// IPv4 taking turns.
func interleave(ips []netip.Addr) []netip.Addr {
	var first, second []netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if len(first) == 0 || ip.Is4() == first[0].Is4() {
			first = append(first, ip)
		} else {
			second = append(second, ip)
		}
	}
	out := make([]netip.Addr, 0, len(ips))
	for i := range max(len(first), len(second)) {
		if i < len(first) {
			out = append(out, first[i])
		}
		if i < len(second) {
			out = append(out, second[i])
		}
	}
	return out
}

// race connects to the first address that answers, starting the next one
// when an attempt fails or has taken dialStagger (Happy Eyeballs, RFC 8305).
// One at a time, a network whose IPv6 goes nowhere cost 30 seconds per IPv6
// address on every new connection.
func (d *Dialer) race(ctx context.Context, network string, addrs []string) (net.Conn, error) {
	dial := d.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: dialTimeout}).DialContext
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // stops the attempts that lost
	type result struct {
		c   net.Conn
		err error
	}
	results := make(chan result, len(addrs))
	next, running := 0, 0
	start := func() {
		addr := addrs[next]
		next++
		running++
		go func() {
			c, err := dial(ctx, network, addr)
			results <- result{c, err}
		}()
	}
	start()
	t := time.NewTicker(dialStagger)
	defer t.Stop()
	var firstErr error
	for running > 0 {
		select {
		case <-t.C:
			if next < len(addrs) {
				start()
			}
		case r := <-results:
			running--
			if r.err == nil {
				go func(n int) { // close any that connected at the same moment
					for range n {
						if l := <-results; l.c != nil {
							_ = l.c.Close()
						}
					}
				}(running)
				return r.c, nil
			}
			if firstErr == nil {
				firstErr = r.err
			}
			if next < len(addrs) {
				start()
				t.Reset(dialStagger)
			}
		}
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
