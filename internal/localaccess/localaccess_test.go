// SPDX-License-Identifier: AGPL-3.0-or-later

package localaccess

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	ips = []string{"10.0.0.7", "100.64.0.3"}
	b.checked = time.Time{}
	p, s := b.Pins()
	if !slices.Equal(p, pin) {
		t.Fatal("the key changed with the address")
	}
	if s == sum {
		t.Fatal("the certificate doesn't cover the new address")
	}
	leaf, _ := leafOf(b.cert)
	for _, h := range []string{"192.168.1.10", "10.0.0.7", "100.64.0.3"} {
		if leaf.VerifyHostname(h) != nil {
			t.Errorf("certificate lacks %s", h)
		}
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
	ips := []string{"10.8.0.1", "100.100.1.2"}
	a, err := New(Config{Listen: ":8443", Dir: t.TempDir(), Interfaces: ifaces(&ips), PublicURL: "https://chat.home.example", Proxy: []string{"auto"},
		Via: func(ip netip.Addr) string {
			if ip.String() == "100.100.1.2" {
				return "ts.net"
			}
			return ""
		}})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range a.Addresses() {
		if (x.Via == "ts.net") != strings.Contains(x.URL+x.Connect, "100.100.1.2") {
			t.Errorf("%+v", x)
		}
	}
}

func TestParseOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.10": "https://192.168.1.10:8443", "HCP.lan": "https://hcp.lan:8443", "https://hcp.lan": "https://hcp.lan:8443",
		"hcp.lan:443": "https://hcp.lan", "fd00::5": "https://[fd00::5]:8443", "[fd00::5]:9": "https://[fd00::5]:9",
		"http://hcp.lan": "", "https://a@hcp.lan": "", "https://hcp.lan/x": "", "": "",
	} {
		if got, err := ParseOrigin(in, "8443"); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}
