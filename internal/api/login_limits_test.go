// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"homewren/internal/config"
	"homewren/internal/limit"
)

func loginFrom(e *env, xff, user, pw string) (int, *apiErr) {
	e.t.Helper()
	h := map[string]string{"X-Forwarded-Proto": "https"}
	if xff != "" {
		h["X-Forwarded-For"] = xff
	}
	st, _, err := e.callH("POST", "/v1/auth/login", "", h, map[string]string{"username": user, "password": pw}, nil)
	return st, err
}

// Finding 2: the per-address login limit keys IPv6 by /64, so hopping
// addresses inside one subscriber's prefix gains nothing.
func TestLoginLimitIPv6Slash64(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.AuthBurst = 3
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	})
	e.register("alice")
	for i := 0; i < 3; i++ {
		if _, err := loginFrom(e, fmt.Sprintf("2001:db8:1:2::%x", i+1), "alice", "password-alice"); err != nil {
			t.Fatalf("attempt %d: %+v", i, err)
		}
	}
	if _, err := loginFrom(e, "2001:db8:1:2:ffff::7", "alice", "password-alice"); err == nil || err.Code != "rate_limited" {
		t.Fatalf("another address in the same /64: %+v, want rate_limited", err)
	}
	// Another /64 has its own budget.
	if _, err := loginFrom(e, "2001:db8:1:3::1", "alice", "password-alice"); err != nil {
		t.Fatalf("another /64: %+v", err)
	}
}

// Finding 2: wrong passwords against one account back off exponentially,
// whichever addresses they come from, and an unknown account gets exactly
// the same answers (no user enumeration).
func TestLoginAccountBackoff(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	})
	e.register("alice")
	run := func(user string) []string {
		var out []string
		for i := 0; i < limit.BackoffFree+2; i++ {
			// Each guess from a different address: the per-IP limit doesn't apply.
			_, err := loginFrom(e, fmt.Sprintf("198.51.100.%d", i+1), user, "not-the-password")
			if err == nil {
				t.Fatalf("%s: wrong password accepted", user)
			}
			out = append(out, fmt.Sprintf("%d %s", err.Status, err.Code))
		}
		return out
	}
	known := run("alice")
	// Even the right password waits now. (At once: the first wait is short, and hashing is slow on a busy machine.)
	if _, err := loginFrom(e, "198.51.100.200", "alice", "password-alice"); err == nil || err.Code != "rate_limited" || !strings.Contains(err.Msg, "retry_after 1") && !strings.Contains(err.Msg, "retry_after 2") {
		t.Fatalf("right password during backoff: %+v", err)
	}
	unknown := run("zed")
	want := []string{}
	for i := 0; i < limit.BackoffFree+1; i++ {
		want = append(want, "401 auth.invalid")
	}
	want = append(want, "429 rate_limited")
	if strings.Join(known, ",") != strings.Join(want, ",") {
		t.Fatalf("alice: %v, want %v", known, want)
	}
	if strings.Join(unknown, ",") != strings.Join(known, ",") {
		t.Fatalf("unknown account answered differently: %v vs %v", unknown, known)
	}
	// Bob is unaffected.
	e.register("bob")
	if _, err := loginFrom(e, "198.51.100.201", "bob", "password-bob"); err != nil {
		t.Fatalf("bob: %+v", err)
	}
}
