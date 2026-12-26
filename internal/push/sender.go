// SPDX-License-Identifier: AGPL-3.0-or-later

package push

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"homewren/internal/thirdparty"
)

const (
	sendTimeout = 15 * time.Second
	maxRespBody = 64 << 10 // read at most this much of a push service's answer
	maxErrBody  = 256      // and quote at most this much of it in an error
	maxEndpoint = 2048
	topicMaxLen = 32
	ttlSeconds  = 86400
)

// ErrBlockedAddress is returned (wrapped) when a push endpoint resolves to an
// address the Sender may not reach.
var ErrBlockedAddress = errors.New("push: endpoint address not allowed")

// StatusError is a push service's answer other than 2xx, 404 or 410.
type StatusError struct {
	Code       int
	RetryAfter string // the Retry-After header, if any (e.g. on 429)
	Body       string // the start of the response body
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("push: push service answered %d: %q", e.Code, e.Body)
}

// Sender posts encrypted Web Push messages signed with a VAPID key.
// It is safe for concurrent use.
type Sender struct {
	vapid   *VAPID
	subject string
	client  *http.Client
	jwts    jwtCache
	now     func() time.Time
	hosts   Hosts // the only push services Send may reach (nil only in tests)
}

// NewSender returns a Sender that signs with v and puts subject (a
// "mailto:" or "https:" URL identifying the operator) in the VAPID JWT.
// It sends only to endpoints on hosts (see Hosts). allowPrivate lets it
// reach loopback, private and link-local addresses, for a push service on
// the home network.
func NewSender(v *VAPID, subject string, allowPrivate bool, hosts Hosts) *Sender {
	s := newSender(v, subject, allowPrivate, nil)
	s.hosts = hosts
	if s.hosts == nil {
		s.hosts = Hosts{}
	}
	return s
}

// newSender is NewSender with extra trusted roots, for tests.
func newSender(v *VAPID, subject string, allowPrivate bool, roots *x509.CertPool) *Sender {
	return &Sender{
		vapid:   v,
		subject: subject,
		client:  newClient(allowPrivate, roots),
		now:     time.Now,
	}
}

// newClient makes the HTTP client for push services: https only, no
// redirects, no proxy, a timeout, and (unless allowPrivate) a dialer that
// refuses blocked addresses after DNS resolution.
func newClient(allowPrivate bool, roots *x509.CertPool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			return checkDial(network, address, allowPrivate)
		},
	}
	tr := &http.Transport{
		Proxy:                  nil, // a proxy would hide the destination from the guard
		DialContext:            thirdparty.DialContext(dialer.DialContext),
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    4,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  sendTimeout,
		MaxResponseHeaderBytes: 16 << 10,
	}
	return &http.Client{
		Transport: thirdparty.Transport(httpsOnly{tr}),
		Timeout:   sendTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// httpsOnly refuses any request that isn't https, as a second line behind
// ValidateEndpoint.
type httpsOnly struct{ rt http.RoundTripper }

func (h httpsOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return nil, errors.New("push: refusing non-https request")
	}
	return h.rt.RoundTrip(r)
}

// checkDial is the dialer's Control hook: address is the resolved ip:port
// about to be connected to.
func checkDial(network, address string, allowPrivate bool) error {
	if allowPrivate {
		return nil
	}
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return fmt.Errorf("%w: network %s", ErrBlockedAddress, network)
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
	}
	if blockedAddr(ap.Addr()) {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, ap.Addr())
	}
	return nil
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),     // "this network"
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved, and broadcast
	netip.MustParsePrefix("fec0::/10"),     // deprecated site-local
}

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// blockedAddr reports whether a push may not be sent to a: loopback, private
// (RFC 1918, fc00::/7), link-local, unspecified, multicast, CGNAT and a few
// other non-public ranges. IPv4-mapped and NAT64 addresses are judged by the
// IPv4 address inside.
func blockedAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() {
		return true
	}
	if a.Is6() && nat64.Contains(a) {
		b := a.As16()
		return blockedAddr(netip.AddrFrom4([4]byte(b[12:])))
	}
	if a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() {
		return true
	}
	a = a.WithZone("")
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ValidateEndpoint checks that a push endpoint is an absolute https URL with
// a host and no user info. It does not resolve the host; the Sender's dialer
// checks the address it actually connects to.
func ValidateEndpoint(endpoint string) error {
	if len(endpoint) > maxEndpoint {
		return errors.New("push: endpoint too long")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("push: bad endpoint: %w", err)
	}
	if u.Scheme != "https" {
		return errors.New("push: endpoint must be https://")
	}
	if u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return errors.New("push: bad endpoint host")
	}
	return nil
}

// Topic turns any string into a valid Topic header value: at most 32
// characters of the base64url alphabet (RFC 8030 §5.4).
func Topic(s string) string {
	h := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(h[:])[:topicMaxLen]
}

// Options are the per-message push headers (RFC 8030 §5).
type Options struct {
	// Topic (hashed by Topic) lets a newer push with the same topic replace
	// an undelivered older one. Empty: no Topic header.
	Topic string
	// TTL is how long the push service keeps an undelivered push, in
	// seconds. Zero means the default, 86400; a call's ring uses 45.
	TTL int
	// Urgency is very-low, low, normal or high. Empty means high.
	Urgency string
}

// Send encrypts payload for sub and posts it to the push service with the
// headers in opts. gone is true when the push service says the
// subscription no longer exists (404 or 410); the caller should delete it.
// Any other non-2xx answer is a *StatusError.
func (s *Sender) Send(ctx context.Context, sub Subscription, payload []byte, opts Options) (gone bool, err error) {
	if err := ValidateEndpoint(sub.Endpoint); err != nil {
		return false, err
	}
	if s.hosts != nil {
		if err := s.hosts.Check(sub.Endpoint); err != nil {
			return false, err
		}
	}
	u, _ := url.Parse(sub.Endpoint)
	body, err := Encrypt(sub, payload)
	if err != nil {
		return false, err
	}
	jwt, err := s.jwts.token(s.vapid, audience(u), s.subject, s.now())
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	ttl, urgency := opts.TTL, opts.Urgency
	if ttl <= 0 {
		ttl = ttlSeconds
	}
	switch urgency {
	case "very-low", "low", "normal", "high":
	default:
		urgency = "high"
	}
	req.Header.Set("TTL", strconv.Itoa(ttl))
	req.Header.Set("Urgency", urgency)
	if opts.Topic != "" {
		req.Header.Set("Topic", Topic(opts.Topic))
	}
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+s.vapid.PublicKey())

	resp, err := s.client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	head, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrBody))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxRespBody))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return false, nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return true, nil
	default:
		return false, &StatusError{
			Code:       resp.StatusCode,
			RetryAfter: resp.Header.Get("Retry-After"),
			Body:       string(head),
		}
	}
}
