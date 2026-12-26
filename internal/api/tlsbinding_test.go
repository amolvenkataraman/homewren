// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"homewren/internal/api"
	"homewren/internal/config"
	"homewren/internal/fed"
	"homewren/internal/tlsbind"
)

// TestTLSBinding: spec §5.4, detecting TLS termination. The app compares the
// server's signed statement with its own side of the connection: directly or
// through a TCP passthrough tunnel the channel bindings match (no one
// decrypted); through a TLS-terminating proxy (Cloudflare's shape) they
// don't, and the proxy can't re-sign the statement.
func TestTLSBinding(t *testing.T) {
	e := newEnv(t)
	origin := httptest.NewUnstartedServer(e.api)
	origin.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	origin.StartTLS()
	defer origin.Close()
	insecureTLS := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13} // test certificates

	fetch := func(base string) (tlsbind.Statement, tlsbind.Seen, string) {
		t.Helper()
		c := &http.Client{Transport: &http.Transport{TLSClientConfig: insecureTLS, ForceAttemptHTTP2: true}}
		res, err := c.Get(base + "/v1/tls-binding")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control %q", res.Header.Get("Cache-Control"))
		}
		var st tlsbind.Statement
		if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(base)
		return st, tlsbind.Seen{Host: u.Host, TLS: res.TLS.Version, Binding: tlsbind.Binding(res.TLS)}, tlsbind.SPKI(res.TLS.PeerCertificates[0])
	}

	// Direct: the app pins the key at first contact (here, a clean one).
	st, mine, _ := fetch(origin.URL)
	pinned, err := fed.ParseKey(st.Key)
	if err != nil {
		t.Fatal(err)
	}
	if st.TLS != tlsbind.AtServer || st.Binding == "" || st.Fingerprint != fed.Fingerprint(pinned) {
		t.Fatalf("statement: %+v", st)
	}
	if r := tlsbind.Check(st, pinned, mine); r != tlsbind.EndToEnd {
		t.Fatalf("direct: %s", r)
	}
	// The key is the server's federation key, the same on every request.
	if st2, _, _ := fetch(origin.URL); st2.Key != st.Key || st2.Binding == st.Binding {
		t.Fatalf("second connection: key %s→%s, binding reused %v", st.Key, st2.Key, st2.Binding == st.Binding)
	}

	// A TCP passthrough tunnel (Tailscale Funnel, ngrok TCP, a VPS doing SNI
	// passthrough): one TLS session end to end, so the bindings match.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", origin.Listener.Addr().String())
			if err != nil {
				in.Close()
				continue
			}
			go func() { io.Copy(out, in); out.Close() }()
			go func() { io.Copy(in, out); in.Close() }()
		}
	}()
	st, mine, _ = fetch("https://" + ln.Addr().String())
	if r := tlsbind.Check(st, pinned, mine); r != tlsbind.EndToEnd {
		t.Fatalf("passthrough: %s", r)
	}

	// A TLS-terminating proxy that re-encrypts to the origin (Cloudflare
	// "Full (strict)"): two sessions, so the bindings differ.
	ou, _ := url.Parse(origin.URL)
	rp := httputil.NewSingleHostReverseProxy(ou)
	rp.Transport = &http.Transport{TLSClientConfig: insecureTLS}
	cdn := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Cf-Ray", "8a1b2c3d-YYZ")
		rp.ServeHTTP(w, r)
	}))
	cdn.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	cdn.StartTLS()
	defer cdn.Close()
	st, mine, _ = fetch(cdn.URL)
	if r := tlsbind.Check(st, pinned, mine); r != tlsbind.Terminated {
		t.Fatalf("terminating proxy: %s", r)
	}
	// It can't sign for the server: a statement under its own key fails the pin.
	_, fake, _ := ed25519.GenerateKey(nil)
	st.Binding = mine.Binding
	st.Key = fed.KeyString(fake.Public().(ed25519.PublicKey))
	st.Sign(fake)
	if r := tlsbind.Check(st, pinned, mine); r != tlsbind.BadKey {
		t.Fatalf("forged statement: %s", r)
	}
	// Without a pinned key the app can't tell (it says so rather than guess).
	// Nor can it strip the signature: with a pinned key that is red too.
	st.Key, st.Sig = fed.KeyString(pinned), ""
	if r := tlsbind.Check(st, pinned, mine); r != tlsbind.Terminated {
		t.Fatalf("stripped signature: %s", r)
	}
	if r := tlsbind.Check(st, nil, mine); r != tlsbind.Unchecked {
		t.Fatalf("unpinned: %s", r)
	}
	// The proxy's header on an unauthenticated request isn't counted
	// (anyone can send one, spec §5.4); the binding check caught it.
	var d struct {
		ThirdParty struct {
			Warnings []struct{ About, Level string }
		} `json:"third_party"`
	}
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	if w := d.ThirdParty.Warnings; len(w) != 0 {
		t.Fatalf("warnings: %+v", w)
	}

	// Test mode: no TLS at all.
	var plain tlsbind.Statement
	e.call("GET", "/v1/tls-binding", "", nil, &plain)
	if plain.TLS != tlsbind.None || plain.Binding != "" || !plain.Verify(pinned) {
		t.Fatalf("plaintext: %+v", plain)
	}
}

// TestTLSBindingProxy: behind the operator's own reverse proxy (Caddy), homewren
// publishes that proxy's certificate pins (HOMEWREN_TLS_PROXY_CERT).
func TestTLSBindingProxy(t *testing.T) {
	caddy := httptest.NewTLSServer(http.NotFoundHandler()) // only for its certificate
	defer caddy.Close()
	certFile := filepath.Join(t.TempDir(), "caddy.crt")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caddy.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, func(c *config.Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
		c.TLSProxyCerts = []string{certFile, filepath.Join(t.TempDir(), "missing.crt")}
	})
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/tls-binding", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var st tlsbind.Statement
	json.NewDecoder(res.Body).Decode(&st)
	pin := tlsbind.SPKI(caddy.Certificate())
	if st.TLS != tlsbind.AtProxy || len(st.SPKI) != 1 || st.SPKI[0] != pin || st.Binding != "" {
		t.Fatalf("statement: %+v", st)
	}
	key, _ := fed.ParseKey(st.Key)
	// The app reached Caddy over TLS at the Host it sent.
	seen := tlsbind.Seen{Host: req.Host, TLS: tls.VersionTLS13, SPKI: pin}
	if req.Host == "" {
		seen.Host = req.URL.Host
	}
	if r := tlsbind.Check(st, key, seen); r != tlsbind.ProxyPin {
		t.Fatalf("own proxy: %s", r)
	}
	seen.SPKI = "sha256/someoneElse="
	if r := tlsbind.Check(st, key, seen); r != tlsbind.Terminated {
		t.Fatalf("another key: %s", r)
	}
}

// Finding 7: behind a proxy, discovery says whether the proxy's key is
// pinned (tls.proxy_pins), so apps can explain a red lock.
func TestProxyPinsInDiscovery(t *testing.T) {
	caddy := httptest.NewTLSServer(http.NotFoundHandler())
	defer caddy.Close()
	certFile := filepath.Join(t.TempDir(), "caddy.crt")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caddy.Certificate().Raw}), 0o600)
	for _, tc := range []struct {
		files []string
		want  string
	}{
		{nil, api.ProxyPinsMissing},
		{[]string{filepath.Join(t.TempDir(), "missing.crt")}, api.ProxyPinsUnreadable},
		{[]string{certFile}, api.ProxyPinsOK},
	} {
		e := newEnv(t, func(c *config.Config) {
			c.Insecure = false
			c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
			c.TLSProxyCerts = tc.files
		})
		var d struct {
			TLS *struct {
				ProxyPins string `json:"proxy_pins"`
			} `json:"tls"`
		}
		if _, _, err := e.callH("GET", "/.well-known/hfcp", "", map[string]string{"X-Forwarded-Proto": "https"}, nil, &d); err != nil {
			t.Fatal(err)
		}
		if d.TLS == nil || d.TLS.ProxyPins != tc.want {
			t.Errorf("%v: tls %+v, want proxy_pins %s", tc.files, d.TLS, tc.want)
		}
		if st, _ := e.api.ProxyPinState(); st != tc.want {
			t.Errorf("%v: ProxyPinState %s", tc.files, st)
		}
	}
}
