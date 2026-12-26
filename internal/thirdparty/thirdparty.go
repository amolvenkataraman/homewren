// SPDX-License-Identifier: AGPL-3.0-or-later

// Package thirdparty enforces spec §5.4: HFCP is a secure channel, not a
// wiretap. Each category on the list has an action. "refuse" (vendor push,
// hosted messaging, public STUN/TURN and hosted media, telemetry, code CDNs,
// AI APIs, big-tech services) is enforced like plaintext and never
// configurable away: homewren won't connect to those hosts, run on them, or accept
// web clients they serve. "warn" (tunnels, app hosting, cloud
// infrastructure, and third-party proxies detected from request headers) is
// allowed but reported, so clients can show people who is in the path.
// Operators can only add hosts.
//
// Each category also has a level: the security lock it sets (spec §5.4).
// A refused category is "compromised" (red), except an end-to-end encrypted
// service run by one company ("middleman", amber, reached only by a bridge:
// Signal, matrix.org; red again in a bridged chat that isn't end-to-end
// encrypted, spec §10.7). A warned provider that keeps TLS end to end
// (Tailscale, a TCP tunnel) is "middleman" (amber: it sees who connects and when); one that terminates
// TLS (Cloudflare's proxy or Tunnel, ngrok HTTP, app hosting, CDNs) is
// "compromised" (red: it can read every message), though still allowed.
//
// The built-in list is spec/third-party-hosts.json, embedded. Operator
// additions live in the blocked_hosts table and are loaded with SetCustom.
// They can only add: a custom entry never softens a built-in one, and an
// entry with a category the list doesn't know refuses (fail closed).
package thirdparty

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"homewren/spec"
)

// Actions.
const (
	Refuse = "refuse"
	Warn   = "warn"
)

// Levels a category sets on the security lock (spec §5.4): the provider sees
// only metadata (Middleman, amber), or it decrypts the traffic (Compromised,
// red). They are the lock levels' wire names.
const (
	Middleman   = "middleman"
	Compromised = "compromised"
)

// Category is a kind of third party and what HFCP does about it.
type Category struct {
	Action string `json:"action"`
	Level  string `json:"level"`
	Why    string `json:"why"`
}

// Decrypts reports whether the category's providers terminate TLS, so they
// can read every message (level compromised).
func (c Category) Decrypts() bool { return c.Level == Compromised }

// Entry is one listed host.
type Entry struct {
	Host     string `json:"host"`
	Category string `json:"category"`
	Action   string `json:"action"`
	Level    string `json:"level"`
	Custom   bool   `json:"custom,omitempty"`
	Note     string `json:"note,omitempty"`
}

// Decrypts reports whether the entry's provider terminates TLS.
func (e Entry) Decrypts() bool { return e.Level == Compromised }

type list struct {
	Version    string                     `json:"version"`
	Categories map[string]Category        `json:"categories"`
	Hosts      map[string][]string        `json:"hosts"`
	Proxy      map[string]json.RawMessage `json:"proxy_headers"`
}

type proxyRule struct{ name, header, contains string }

// Proxy is a third-party proxy detected from request headers, and the
// headers that showed it (canonical names, e.g. "Cf-Ray").
type Proxy struct {
	Name    string
	Headers []string
}

var (
	builtin    map[string]Entry
	categories map[string]Category
	version    string
	proxies    []proxyRule
	custom     atomic.Pointer[map[string]Entry]
)

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

func init() {
	var l list
	if err := json.Unmarshal(spec.ThirdPartyHosts, &l); err != nil {
		panic("thirdparty: spec/third-party-hosts.json: " + err.Error())
	}
	version, categories = l.Version, l.Categories
	for name, c := range categories {
		if c.Action != Refuse && c.Action != Warn {
			panic("thirdparty: category " + name + ": bad action " + c.Action)
		}
		switch {
		case c.Action == Refuse && c.Level != Middleman:
			c.Level = Compromised // refused is red, unless the category says the company sees only metadata (end-to-end encrypted services, reached only by a bridge)
		case c.Level == "":
			c.Level = Compromised // a warned category that doesn't say: assume it decrypts (fail closed)
		case c.Level != Middleman && c.Level != Compromised:
			panic("thirdparty: category " + name + ": bad level " + c.Level)
		}
		categories[name] = c
	}
	builtin = map[string]Entry{}
	for cat, hosts := range l.Hosts {
		c, ok := categories[cat]
		if !ok {
			panic("thirdparty: unknown category " + cat)
		}
		for _, h := range hosts {
			if !hostRe.MatchString(h) {
				panic("thirdparty: bad host " + h)
			}
			if _, dup := builtin[h]; dup {
				panic("thirdparty: duplicate host " + h)
			}
			builtin[h] = Entry{Host: h, Category: cat, Action: c.Action, Level: c.Level}
		}
	}
	for name, raw := range l.Proxy {
		if name == "$comment" {
			continue
		}
		var rules [][]string
		if err := json.Unmarshal(raw, &rules); err != nil {
			panic("thirdparty: proxy_headers." + name + ": " + err.Error())
		}
		for _, r := range rules {
			p := proxyRule{name: name, header: http.CanonicalHeaderKey(r[0])}
			if len(r) > 1 {
				p.contains = strings.ToLower(r[1])
			}
			proxies = append(proxies, p)
		}
	}
	sort.SliceStable(proxies, func(i, j int) bool { return proxies[i].name < proxies[j].name })
	empty := map[string]Entry{}
	custom.Store(&empty)
}

// Version is the built-in list's version.
func Version() string { return version }

// Categories maps category names to their action and reason.
func Categories() map[string]Category { return categories }

// IsBuiltin reports whether host is exactly a built-in entry.
func IsBuiltin(host string) bool { _, ok := builtin[normalize(host)]; return ok }

// SetCustom replaces the operator's additions (from the blocked_hosts table).
// An entry whose category the list doesn't know refuses (fail closed).
func SetCustom(es []Entry) {
	m := make(map[string]Entry, len(es))
	for _, e := range es {
		c, ok := categories[e.Category]
		if !ok {
			c = Category{Action: Refuse, Level: Compromised}
		}
		e.Host, e.Custom, e.Action, e.Level = normalize(e.Host), true, c.Action, c.Level
		m[e.Host] = e
	}
	custom.Store(&m)
}

// All lists every entry, built-in and custom, sorted by host.
func All() []Entry {
	c := *custom.Load()
	out := make([]Entry, 0, len(builtin)+len(c))
	for _, e := range builtin {
		out = append(out, e)
	}
	for h, e := range c {
		if _, ok := builtin[h]; !ok {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

// ValidHost reports whether h is a domain name an entry can hold.
func ValidHost(h string) bool { n := normalize(h); return hostRe.MatchString(n) && len(n) <= 253 }

// Normalize is the form hosts are matched in: lowercase ASCII (IDNA
// A-labels), without a port, brackets or trailing dots.
func Normalize(host string) string { return normalize(host) }

// dots are the label separators IDNA (UTS #46) maps to ".".
var dots = strings.NewReplacer("。", ".", "．", ".", "｡", ".")

func normalize(host string) string {
	h := strings.TrimSpace(host)
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	if !isASCII(h) {
		// What a resolver or browser would make of it (UTS #46, roughly):
		// compatibility forms (full-width letters) to their plain ones, the
		// ideographic and full-width dots to ".", and each label to its
		// A-label (xn--…).
		h = strings.ToLower(dots.Replace(norm.NFKC.String(dots.Replace(h))))
		labels := strings.Split(h, ".")
		for i, l := range labels {
			if !isASCII(l) {
				if a, ok := punycode(l); ok {
					labels[i] = "xn--" + a
				}
			}
		}
		h = strings.Join(labels, ".")
	}
	return strings.TrimRight(strings.ToLower(h), ".")
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// punycode encodes one label (RFC 3492), without the xn-- prefix.
func punycode(label string) (string, bool) {
	const (
		base, tmin, tmax, skew, damp = 36, 1, 26, 38, 700
		initialBias, initialN        = 72, 128
	)
	digit := func(d int) byte {
		if d < 26 {
			return byte('a' + d)
		}
		return byte('0' + d - 26)
	}
	adapt := func(delta, num int, first bool) int {
		if first {
			delta /= damp
		} else {
			delta /= 2
		}
		delta += delta / num
		k := 0
		for delta > ((base-tmin)*tmax)/2 {
			delta /= base - tmin
			k += base
		}
		return k + (base-tmin+1)*delta/(delta+skew)
	}
	rs := []rune(label)
	var out []byte
	for _, r := range rs {
		if r < 0x80 {
			out = append(out, byte(r))
		}
	}
	b := len(out)
	h := b
	if b > 0 {
		out = append(out, '-')
	}
	n, delta, bias := initialN, 0, initialBias
	for h < len(rs) {
		m := int(^uint32(0) >> 1)
		for _, r := range rs {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		if (m-n)*(h+1) > 1<<30 {
			return "", false
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, r := range rs {
			if int(r) < n {
				delta++
			}
			if int(r) == n {
				q := delta
				for k := base; ; k += base {
					t := k - bias
					if t < tmin {
						t = tmin
					} else if t > tmax {
						t = tmax
					}
					if q < t {
						break
					}
					out = append(out, digit(t+(q-t)%(base-t)))
					q = (q - t) / (base - t)
				}
				out = append(out, digit(q))
				bias = adapt(delta, h+1, h == b)
				delta = 0
				h++
			}
		}
		delta++
		n++
	}
	return string(out), true
}

// stricter reports whether a refuses or shows worse than b: refuse beats
// warn, and red beats amber.
func stricter(a, b Entry) bool {
	if a.Action != b.Action {
		return a.Action == Refuse
	}
	return a.Level == Compromised && b.Level != Compromised
}

// Match returns the entry that host falls under: the host itself or any
// parent domain on the list, whatever its action. The most specific entry
// wins, so a refused service under a warned parent domain is still refused.
// An operator's entry adds and never softens: when a built-in entry for the
// host or a parent domain is stricter than the most specific custom one,
// the built-in one wins.
func Match(host string) (Entry, bool) {
	h := normalize(host)
	c := *custom.Load()
	var found *Entry
	for {
		if e, ok := builtin[h]; ok {
			if found == nil || stricter(e, *found) {
				return e, true
			}
			return *found, true
		}
		if e, ok := c[h]; ok && found == nil {
			found = &e
		}
		i := strings.IndexByte(h, '.')
		if i < 0 {
			if found != nil {
				return *found, true
			}
			return Entry{}, false
		}
		h = h[i+1:]
	}
}

// Softens reports whether an operator's entry for host in category would be
// milder than the built-in list already is for it (spec §5.4: operators can
// only add). Match never lets it take effect; the API refuses to store it.
func Softens(host, category string) bool {
	c, ok := categories[category]
	if !ok {
		return false
	}
	h := normalize(host)
	for {
		if e, ok := builtin[h]; ok {
			return stricter(e, Entry{Action: c.Action, Level: c.Level})
		}
		i := strings.IndexByte(h, '.')
		if i < 0 {
			return false
		}
		h = h[i+1:]
	}
}

// Error is a refused third-party connection.
type Error struct {
	Host  string
	Entry Entry
	What  string // what was refused, e.g. "connect to", "a web client served by"
}

func (e *Error) Error() string {
	return fmt.Sprintf("refused to %s %s: a third party (%s, listed as %s). HFCP is a secure channel, not a wiretap (spec §5.4)",
		e.What, e.Host, categoryLabel(e.Entry.Category), e.Entry.Host)
}

var labels = map[string]string{
	"push": "vendor push service", "messaging": "hosted messaging service", "platforms": "messaging platform",
	"rtc": "public media/STUN/TURN service", "telemetry": "telemetry service", "cdn": "CDN", "relay": "hosted relay",
	"ai": "hosted AI service", "hosting": "third-party hosting", "bigtech": "big-tech service", "platforms-e2ee": "end-to-end encrypted messaging platform",
	"cloud": "cloud infrastructure", "relay-decrypting": "TLS-terminating tunnel", "cloud-decrypting": "TLS-terminating CDN or proxy",
}

func categoryLabel(c string) string {
	if l, ok := labels[c]; ok {
		return l
	}
	return c
}

// ErrThirdParty matches any *Error with errors.Is.
var ErrThirdParty = errors.New("third party refused")

func (e *Error) Is(target error) bool { return target == ErrThirdParty }

// Check refuses host if it falls under a refuse category. what describes the
// attempt. Warn categories pass; use Warning to report them.
func Check(host, what string) error {
	if e, ok := Match(host); ok && e.Action == Refuse {
		return &Error{Host: normalize(host), Entry: e, What: what}
	}
	return nil
}

// Warning returns the entry when host falls under a warn category.
func Warning(host string) (Entry, bool) {
	if e, ok := Match(host); ok && e.Action == Warn {
		return e, true
	}
	return Entry{}, false
}

// WarningURL is Warning for a URL's host.
func WarningURL(raw string) (Entry, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return Entry{}, false
	}
	return Warning(u.Hostname())
}

// CheckURL refuses a URL whose host is listed.
func CheckURL(raw, what string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("bad URL %q", raw)
	}
	return Check(u.Hostname(), what)
}

// Transport wraps base so that no request (redirects included, since each
// hop is a new RoundTrip) reaches a listed host.
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return guarded{base}
}

type guarded struct{ base http.RoundTripper }

func (g guarded) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := Check(r.URL.Hostname(), "connect to"); err != nil {
		return nil, err
	}
	return g.base.RoundTrip(r)
}

// CloseIdleConnections lets http.Client.CloseIdleConnections through.
func (g guarded) CloseIdleConnections() {
	if c, ok := g.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// DialContext wraps a dial function the same way, for clients that dial
// themselves (it sees the host before DNS resolution).
func DialContext(dial func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if err := Check(addr, "connect to"); err != nil {
			return nil, err
		}
		return dial(ctx, network, addr)
	}
}

// ProxyIn names the third-party proxy a request passed through, or "".
// A CDN or cloud load balancer that terminates TLS can read every message.
func ProxyIn(h http.Header) string { return DetectProxy(h).Name }

// DetectProxy is ProxyIn with the evidence: the first provider whose headers
// the request carries, and every one of that provider's headers it carries.
// Only a proxy that terminated TLS can add request headers, so a match means
// the provider decrypted the traffic. (A client can send such headers too;
// see spec §5.4 on the limits of detection.)
func DetectProxy(h http.Header) Proxy {
	var out Proxy
	for _, p := range proxies {
		if out.Name != "" && p.name != out.Name {
			break
		}
		v := h.Values(p.header)
		if len(v) == 0 {
			continue
		}
		if p.contains == "" || strings.Contains(strings.ToLower(strings.Join(v, ",")), p.contains) {
			out.Name = p.name
			out.Headers = append(out.Headers, p.header)
		}
	}
	return out
}
