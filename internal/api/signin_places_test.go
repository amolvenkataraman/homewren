// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"sync"
	"testing"

	"homewren/internal/config"
	"homewren/internal/limit"
)

func behindProxy(c *config.Config) {
	c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
}

func from(ip string) map[string]string {
	return map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-For": ip}
}

type loggedIn struct {
	Token string `json:"token"`
}

// wrongFrom sends n wrong passwords for user from an address.
func wrongFrom(e *env, ip, user string, n int) {
	for i := 0; i < n; i++ {
		loginFrom(e, ip, user, "not-the-password")
	}
}

// Someone else's wrong guesses don't keep a person out (spec §5).
func TestStrangersGuessesDontKeepAPersonOut(t *testing.T) {
	e := newEnv(t, behindProxy)
	tok := e.user("alice").token

	// One address guessing only makes itself wait: alice signs in anywhere.
	wrongFrom(e, "198.51.100.1", "alice", limit.BackoffFree+3)
	if _, err := loginFrom(e, "198.51.100.1", "alice", "password-alice"); err == nil || err.Code != "rate_limited" {
		t.Fatalf("the guessing address: %+v, want rate_limited", err)
	}
	if _, err := loginFrom(e, "203.0.113.1", "alice", "password-alice"); err != nil {
		t.Fatalf("alice from a new address: %+v", err)
	}

	// Her session is in use at home, so home is known without a sign-in there.
	if st, _, err := e.callH("GET", "/v1/me", tok, from("203.0.113.50"), nil, nil); st != 200 {
		t.Fatalf("GET /me: %d %+v", st, err)
	}
	// Guesses from many addresses: new places wait, the known ones don't.
	for i := 0; i < limit.BackoffFree+4; i++ {
		wrongFrom(e, fmt.Sprintf("198.51.100.%d", 100+i), "alice", 1)
	}
	for _, home := range []string{"203.0.113.1", "203.0.113.50"} {
		if _, err := loginFrom(e, home, "alice", "password-alice"); err != nil {
			t.Fatalf("alice from %s: %+v", home, err)
		}
	}
	// Alice's own typos at home still count there.
	wrongFrom(e, "203.0.113.50", "alice", limit.BackoffFree+1)
	if _, err := loginFrom(e, "203.0.113.50", "alice", "password-alice"); err == nil || err.Code != "rate_limited" {
		t.Fatalf("home after many wrong passwords there: %+v, want rate_limited", err)
	}
}

// Behind something that hides addresses everyone has the same one. A device
// the person signed in on before proves it with its old session.
func TestKnownDeviceSignsInFromASharedAddress(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { behindProxy(c); c.AuthBurst = 8 })
	e.register("alice")
	e.register("bob")
	const shared = "203.0.113.9"
	in := func(user, pw, known string) (string, *apiErr) {
		var r loggedIn
		_, _, err := e.callH("POST", "/v1/auth/login", "", from(shared), map[string]string{"username": user, "password": pw, "known_device": known}, &r)
		return r.Token, err
	}
	proof := func(tok string) string {
		h := sha256.Sum256([]byte(tok))
		return hex.EncodeToString(h[:])
	}
	tok, err := in("alice", "password-alice", "")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := in("bob", "password-bob", "")
	if err != nil {
		t.Fatal(err)
	}
	if st, _, err := e.callH("POST", "/v1/auth/logout", tok, from(shared), nil, nil); st != 204 {
		t.Fatalf("logout: %d %+v", st, err)
	}
	wrongFrom(e, shared, "alice", 20) // the address and the account both wait now

	for name, p := range map[string]string{"none": "", "junk": "xyz", "made up": proof("nothing"), "someone else's": proof(bob)} {
		if _, err := in("alice", "password-alice", p); err == nil || err.Code != "rate_limited" {
			t.Fatalf("proof %s: %+v, want rate_limited", name, err)
		}
	}
	tok2, err := in("alice", "password-alice", proof(tok))
	if err != nil {
		t.Fatalf("alice on her own device: %+v", err)
	}
	if st, _, _ := e.callH("GET", "/v1/me", tok2, from(shared), nil, nil); st != 200 {
		t.Fatalf("GET /me: %d", st)
	}
	// It is no way in: a wrong password is wrong, and they add up.
	last := ""
	for i := 0; i < limit.BackoffFree+2; i++ {
		_, err := in("alice", "not-the-password", proof(tok))
		if err == nil {
			t.Fatal("a wrong password was accepted")
		}
		last = err.Code
	}
	if last != "rate_limited" {
		t.Fatalf("guessing with a proof ends with %q", last)
	}
}

// Passwords sent at the same moment count together (audit A5).
func TestParallelGuessesCountTogether(t *testing.T) {
	e := newEnv(t, behindProxy)
	e.register("alice")
	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := loginFrom(e, fmt.Sprintf("198.51.100.%d", i+1), "alice", "not-the-password")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				got[err.Code]++
			}
		}()
	}
	wg.Wait()
	// The schedule allows the free ones, then one per wait: a slow machine
	// may fit in a few of those.
	if n := got["auth.invalid"]; n < 1 || n > limit.BackoffFree+5 || n+got["rate_limited"] != 30 {
		t.Fatalf("answers: %v", got)
	}
}
