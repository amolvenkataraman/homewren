// SPDX-License-Identifier: AGPL-3.0-or-later

// Package localaccess makes the server reachable at home without the
// internet (spec §4.1): which LAN and VPN addresses it has, and the
// certificate homewren serves on its own local TLS listener.
//
// Two kinds of address, both optional:
//
//   - pinned: homewren listens there itself (HOMEWREN_LOCAL_LISTEN) with its own
//     certificate, normally self-signed. Clients trust it only by its public
//     key, learned over a connection they already trust or checked through the
//     server's long-term key. The key never changes on its own: when the
//     certificate nears its end, a new one is made for the same key, so pins
//     keep working. It names no address: anyone who connects can read a
//     certificate.
//   - public_cert: the reverse proxy's normal certificate, reached at a local
//     IP address (HOMEWREN_LOCAL_PROXY).
//
// Nothing here is ever published without a token: the addresses describe the
// inside of someone's home.
package localaccess

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"homewren/internal/thirdparty"
	"homewren/internal/tlsbind"
	"homewren/internal/tlscert"
)

// Kinds of address.
const (
	Pinned     = "pinned"
	PublicCert = "public_cert"
)

// Address is one entry of GET /addresses.
type Address struct {
	Kind       string   `json:"kind"`
	URL        string   `json:"url"`                   // origin: https://host[:port]
	Connect    string   `json:"connect,omitempty"`     // public_cert: ip:port to connect to
	SPKI       []string `json:"spki,omitempty"`        // pinned: sha256/<base64>
	CertSHA256 string   `json:"cert_sha256,omitempty"` // pinned: as browsers show it
	// Via is the third-party list's entry for the company whose VPN the
	// address belongs to ("ts.net"); empty for the LAN and a VPN of one's own.
	Via string `json:"via,omitempty"`
	// ViaUnknown: the address is in the range Tailscale and others use, and
	// nothing here shows whose VPN it is.
	ViaUnknown bool `json:"via_unknown,omitempty"`
}

// Config is what the operator set.
type Config struct {
	Listen    string   // HOMEWREN_LOCAL_LISTEN: host:port of homewren's local TLS listener; "" = off
	URLs      []string // HOMEWREN_LOCAL_URLS: origins to hand out for it; empty = this machine's LAN and VPN addresses
	Cert, Key string   // HOMEWREN_LOCAL_CERT, HOMEWREN_LOCAL_KEY: the operator's own files; empty = made in Dir
	Proxy     []string // HOMEWREN_LOCAL_PROXY: ip:port where the public name's own proxy answers; "auto" = every LAN and VPN address
	OwnVPN    bool     // HOMEWREN_LOCAL_VPN=own: 100.64.0.0/10 addresses are on a VPN of the operator's own
	PublicURL string
	Dir       string // where the made certificate and key are kept
	// Interfaces lists this machine's addresses (tests replace it).
	Interfaces func() []netip.Addr
	// Via names the company behind a VPN address, and says whether one of this
	// machine's interfaces has it (tests replace it).
	Via func(netip.Addr) (company string, here bool)

	now func() time.Time // tests
}

// Access is local access, configured.
type Access struct {
	cfg    Config
	loader *tlscert.Loader // the operator's own files, or nil

	mu      sync.Mutex
	key     *ecdsa.PrivateKey
	cert    *tls.Certificate // the made certificate
	checked time.Time
	ownPin  string // the operator's certificate's key, as last seen
	refused sync.Once
}

const (
	validity    = 800 * 24 * time.Hour // Apple refuses more than 825 days, even for a certificate the person trusts
	renewBefore = 60 * 24 * time.Hour
	recheck     = time.Minute
)

// released is a time this code can't be running before. A board without a
// battery clock starts in the past until it reaches a time server.
var released = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// New checks cfg and, when homewren is to listen, loads or makes the certificate.
func New(cfg Config) (*Access, error) {
	if cfg.Interfaces == nil {
		cfg.Interfaces = Interfaces
	}
	if cfg.Via == nil {
		cfg.Via = Via
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	a := &Access{cfg: cfg}
	if cfg.Listen == "" {
		return a, nil
	}
	if cfg.Cert != "" {
		l, err := tlscert.New(cfg.Cert, cfg.Key)
		if err != nil {
			return nil, fmt.Errorf("local access: %w", err)
		}
		a.loader = l
		return a, nil
	}
	if err := a.load(); err != nil {
		return nil, fmt.Errorf("local access: %w", err)
	}
	return a, nil
}

func (a *Access) certFile() string { return filepath.Join(a.cfg.Dir, "cert.pem") }
func (a *Access) keyFile() string  { return filepath.Join(a.cfg.Dir, "key.pem") }

// load reads the kept key and certificate, making what is missing.
func (a *Access) load() error {
	if err := os.MkdirAll(a.cfg.Dir, 0o700); err != nil {
		return err
	}
	raw, err := os.ReadFile(a.keyFile())
	switch {
	case err == nil:
		b, _ := pem.Decode(raw)
		if b == nil {
			return fmt.Errorf("%s: not a PEM key (every phone has pinned this key: restore it from a backup, or delete it to make a new one)", a.keyFile())
		}
		k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
		if err != nil {
			return fmt.Errorf("%s: %w", a.keyFile(), err)
		}
		ek, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return fmt.Errorf("%s: not an ECDSA key (use HOMEWREN_LOCAL_CERT and HOMEWREN_LOCAL_KEY for your own)", a.keyFile())
		}
		a.key = ek
	case errors.Is(err, os.ErrNotExist):
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			return err
		}
		if err := writeFile(a.keyFile(), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
			return err
		}
		a.key = k
	default:
		return err
	}
	if c, err := tls.LoadX509KeyPair(a.certFile(), a.keyFile()); err == nil {
		a.cert = &c // refresh replaces it if it no longer fits
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refresh()
}

// writeFile replaces a file at once, so a crash never leaves half a key.
func writeFile(name string, b []byte, mode os.FileMode) error {
	tmp := name + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, name)
}

// refresh makes a new certificate, for the same key, when there is none or
// the current one nears its end. One that isn't valid yet stays: then the
// clock is wrong, not the certificate. The caller holds mu.
func (a *Access) refresh() error {
	a.checked = time.Now()
	now := a.cfg.now()
	if a.cert != nil {
		leaf, err := leafOf(a.cert)
		named := err == nil && len(leaf.IPAddresses)+len(leaf.DNSNames) > 0 // made by an older version
		if err == nil && !named && leaf.NotAfter.Sub(now) > renewBefore {
			return nil
		}
		if err == nil && now.Before(leaf.NotBefore) {
			now = leaf.NotBefore.Add(24 * time.Hour)
		}
	}
	if now.Before(released) {
		now = released
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return err
	}
	// No names: everyone who can connect sees the certificate, and the
	// addresses describe the inside of someone's home. Phones go by the key,
	// and a browser asks the person either way.
	t := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "HFCP local access"},
		NotBefore: now.Add(-24 * time.Hour), NotAfter: now.Add(validity),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: false, // it can vouch for nothing but itself
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, a.key.Public(), a.key)
	if err != nil {
		return err
	}
	if err := writeFile(a.certFile(), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	a.cert = &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: a.key}
	return nil
}

func leafOf(c *tls.Certificate) (*x509.Certificate, error) {
	if c.Leaf != nil {
		return c.Leaf, nil
	}
	if len(c.Certificate) == 0 {
		return nil, errors.New("no certificate")
	}
	return x509.ParseCertificate(c.Certificate[0])
}

// current is the certificate in use, checked at most once a minute.
func (a *Access) current() (*tls.Certificate, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loader != nil {
		c, err := a.loader.GetCertificate(nil)
		if err == nil {
			a.noteKey(c)
		}
		return c, err
	}
	if time.Since(a.checked) > recheck {
		if err := a.refresh(); err != nil {
			log.Printf("local access: keeping the current certificate: %v", err)
		}
	}
	if a.cert == nil {
		return nil, errors.New("local access: no certificate")
	}
	return a.cert, nil
}

// noteKey says when the operator's certificate came back from a renewal with
// another key. The caller holds mu.
func (a *Access) noteKey(c *tls.Certificate) {
	leaf, err := leafOf(c)
	if err != nil {
		return
	}
	pin := tlsbind.SPKI(leaf)
	if a.ownPin != "" && a.ownPin != pin {
		log.Print("WARNING: HOMEWREN_LOCAL_CERT has a new key. The phone app checks the server's own key again and goes on; other apps may stay away from the local address until they have connected at the public one, and browsers must accept the certificate again. Renew with the same key to avoid this (certbot: --reuse-key)")
	}
	a.ownPin = pin
}

// Listener passes on only connections made to a local address people are
// told about: the port is usually open on every interface, a public IPv6
// address included, and nobody there needs to learn that this is an HFCP
// server. The rest are closed before TLS says anything.
func (a *Access) Listener(ln net.Listener) net.Listener { return localOnly{ln, a} }

type localOnly struct {
	net.Listener
	a *Access
}

func (l localOnly) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ap, err := netip.ParseAddrPort(c.LocalAddr().String())
		if err == nil && l.a.serves(ap.Addr()) {
			return c, nil
		}
		c.Close()
		l.a.refused.Do(func() {
			log.Printf("local access: closing connections to %s, which isn't one of this server's local addresses. If it should be one, name it in HOMEWREN_LOCAL_URLS", c.LocalAddr())
		})
	}
}

// serves reports whether the local listener answers at ip.
func (a *Access) serves(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if host, _, err := net.SplitHostPort(a.cfg.Listen); err == nil && host != "" {
		if b, err := netip.ParseAddr(host); err != nil || !b.IsUnspecified() {
			return true // bound to that address by the operator
		}
	}
	if ip.IsLoopback() {
		return true
	}
	mine, elsewhere := a.cfg.Interfaces(), false
	for _, o := range a.origins() {
		var h netip.Addr
		u, err := url.Parse(o)
		if err == nil {
			h, err = netip.ParseAddr(u.Hostname())
		}
		if err == nil && h == ip {
			return true
		}
		if err != nil || !slices.Contains(mine, h) {
			elsewhere = true // a name, or the address of the machine around this container
		}
	}
	// Then the connection arrives at an address nobody was told about; it
	// still has to be a private one.
	return elsewhere && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip))
}

// Listens reports whether homewren serves local TLS itself.
func (a *Access) Listens() bool { return a != nil && a.cfg.Listen != "" }

// TLSConfig is for the local listener: TLS 1.3 only, as everywhere.
func (a *Access) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return a.current() },
		NextProtos:     []string{"h2", "http/1.1"},
	}
}

// Pins are the local certificate's public-key pin and its SHA-256 as
// browsers show it.
func (a *Access) Pins() (spki []string, certSHA256 string) {
	if !a.Listens() {
		return nil, ""
	}
	c, err := a.current()
	if err != nil {
		return nil, ""
	}
	leaf, err := leafOf(c)
	if err != nil {
		return nil, ""
	}
	h := sha256.Sum256(leaf.Raw)
	hex := strings.ToUpper(fmt.Sprintf("% x", h[:]))
	return []string{tlsbind.SPKI(leaf)}, strings.ReplaceAll(hex, " ", ":")
}

// Addresses are the local addresses to tell signed-in people about, as they
// are now (a laptop server changes networks).
func (a *Access) Addresses() []Address {
	out := []Address{}
	if a == nil {
		return out
	}
	if a.Listens() {
		if pins, sum := a.Pins(); len(pins) > 0 {
			for _, u := range a.origins() {
				ad := Address{Kind: Pinned, URL: u, SPKI: pins, CertSHA256: sum}
				if p, err := url.Parse(u); err == nil {
					ad.Via, ad.ViaUnknown = a.via(p.Hostname())
				}
				out = append(out, ad)
			}
		}
	}
	for _, c := range a.proxies() {
		ad := Address{Kind: PublicCert, URL: withPort(a.cfg.PublicURL, c.Port()), Connect: c.String()}
		ad.Via, ad.ViaUnknown = a.via(c.Addr().String())
		out = append(out, ad)
	}
	return out
}

// via is whose VPN a host is on, as far as this machine can tell: a name on
// the third-party list (box.tail1234.ts.net), or the interface with that
// address. An address in the range Tailscale shares with others that is on no
// interface here (homewren in a container) is unknown, unless the operator said
// that the VPN is their own.
func (a *Access) via(host string) (company string, unknown bool) {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		if e, ok := thirdparty.Warning(host); ok {
			return e.Host, false
		}
		return "", false
	}
	company, here := a.cfg.Via(ip)
	return company, company == "" && !here && !a.cfg.OwnVPN && cgnat.Contains(ip)
}

// origins of the local listener.
func (a *Access) origins() []string {
	if len(a.cfg.URLs) > 0 {
		return a.cfg.URLs
	}
	host, port, err := net.SplitHostPort(a.cfg.Listen)
	if err != nil {
		return nil
	}
	if host != "" {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.IsUnspecified() {
			return []string{origin(host, port)}
		}
	}
	var out []string
	for _, ip := range a.cfg.Interfaces() {
		out = append(out, origin(ip.String(), port))
	}
	return out
}

func origin(host, port string) string {
	if port == "443" {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return "https://" + host
	}
	return "https://" + net.JoinHostPort(host, port)
}

// proxies are where the public name's own proxy answers locally.
func (a *Access) proxies() []netip.AddrPort {
	u, err := url.Parse(a.cfg.PublicURL)
	if err != nil || u.Scheme != "https" {
		return nil
	}
	port := uint16(443)
	if p, err := strconv.ParseUint(u.Port(), 10, 16); err == nil {
		port = uint16(p)
	}
	var out []netip.AddrPort
	add := func(ap netip.AddrPort) {
		if !slices.Contains(out, ap) {
			out = append(out, ap)
		}
	}
	for _, v := range a.cfg.Proxy {
		if v == "auto" {
			for _, ip := range a.cfg.Interfaces() {
				add(netip.AddrPortFrom(ip, port))
			}
		} else if ap, err := netip.ParseAddrPort(v); err == nil {
			add(ap)
		} else if ip, err := netip.ParseAddr(v); err == nil {
			add(netip.AddrPortFrom(ip, port))
		}
	}
	return out
}

// withPort is an origin with another port.
func withPort(raw string, port uint16) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return origin(u.Hostname(), strconv.Itoa(int(port)))
}

// IPs are the local IP addresses in use, for call media (spec §6.9).
func (a *Access) IPs() []net.IP {
	var out []net.IP
	add := func(ip netip.Addr) {
		ip = ip.Unmap()
		if !ip.IsUnspecified() && !ip.IsMulticast() && !slices.ContainsFunc(out, func(o net.IP) bool { return o.Equal(ip.AsSlice()) }) {
			out = append(out, ip.AsSlice())
		}
	}
	if a == nil {
		return nil
	}
	if a.Listens() {
		for _, h := range a.origins() {
			if u, err := url.Parse(h); err == nil {
				if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
					add(ip)
				}
			}
		}
	}
	for _, ap := range a.proxies() {
		add(ap.Addr())
	}
	return out
}

// PublicPorts: ports of the public name's local proxies other than the
// public one, for discovery asked there.
func (a *Access) PublicPorts() []string {
	var out []string
	if a == nil {
		return out
	}
	for _, ap := range a.proxies() {
		out = append(out, strconv.Itoa(int(ap.Port())))
	}
	return out
}

// ParseOrigin reads an address as the operator writes it for the local
// listener ("192.168.1.10", "homewren.lan:8443", "https://homewren.lan:8443") into an
// origin; a missing port is defPort.
func ParseOrigin(s, defPort string) (string, error) {
	raw := s
	if !strings.Contains(s, "://") {
		if ip, err := netip.ParseAddr(s); err == nil && ip.Is6() {
			s = "[" + s + "]"
		}
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q isn't an address like https://192.168.1.10:8443", raw)
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("%q must be https", raw)
	}
	port := u.Port()
	if port == "" {
		port = defPort
	}
	return origin(strings.ToLower(u.Hostname()), port), nil
}

// skipped interface names: containers and virtual machines, which no phone
// can reach.
var skipped = []string{"docker", "br-", "veth", "virbr", "lxc", "lxd", "podman", "cni", "flannel", "vmnet", "vboxnet"}

var cgnat = netip.MustParsePrefix("100.64.0.0/10") // Tailscale and similar VPNs

// vpnCompanies: interface names of VPNs that a company coordinates and
// relays, and their entry in spec/third-party-hosts.json. A VPN someone runs
// themselves (WireGuard, OpenVPN) is nobody else's and isn't here. Headscale
// uses Tailscale's interface, so it reads as Tailscale: too strict rather
// than too lenient.
var vpnCompanies = map[string]string{"tailscale": "ts.net", "wt": "netbird.io", "zt": "zerotier.com"}

// Via is the company behind the VPN interface ip is on ("" for none), and
// whether ip is on an interface of this machine at all.
func Via(ip netip.Addr) (company string, here bool) {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		for _, ad := range addrs {
			if n, ok := ad.(*net.IPNet); ok && n.IP.Equal(ip.AsSlice()) {
				return companyOf(i.Name), true
			}
		}
	}
	return "", false
}

func companyOf(iface string) string {
	for p, host := range vpnCompanies {
		if rest, ok := strings.CutPrefix(iface, p); ok && (p != "wt" || strings.Trim(rest, "0123456789") == "") {
			return host
		}
	}
	return ""
}

// Interfaces are this machine's LAN and VPN addresses: private IPv4 (and
// 100.64/10, which VPNs use). IPv6 is left out unless the operator names an
// address: most home prefixes change, and one address is enough.
func Interfaces() []netip.Addr {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || slices.ContainsFunc(skipped, func(p string) bool { return strings.HasPrefix(i.Name, p) }) {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, ad := range addrs {
			n, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(n.IP)
			if ip = ip.Unmap(); ok && ip.Is4() && (ip.IsPrivate() || cgnat.Contains(ip)) && !slices.Contains(out, ip) {
				out = append(out, ip)
			}
		}
	}
	return out
}
