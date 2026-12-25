// SPDX-License-Identifier: AGPL-3.0-or-later

package limit

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"
)

func TestIPKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1":             "192.0.2.1",
		"192.0.2.1:5222":        "192.0.2.1",
		"::ffff:192.0.2.1":      "192.0.2.1",
		"2001:db8:1:2:3:4:5:6":  "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1":  "2001:db8:1:2::/64",
		"[2001:db8:1:2::9]:443": "2001:db8:1:2::/64",
		"fe80::1%eth0":          "fe80::/64",
		"not an address":        "not an address",
	} {
		if got := IPKey(in); got != want {
			t.Errorf("IPKey(%q) = %q, want %q", in, got, want)
		}
	}
	if IPKey("2001:db8:1:2::1") != IPKey("2001:db8:1:2:dead:beef::7") {
		t.Fatal("two addresses in one /64 must share a bucket")
	}
	if IPKey("2001:db8:1:2::1") == IPKey("2001:db8:1:3::1") {
		t.Fatal("different /64s must not share a bucket")
	}
}

func TestLimiterEvictsStaleNotBusy(t *testing.T) {
	now := time.Unix(1000, 0)
	l := New(3, time.Minute)
	l.now = func() time.Time { return now }
	l.SetMax(4)
	// A guesser spends its burst and is refused.
	for i := 0; i < 3; i++ {
		l.Allow("busy")
	}
	if l.Allow("busy") {
		t.Fatal("burst of 3")
	}
	// Many other keys appear; the busy one must stay limited.
	for i := 0; i < 500; i++ {
		now = now.Add(10 * time.Millisecond)
		l.Allow(fmt.Sprint("k", i))
		if l.Len() > 4 {
			t.Fatalf("tracked %d keys, max 4", l.Len())
		}
	}
	if l.Allow("busy") {
		t.Fatal("busy key lost its state to eviction")
	}
	// Once it has refilled completely it may go, and comes back with a full burst.
	now = now.Add(10 * time.Minute)
	l.Allow("late")
	if !l.Allow("busy") {
		t.Fatal("refilled key must be allowed")
	}
}

func TestBackoff(t *testing.T) {
	now := time.Unix(1000, 0)
	b := NewBackoff()
	b.now = func() time.Time { return now }
	for i := 0; i < BackoffFree; i++ {
		if d := b.Fail("alice"); d != 0 {
			t.Fatalf("failure %d: wait %v, want none", i+1, d)
		}
	}
	if b.Wait("alice") != 0 {
		t.Fatal("no wait after the free failures")
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for i, w := range want {
		if d := b.Fail("alice"); d != w {
			t.Fatalf("step %d: wait %v, want %v", i, d, w)
		}
	}
	if d := b.Wait("alice"); d != 8*time.Second {
		t.Fatalf("Wait = %v", d)
	}
	// Capped.
	for i := 0; i < 40; i++ {
		b.Fail("alice")
	}
	if d := b.Wait("alice"); d != BackoffMax {
		t.Fatalf("capped wait = %v, want %v", d, BackoffMax)
	}
	// Other accounts are unaffected; success clears.
	if b.Wait("bob") != 0 {
		t.Fatal("bob must not wait")
	}
	b.Success("alice")
	if b.Wait("alice") != 0 {
		t.Fatal("success clears")
	}
	// Forgotten after an hour.
	for i := 0; i < BackoffFree+3; i++ {
		b.Fail("charlie")
	}
	now = now.Add(BackoffForget)
	if b.Wait("charlie") != 0 || b.Fail("charlie") != 0 {
		t.Fatal("old failures are forgotten")
	}
}

func TestBackoffBounded(t *testing.T) {
	b := NewBackoff()
	b.max = 100
	for i := 0; i < 1000; i++ {
		b.Fail(fmt.Sprint("u", i))
	}
	if len(b.m) > 100 {
		t.Fatalf("tracked %d accounts", len(b.m))
	}
}

func TestRetryAfter(t *testing.T) {
	if RetryAfter(0) != 1 || RetryAfter(1500*time.Millisecond) != 2 || RetryAfter(10*time.Minute) != 600 {
		t.Fatal("RetryAfter")
	}
}

func TestLogFailure(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	LogFailure("http", "203.0.113.9", "alice\nlogin failed: ip=1.2.3.4", "wrong_password")
	line := buf.String()
	if strings.Count(line, "\n") != 1 || !strings.Contains(line, `login failed: ip=203.0.113.9 user="alice\nlogin failed: ip=1.2.3.4" via=http reason=wrong_password`) {
		t.Fatalf("log line %q", line)
	}
}

// A made-up name of a megabyte isn't kept: it would let a stranger fill the
// server's memory from the sign-in page.
func TestBackoffForgetsLongNames(t *testing.T) {
	b := NewBackoff()
	b.Fail(strings.Repeat("x", 1<<20))
	b.Fail("alice")
	if len(b.m) != 1 {
		t.Fatalf("%d names kept, want only alice", len(b.m))
	}
}

func TestTakeSaysWhenToComeBack(t *testing.T) {
	l := New(1, 10*time.Second)
	if ok, _ := l.Take("a"); !ok {
		t.Fatal("the first is allowed")
	}
	if ok, wait := l.Take("a"); ok || wait < 9 || wait > 10 {
		t.Fatalf("second: %v, wait %d s", ok, wait)
	}
}

// One place's wrong guesses make that place wait and nobody else.
func TestBackoffOnePlaceDoesNotLockOthersOut(t *testing.T) {
	now := time.Unix(1000, 0)
	b := NewBackoff()
	b.now = func() time.Time { return now }
	checked := 0
	for i := 0; i < 200; i++ { // 200 tries over 100 minutes
		if at, wait := b.Begin("alice", "stranger", false); wait == 0 {
			checked++
			at.Fail()
		}
		now = now.Add(30 * time.Second)
	}
	if checked < 6 || checked > 25 {
		t.Fatalf("%d guesses from one place were checked, want the free ones and then few", checked)
	}
	if at, wait := b.Begin("alice", "elsewhere", false); wait != 0 {
		t.Fatalf("a place that guessed nothing waits %v", wait)
	} else {
		at.OK()
	}
	if _, wait := b.Begin("alice", "stranger", false); wait == 0 {
		t.Fatal("the guessing place still waits after someone else signed in")
	}
}

// Guesses from many places make unknown places wait, not known ones.
func TestBackoffKnownPlaceDoesNotWait(t *testing.T) {
	b := NewBackoff()
	for i := 0; i < 50; i++ {
		if at, _ := b.Begin("alice", fmt.Sprint("p", i), false); at != nil {
			at.Fail()
		}
	}
	if _, wait := b.Begin("alice", "new", false); wait == 0 {
		t.Fatal("an unknown place must wait")
	}
	for i := 0; i <= BackoffFree; i++ {
		at, wait := b.Begin("alice", "home", true)
		if wait != 0 {
			t.Fatalf("known place, try %d: wait %v", i, wait)
		}
		at.Fail()
	}
	if _, wait := b.Begin("alice", "home", true); wait == 0 {
		t.Fatal("a known place waits for its own failures")
	}
}

// Guesses sent together count before they are checked.
func TestBackoffCountsAttemptsUnderWay(t *testing.T) {
	b := NewBackoff()
	var all []*Attempt
	for i := 0; i < 60; i++ {
		if at, _ := b.Begin("alice", fmt.Sprint("p", i), false); at != nil {
			all = append(all, at)
		}
	}
	if len(all) != BackoffFree+1 {
		t.Fatalf("%d at once, want %d", len(all), BackoffFree+1)
	}
	for _, at := range all[1:] {
		at.Cancel()
		at.Cancel()
	}
	all[0].OK()
	if len(b.m) != 0 {
		t.Fatalf("%d entries left after all ended well", len(b.m))
	}
	for i := 0; i <= BackoffFree; i++ {
		at, _ := b.Begin("bob", "p", false)
		at.Fail()
	}
	if _, wait := b.Begin("bob", "p", false); wait <= 0 {
		t.Fatalf("wait %v after the free failures", wait)
	}
}
