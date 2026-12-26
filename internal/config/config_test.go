// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import "testing"

func clearEnv(t *testing.T) {
	for _, k := range Known {
		t.Setenv(k, "")
	}
	t.Setenv("DATABASE_URL", "postgres://x/y")
}

// Registration is closed unless HOMEWREN_ALLOW_REGISTER=true (finding 6).
func TestRegistrationClosedByDefault(t *testing.T) {
	clearEnv(t)
	t.Setenv("HOMEWREN_TRUSTED_PROXIES", "127.0.0.1")
	t.Setenv("HOMEWREN_PUBLIC_URL", "https://chat.example.org")
	c, err := FromEnv(false)
	if err != nil {
		t.Fatal(err)
	}
	if c.AllowRegister {
		t.Fatal("registration must default to closed")
	}
	t.Setenv("HOMEWREN_ALLOW_REGISTER", "true")
	if c, _ = FromEnv(false); !c.AllowRegister {
		t.Fatal("HOMEWREN_ALLOW_REGISTER=true")
	}
}

// -insecure-plaintext-for-testing listens on the loopback unless HOMEWREN_LISTEN
// is set explicitly (the live LAN test setup sets HOMEWREN_LISTEN=0.0.0.0:8080).
func TestInsecureListensOnLoopback(t *testing.T) {
	clearEnv(t)
	c, err := FromEnv(true)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:8443" || c.PublicURL != "http://localhost:8443" {
		t.Fatalf("listen %q, public %q", c.Listen, c.PublicURL)
	}
	t.Setenv("HOMEWREN_LISTEN", "0.0.0.0:8080")
	if c, _ = FromEnv(true); c.Listen != "0.0.0.0:8080" || c.PublicURL != "http://localhost:8080" {
		t.Fatalf("explicit: listen %q, public %q", c.Listen, c.PublicURL)
	}
	// With TLS the default stays every interface.
	clearEnv(t)
	t.Setenv("HOMEWREN_TRUSTED_PROXIES", "127.0.0.1")
	t.Setenv("HOMEWREN_PUBLIC_URL", "https://chat.example.org")
	if c, _ = FromEnv(false); c.Listen != ":8443" {
		t.Fatalf("TLS default listen %q", c.Listen)
	}
}
