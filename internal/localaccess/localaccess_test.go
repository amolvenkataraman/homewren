// SPDX-License-Identifier: AGPL-3.0-or-later

package localaccess

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"homewren/internal/tlsbind"
)

func ifaces(ips *[]string) func() []netip.Addr {
	return func() (out []netip.Addr) {
		for _, s := range *ips {
			out = append(out, netip.MustParseAddr(s))
		}
		return
	}
}

// The key, which every phone pins, outlives restarts, new addresses and an
// expiring certificate.
func TestKeyStaysWhenAddressesChange(t *testing.T) {
	ips := []string{"192.168.1.10"}
	cfg := Config{Listen: ":8443", Dir: filepath.Join(t.TempDir(), "local-tls"), Interfaces: ifaces(&ips)}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pin, sum := a.Pins()
	if len(pin) != 1 || len(sum) != 95 {
		t.Fatalf("pins %v %q", pin, sum)
	}
	if fi, err := os.Stat(a.keyFile()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	b, err := New(cfg) // a restart changes nothing: browsers accepted this very certificate
	if err != nil {
		t.Fatal(err)
	}
	if p, s := b.Pins(); !slices.Equal(p, pin) || s != sum {
		t.Fatal("a restart made another certificate")
	}
	// New addresses change nothing: the certificate names none, so nobody who
	// connects learns them, and browsers don't have to accept it again.
	ips = []string{"10.0.0.7", "100.64.0.3"}
	b.checked = time.Time{}
	if p, s := b.Pins(); !slices.Equal(p, pin) || s != sum {
		t.Fatal("another certificate for another address")
	}
	leaf, _ := leafOf(b.cert)
	if len(leaf.IPAddresses)+len(leaf.DNSNames)+len(leaf.EmailAddresses)+len(leaf.URIs) != 0 {
		t.Errorf("the certificate tells anyone who connects: %v %v", leaf.IPAddresses, leaf.DNSNames)
	}
	if leaf.IsCA {
		t.Error("the certificate must not be able to sign others")
	}
	if d := leaf.NotAfter.Sub(leaf.NotBefore); d > 825*24*time.Hour {
		t.Errorf("valid %v: Apple refuses it", d)
	}
	// A damaged key is an error, never quietly replaced.
	os.WriteFile(a.keyFile(), []byte("junk"), 0o600)
	if _, err := New(cfg); err == nil {
		t.Fatal("a damaged key was accepted")
	}
}

// A board without a battery clock starts in the past after a power cut. The
// certificate then isn't valid yet by that clock: it stays, or every browser
// would have to accept another one in the middle of the outage.
func TestWrongClockKeepsCertificate(t *testing.T) {
	ips := []string{"192.168.1.10"}
	real := time.Now()
	clock := real
	cfg := Config{Listen: ":8443", Dir: t.TempDir(), Interfaces: ifaces(&ips), now: func() time.Time { return clock }}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pin, sum := a.Pins()
	clock = time.Unix(3600, 0)
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p, s := b.Pins(); !slices.Equal(p, pin) || s != sum {
		t.Fatal("a clock in the past replaced the certificate")
	}
	// Made with such a clock, a certificate still isn't from 1970.
	cfg.Dir = t.TempDir()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := leafOf(c.cert)
	if leaf.NotAfter.Before(real.AddDate(1, 0, 0)) {
		t.Fatalf("already expired or soon: %v", leaf.NotAfter)
	}
	// Near its end it is replaced, with the same key.
	clock = leaf.NotAfter.Add(-24 * time.Hour)
	c.checked = time.Time{}
	was, sum := c.Pins()
	next, _ := leafOf(c.cert)
	if !next.NotAfter.After(leaf.NotAfter) || tlsbind.SPKI(leaf) != was[0] || sum == "" {
		t.Fatal("not renewed")
	}
}

// The listener is on every interface, but only the addresses people are told
// about answer: not a public IPv6 address of the same machine.
func TestServesOnlyLocalAddresses(t *testing.T) {
	ips := []string{"192.168.1.10", "10.8.0.1"}
	mk := func(listen string, urls ...string) *Access {
		a, err := New(Config{Listen: listen, URLs: urls, Dir: t.TempDir(), Interfaces: ifaces(&ips)})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	check := func(what string, a *Access, want map[string]bool) {
		t.Helper()
		for ip, ok := range want {
			if a.serves(netip.MustParseAddr(ip)) != ok {
				t.Errorf("%s: %s: want %v", what, ip, ok)
			}
		}
	}
	check("found by homewren", mk(":8443"), map[string]bool{"192.168.1.10": true, "::ffff:10.8.0.1": true, "127.0.0.1": true, "2001:db8::5": false, "203.0.113.7": false, "172.17.0.1": false, "fd00::5": false})
	check("named, and seen here", mk(":8443", "https://192.168.1.10:8443"), map[string]bool{"192.168.1.10": true, "10.8.0.1": false, "2001:db8::5": false})
	// In a container the connection arrives at an address nobody was told about.
	check("container", mk(":8443", "https://192.168.1.77:8443"), map[string]bool{"172.17.0.2": true, "fd00::2": true, "203.0.113.7": false, "2001:db8::5": false})
	check("a name", mk(":8443", "https://homewren.lan:8443"), map[string]bool{"192.168.1.10": true, "2001:db8::5": false})
	check("bound to one address", mk("203.0.113.7:8443"), map[string]bool{"203.0.113.7": true})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	f := mk(":8443").Listener(fakeLocal{ln, []string{"2001:db8::5", "192.168.1.10"}, new(int)})
	for range 2 {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	c, err := f.Accept()
	if err != nil || !strings.HasPrefix(c.LocalAddr().String(), "192.168.1.10") {
		t.Fatalf("accepted %v %v", c.LocalAddr(), err)
	}
}

// fakeLocal pretends that connections arrived at other addresses.
type fakeLocal struct {
	net.Listener
	at []string
	n  *int
}

type fakeConn struct {
	net.Conn
	at net.Addr
}

func (c fakeConn) LocalAddr() net.Addr { return c.at }
func (f fakeLocal) Accept() (net.Conn, error) {
	c, err := f.Listener.Accept()
	if err != nil {
		return nil, err
	}
	at := net.TCPAddrFromAddrPort(netip.AddrPortFrom(netip.MustParseAddr(f.at[*f.n]), 8443))
	*f.n++
	return fakeConn{c, at}, nil
}

func TestAddresses(t *testing.T) {
	ips := []string{"192.168.1.10", "10.8.0.1"}
	a, err := New(Config{Listen: ":8443", Dir: t.TempDir(), Interfaces: ifaces(&ips), PublicURL: "https://chat.home.example", Proxy: []string{"auto", "192.168.1.10", "192.168.1.11:8444"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range a.Addresses() {
		got = append(got, x.Kind+" "+x.URL+" "+x.Connect)
	}
	want := []string{
		"pinned https://192.168.1.10:8443 ", "pinned https://10.8.0.1:8443 ",
		"public_cert https://chat.home.example 192.168.1.10:443", "public_cert https://chat.home.example 10.8.0.1:443",
		"public_cert https://chat.home.example:8444 192.168.1.11:8444",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if n := len(a.IPs()); n != 3 {
		t.Fatalf("media addresses: %v", a.IPs())
	}
	var off *Access
	if off.Listens() || len(off.Addresses()) != 0 || off.IPs() != nil || off.PublicPorts() != nil {
		t.Fatal("a server without local access has addresses")
	}
}

// A VPN of one's own is nobody else's; Tailscale and the like are named, so
// clients can show them (spec §5.4).
func TestVPNCompanies(t *testing.T) {
	for name, want := range map[string]string{
		"wg0": "", "tun0": "", "eth0": "", "wlan0": "", "wto-home": "", "tailscale0": "ts.net", "wt0": "netbird.io", "ztabc123": "zerotier.com",
	} {
		if got := companyOf(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	ips := []string{"10.8.0.1", "100.100.1.2", "100.101.0.1"}
	here := func(ip netip.Addr) (string, bool) {
		switch ip.String() {
		case "100.100.1.2":
			return "ts.net", true
		case "100.101.0.1":
			return "", true // WireGuard of one's own, in the range Tailscale uses
		}
		return "", false
	}
	via := func(c Config) map[string]string {
		c.Listen, c.Dir, c.Interfaces, c.Via = ":8443", t.TempDir(), ifaces(&ips), here
		a, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, x := range a.Addresses() {
			v := x.Via
			if x.ViaUnknown {
				v += "?"
			}
			out[strings.TrimSuffix(strings.TrimPrefix(x.URL+x.Connect, "https://"), ":8443")] = v
		}
		return out
	}
	if got := via(Config{}); got["10.8.0.1"] != "" || got["100.100.1.2"] != "ts.net" || got["100.101.0.1"] != "" || len(got) != 3 {
		t.Errorf("found: %v", got)
	}
	// By name, or from inside a container, nothing here shows whose it is.
	named := Config{URLs: []string{"https://box.tail1234.ts.net:8443", "https://100.110.0.9:8443", "https://192.168.1.10:8443"}}
	if got := via(named); got["box.tail1234.ts.net"] != "ts.net" || got["100.110.0.9"] != "?" || got["192.168.1.10"] != "" {
		t.Errorf("named: %v", got)
	}
	named.OwnVPN = true // the operator says it is their own
	if got := via(named); got["box.tail1234.ts.net"] != "ts.net" || got["100.110.0.9"] != "" {
		t.Errorf("own VPN: %v", got)
	}
}

func TestParseOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.10": "https://192.168.1.10:8443", "HOMEWREN.lan": "https://homewren.lan:8443", "https://homewren.lan": "https://homewren.lan:8443",
		"homewren.lan:443": "https://homewren.lan", "fd00::5": "https://[fd00::5]:8443", "[fd00::5]:9": "https://[fd00::5]:9",
		"http://homewren.lan": "", "https://a@homewren.lan": "", "https://homewren.lan/x": "", "": "",
	} {
		if got, err := ParseOrigin(in, "8443"); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}
