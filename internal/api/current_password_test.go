// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"testing"

	"homewren/internal/config"
	"homewren/internal/limit"
)

// logTap collects the log of one test.
type logTap struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logTap) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logTap) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func tapLog(t *testing.T) *logTap {
	tap := &logTap{}
	log.SetOutput(io.MultiWriter(os.Stderr, tap))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return tap
}

// A wrong current password counts and is logged like a wrong sign-in, for
// that session only (audit A8).
func TestWrongCurrentPassword(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { behindProxy(c); c.AuthBurst = 100 })
	alice := e.user("alice").token
	var other loggedIn
	if _, _, err := e.callH("POST", "/v1/auth/login", "", from("203.0.113.1"), map[string]string{"username": "alice", "password": "password-alice"}, &other); err != nil {
		t.Fatal(err)
	}
	tap := tapLog(t)
	change := func(tok, old string) (int, *apiErr) {
		st, _, err := e.callH("POST", "/v1/me/password", tok, from("203.0.113.7"), map[string]string{"old": old, "new": "another-password"}, nil)
		return st, err
	}
	for i := 0; i <= limit.BackoffFree; i++ {
		if st, err := change(other.Token, "guess"); st != 403 || err.Code != "auth.invalid" {
			t.Fatalf("guess %d: %d %+v", i, st, err)
		}
	}
	if st, err := change(other.Token, "password-alice"); st != 429 || err.Code != "rate_limited" {
		t.Fatalf("after the free guesses: %d %+v, want rate_limited", st, err)
	}
	for _, want := range []string{"reason=wrong_password", "reason=backoff"} {
		if !strings.Contains(tap.String(), `login failed: ip=203.0.113.7 user="alice" via=http `+want) {
			t.Errorf("the log lacks %s:\n%s", want, tap.String())
		}
	}
	// The person's own session isn't held up, nor is signing in.
	if _, err := loginFrom(e, "203.0.113.2", "alice", "password-alice"); err != nil {
		t.Fatalf("sign-in: %+v", err)
	}
	if st, err := change(alice, "password-alice"); st != 204 {
		t.Fatalf("the other session: %d %+v", st, err)
	}
}
