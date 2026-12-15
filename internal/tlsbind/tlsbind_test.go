// SPDX-License-Identifier: AGPL-3.0-or-later

package tlsbind

import (
	"crypto/ed25519"
	"crypto/tls"
	"testing"
	"time"
)

func TestTextAndSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	s := Statement{V: 1, Host: "Chat.Home.Example", TLS: AtProxy, SPKI: []string{"sha256/b=", "sha256/a="}, Time: 1765700000}
	want := "HCP-TLS-v1\nchat.home.example\nproxy\n-\nsha256/a=,sha256/b=\n1765700000"
	if s.Text() != want {
		t.Fatalf("text:\n%s\nwant\n%s", s.Text(), want)
	}
	s.Sign(priv)
	if !s.Verify(pub) {
		t.Fatal("verify")
	}
	for _, change := range []func(*Statement){
		func(s *Statement) { s.TLS = AtServer },
		func(s *Statement) { s.SPKI = []string{"sha256/a="} },
		func(s *Statement) { s.Binding = "x" },
		func(s *Statement) { s.Host = "evil.example" },
		func(s *Statement) { s.Time++ },
	} {
		c := s
		c.SPKI = append([]string(nil), s.SPKI...)
		change(&c)
		if c.Verify(pub) {
			t.Errorf("changed statement still verifies: %+v", c)
		}
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if s.Verify(other) || s.Verify(nil) {
		t.Fatal("verified with another key")
	}
}

func TestBindingNeedsTLS13(t *testing.T) {
	if Binding(nil) != "" || Binding(&tls.ConnectionState{Version: tls.VersionTLS12}) != "" {
		t.Fatal("binding without TLS 1.3")
	}
}

func TestCheckEdges(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	now := time.Now()
	seen := Seen{Host: "chat.home.example", TLS: tls.VersionTLS13, Now: now}
	s := Statement{Host: "chat.home.example", TLS: AtServer, Binding: "abc", Time: now.Unix()}
	s.Sign(priv)
	if Check(s, pub, seen) != Unchecked { // the app couldn't read its own binding (Android 9, a browser)
		t.Fatal("no local binding")
	}
	if Check(s, nil, seen) != Unchecked { // no pinned key: the list decides
		t.Fatal("no pin")
	}
	s = Statement{Host: "chat.home.example", TLS: None, Time: now.Unix()}
	s.Sign(priv)
	if Check(s, pub, Seen{Host: "chat.home.example", Now: now}) != Unchecked { // test mode, plain HTTP on both sides
		t.Fatal("none")
	}
}

// TestSEC2_TLSCheckFailsClosed (M10): with a pinned key, nothing a party in
// the middle can do to the statement leaves the app "unchecked": a stripped
// or broken signature, TLS 1.2 where hcpd claims to end TLS itself (it
// speaks only 1.3), a replayed statement (another host, or too old), a
// "none" statement over TLS, and a proxy statement without pins are all
// terminated (red).
func TestSEC2_TLSCheckFailsClosed(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	now := time.Now()
	sign := func(s Statement) Statement {
		s.Key = "ed25519:" + b64.EncodeToString(pub)
		s.Sign(priv)
		return s
	}
	tls13 := Seen{Host: "chat.home.example", TLS: tls.VersionTLS13, Binding: "abc", SPKI: "sha256/caddy=", Now: now}
	server := sign(Statement{Host: "chat.home.example", TLS: AtServer, Binding: "abc", Time: now.Unix()})
	if r := Check(server, pub, tls13); r != EndToEnd {
		t.Fatalf("the clean case: %s", r)
	}
	stripped := server
	stripped.Sig = ""
	broken := server
	broken.Sig = server.Sig[:len(server.Sig)-4] + "AAAA"
	tls12 := tls13
	tls12.TLS, tls12.Binding = tls.VersionTLS12, ""
	plain := tls13
	plain.TLS, plain.Binding, plain.SPKI = 0, "", ""
	for name, c := range map[string]struct {
		st   Statement
		seen Seen
	}{
		"stripped signature":       {stripped, tls13},
		"broken signature":         {broken, tls13},
		"TLS 1.2 to server":        {server, tls12},
		"another host":             {sign(Statement{Host: "evil.example", TLS: AtServer, Binding: "abc", Time: now.Unix()}), tls13},
		"an old statement":         {sign(Statement{Host: "chat.home.example", TLS: AtServer, Binding: "abc", Time: now.Add(-time.Hour).Unix()}), tls13},
		"from the future":          {sign(Statement{Host: "chat.home.example", TLS: AtServer, Binding: "abc", Time: now.Add(time.Hour).Unix()}), tls13},
		"replayed none over TLS":   {sign(Statement{Host: "chat.home.example", TLS: None, Time: now.Unix()}), tls13},
		"replayed none, old":       {sign(Statement{Host: "chat.home.example", TLS: None, Time: now.Add(-time.Hour).Unix()}), plain},
		"server without a binding": {sign(Statement{Host: "chat.home.example", TLS: AtServer, Time: now.Unix()}), tls13},
		"proxy without pins":       {sign(Statement{Host: "chat.home.example", TLS: AtProxy, Time: now.Unix()}), tls13},
		"proxy, empty pin":         {sign(Statement{Host: "chat.home.example", TLS: AtProxy, SPKI: []string{""}, Time: now.Unix()}), tls13},
		"unknown mode":             {sign(Statement{Host: "chat.home.example", TLS: "elsewhere", Time: now.Unix()}), tls13},
	} {
		if r := Check(c.st, pub, c.seen); r != Terminated {
			t.Errorf("%s: %s, want terminated", name, r)
		}
	}
	// The port and case of the host don't matter; a small clock skew doesn't either.
	ok := sign(Statement{Host: "Chat.Home.Example:8443", TLS: AtProxy, SPKI: []string{"sha256/caddy="}, Time: now.Add(-2 * time.Minute).Unix()})
	if r := Check(ok, pub, Seen{Host: "chat.home.example:8443", TLS: tls.VersionTLS12, SPKI: "sha256/caddy=", Now: now}); r != ProxyPin {
		t.Fatalf("own proxy: %s", r)
	}
	// A statement under another key is a changed key.
	_, other, _ := ed25519.GenerateKey(nil)
	forged := server
	forged.Key = "ed25519:" + b64.EncodeToString(other.Public().(ed25519.PublicKey))
	forged.Sign(other)
	if r := Check(forged, pub, tls13); r != BadKey {
		t.Fatalf("another key: %s", r)
	}
}
