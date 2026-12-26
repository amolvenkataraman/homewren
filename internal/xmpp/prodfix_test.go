// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"homewren/internal/limit"
	"homewren/internal/xmpp"
)

// logTap captures the log while a test runs.
type logTap struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logTap) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logTap) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func tapLog(t *testing.T) *logTap {
	tap := &logTap{}
	log.SetOutput(io.MultiWriter(os.Stderr, tap))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return tap
}

func saslFailure(el *xmpp.Element) string {
	if el.Name() != "failure" || len(el.Children) == 0 {
		return el.Name()
	}
	return el.Children[0].Name()
}

// Finding 2, XMPP side: failed passwords back off per account, whichever
// address they come from; an unknown account backs off exactly the same way;
// every failure is logged in one stable line.
func TestProdSASLBackoff(t *testing.T) {
	bo := limit.NewBackoff()
	bo.Free, bo.Base = 2, time.Minute
	e := newEnv(t, func(c *xmpp.Config) { c.Backoff = bo })
	e.user("alice")
	e.user("bob")
	tap := tapLog(t)
	try := func(user, pw string) []string {
		c := e.dial(true)
		c.open()
		var got []string
		for i := 0; i < 4; i++ {
			got = append(got, saslFailure(c.auth(user, pw)))
		}
		return got
	}
	want := []string{"not-authorized", "not-authorized", "not-authorized", "temporary-auth-failure"}
	if got := try("alice", "wrong"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("alice: %v, want %v", got, want)
	}
	if got := try("nobody", "wrong"); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("an unknown account must look the same: %v, want %v", got, want)
	}
	// Even the right password waits now, from a fresh connection.
	c := e.dial(true)
	c.open()
	if r := c.auth("alice", "password-alice"); saslFailure(r) != "temporary-auth-failure" {
		t.Fatalf("alice during backoff: %s", r)
	}
	// Other accounts are unaffected.
	if r := c.auth("bob", "password-bob"); r.Name() != "success" {
		t.Fatalf("bob: %s", r)
	}
	for _, line := range []string{
		`login failed: ip=127.0.0.1 user="alice" via=xmpp reason=wrong_password`,
		`login failed: ip=127.0.0.1 user="alice" via=xmpp reason=backoff`,
		`login failed: ip=127.0.0.1 user="nobody" via=xmpp reason=unknown_user`,
	} {
		if !strings.Contains(tap.String(), line) {
			t.Errorf("log lacks %q", line)
		}
	}
	if strings.Contains(tap.String(), "wrong\"") || strings.Contains(tap.String(), "password-") {
		t.Error("a password reached the log")
	}
}

// Finding 2: the per-address limiter keys IPv6 by /64 (unit-tested in
// internal/limit) and is still enforced on SASL.
func TestProdSASLRateLimit(t *testing.T) {
	e := newEnv(t, func(c *xmpp.Config) { c.AuthBurst = 2 })
	e.user("alice")
	c := e.dial(true)
	c.open()
	c.auth("alice", "wrong")
	c.auth("alice", "wrong")
	if r := c.auth("alice", "password-alice"); saslFailure(r) != "temporary-auth-failure" {
		t.Fatalf("third attempt: %s", r)
	}
}

// Finding 3: before authentication an element is capped at PreAuthStanza;
// afterwards the usual (larger) cap applies.
func TestProdPreAuthStanzaCap(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	c := e.dial(true)
	c.open()
	big := strings.Repeat("a", 20<<10)
	c.nc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	c.nc.Write([]byte(`<auth xmlns='urn:ietf:params:xml:ns:xmpp-sasl' mechanism='PLAIN'>` + big + `</auth>`))
	el := c.next()
	if el.Name() != "error" || !strings.Contains(el.String(), "stanza too large") {
		t.Fatalf("oversized pre-auth element: %s", el)
	}
	if _, err := c.try(2 * time.Second); err == nil {
		t.Fatal("the connection must close")
	}
	// After authentication 20 KiB is fine.
	a := e.login("alice", "big")
	a.send(`<presence><status>` + big + `</status></presence>`)
	if r := a.iq("get", "", `<ping xmlns='urn:xmpp:ping'/>`); r.Get("type") != "result" {
		t.Fatalf("ping after a large stanza: %s", r)
	}
}

// Finding 3: a connection has PreAuthTime in all to authenticate, however
// it trickles; an authenticated one is not limited by it.
func TestProdPreAuthBudget(t *testing.T) {
	e := newEnv(t, func(c *xmpp.Config) { c.PreAuthTime = time.Second })
	e.user("alice")
	c := e.dial(true)
	c.open()
	start := time.Now()
	// Trickle whitespace, which used to keep a connection alive for ever.
	go func() {
		for i := 0; i < 30; i++ {
			time.Sleep(100 * time.Millisecond)
			if _, err := c.nc.Write([]byte(" ")); err != nil {
				return
			}
		}
	}()
	el, err := c.try(5 * time.Second)
	if err != nil || el.Name() != "error" || el.Child("", "connection-timeout") == nil {
		t.Fatalf("pre-auth budget: %v %v", el, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("closed after %v", d)
	}
	a := e.login("alice", "slow")
	time.Sleep(1500 * time.Millisecond)
	if r := a.iq("get", "", `<ping xmlns='urn:xmpp:ping'/>`); r.Get("type") != "result" {
		t.Fatalf("authenticated session cut by the pre-auth budget: %s", r)
	}
}

// Finding 3: connections are capped per address and in all.
func TestProdConnCaps(t *testing.T) {
	for _, tc := range []struct {
		name       string
		perIP, all int
	}{{"per address", 3, 100}, {"in all", 100, 3}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, func(c *xmpp.Config) { c.MaxConnsPerIP, c.MaxConns = tc.perIP, tc.all })
			var cs []*xc
			for i := 0; i < 3; i++ {
				c := e.dial(true)
				c.open()
				cs = append(cs, c)
			}
			waitFor(t, "3 connections", func() bool { return e.xs.Conns() == 3 })
			nc, err := net.Dial("tcp", e.addr)
			if err != nil {
				t.Fatal(err)
			}
			nc.SetReadDeadline(time.Now().Add(3 * time.Second))
			if n, err := nc.Read(make([]byte, 1)); err == nil || n > 0 || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("a 4th connection must be closed at once: %d %v", n, err)
			}
			nc.Close()
			cs[0].nc.Close()
			waitFor(t, "the slot freed", func() bool { return e.xs.Conns() == 2 })
			c := e.dial(true)
			c.open()
		})
	}
}

// flakyListener fails Accept with EMFILE a few times, then works.
type flakyListener struct {
	net.Listener
	mu    sync.Mutex
	fails int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if l.fails > 0 {
		l.fails--
		l.mu.Unlock()
		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: os.NewSyscallError("accept", syscall.EMFILE)}
	}
	l.mu.Unlock()
	return l.Listener.Accept()
}

// Finding 3: accept() backs off and carries on after any error (EMFILE
// included) and returns only once the listener is closed.
func TestProdAcceptSurvivesErrors(t *testing.T) {
	e := newEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fl := &flakyListener{Listener: ln, fails: 5}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.xs.ServeListener(ctx, fl, true) }()
	nc, err := tls.Dial("tcp", ln.Addr().String(), e.clientTL)
	if err != nil {
		t.Fatal(err)
	}
	c := &xc{t: t, e: e, nc: nc, rd: xmpp.NewReader(nc)}
	c.open()
	nc.Close()
	select {
	case err := <-done:
		t.Fatalf("ServeListener returned on accept errors: %v", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeListener: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeListener didn't return after the context ended")
	}
}

// Fix soon (password change): revoking an account's devices, as an
// admin's password reset (store.AdminUpdateUser + hub.KillDevice) and a
// person's own password change do, ends their XMPP sessions, attached or
// waiting to be resumed, and the old stream-management id can't be resumed.
func TestProdRevokeEndsXMPPSessions(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	if _, err := e.st.MakeAdmin(context.Background(), "bob", ""); err != nil {
		t.Fatal(err)
	}
	attached := e.login("alice", "desk")
	waiting := e.login("alice", "phone")
	waiting.send(`<enable xmlns='urn:xmpp:sm:3' resume='true'/>`)
	smID := waiting.expect("enabled", func(el *xmpp.Element) bool { return el.Name() == "enabled" }).Get("id")
	waiting.nc.Close() // detached, waiting to be resumed
	time.Sleep(200 * time.Millisecond)
	if code := bob.call("PATCH", "/v1/admin/users/alice", map[string]any{"password": "a new password"}, nil); code != 200 {
		t.Fatalf("reset: %d", code)
	}
	el := attached.expect("stream error", func(el *xmpp.Element) bool { return el.Name() == "error" })
	if el.Child("", "not-authorized") == nil {
		t.Fatalf("attached session: %s", el)
	}
	c := e.dial(true)
	c.open()
	if r := c.auth("alice", "password-alice"); r.Name() == "success" {
		t.Fatal("the old password still works")
	}
	if r := c.auth("alice", "a new password"); r.Name() != "success" {
		t.Fatalf("new password: %s", r)
	}
	c.open()
	c.send(`<resume xmlns='urn:xmpp:sm:3' previd='` + smID + `' h='0'/>`)
	if r := c.expect("resume answer", func(el *xmpp.Element) bool { return el.Name() == "resumed" || el.Name() == "failed" }); r.Name() != "failed" {
		t.Fatalf("a revoked session was resumed: %s", r)
	}
}

// Guesses made elsewhere don't stop an XMPP app from signing in again at an
// address the person was signed in at before (spec §5).
func TestProdSASLKnownAddress(t *testing.T) {
	bo := limit.NewBackoff()
	bo.Free, bo.Base = 2, time.Minute
	e := newEnv(t, func(c *xmpp.Config) { c.Backoff = bo })
	e.user("alice")
	try := func() string {
		c := e.dial(true)
		c.open()
		return saslFailure(c.auth("alice", "password-alice"))
	}
	if r := try(); r != "success" {
		t.Fatalf("first sign-in: %s", r)
	}
	for i := 0; i < 6; i++ {
		bo.Fail("alice")
	}
	if bo.Wait("alice") == 0 {
		t.Fatal("other places should wait")
	}
	if r := try(); r != "success" {
		t.Fatalf("reconnecting from the same address: %s", r)
	}
}
