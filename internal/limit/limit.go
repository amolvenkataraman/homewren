// SPDX-License-Identifier: AGPL-3.0-or-later

// Package limit holds the small in-memory rate limiters shared by the HTTP
// API and the XMPP front door: per-address token buckets (IPv6 keyed by /64)
// and a backoff after failed passwords, per account and place.
package limit

import (
	"log"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IPKey is the rate-limit key for an address: the address itself for IPv4,
// its /64 for IPv6 (one subscriber usually holds a whole /64, so keying by
// the full address would give an attacker 2^64 buckets). Anything that
// doesn't parse is returned as is.
func IPKey(addr string) string {
	s := addr
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		s = ap.Addr().String()
	}
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	if err != nil {
		return addr
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// DefaultMax is how many keys a Limiter or Backoff tracks before it evicts.
const DefaultMax = 10000

// Limiter is a token bucket per key, tracking at most DefaultMax keys. When
// it's full it evicts the buckets that lose the least information: first the
// ones that have refilled completely (equivalent to new), then those that have
// spent at most one token, then the fullest. A key that is being refused keeps
// its state however many other keys appear (the old code wiped the whole map,
// handing a busy guesser a fresh burst).
type Limiter struct {
	mu     sync.Mutex
	burst  float64
	refill time.Duration
	max    int
	b      map[string]*bucket
	now    func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// New makes a limiter: burst tokens, one more every refill.
func New(burst int, refill time.Duration) *Limiter {
	if burst < 1 {
		burst = 1
	}
	return &Limiter{burst: float64(burst), refill: refill, max: DefaultMax, b: map[string]*bucket{}, now: time.Now}
}

// SetMax changes how many keys are tracked (tests).
func (l *Limiter) SetMax(n int) { l.mu.Lock(); l.max = n; l.mu.Unlock() }

// Len is the number of tracked keys (tests).
func (l *Limiter) Len() int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.b) }

// Allow takes a token for key, or reports false when there is none.
func (l *Limiter) Allow(key string) bool {
	ok, _ := l.Take(key)
	return ok
}

// Take is Allow that also says how many seconds until the next token.
func (l *Limiter) Take(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.b[key]
	if b == nil {
		if len(l.b) >= l.max {
			l.evict(now)
		}
		b = &bucket{tokens: l.burst, last: now}
		l.b[key] = b
	}
	b.tokens += float64(now.Sub(b.last)) / float64(l.refill)
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false, RetryAfter(time.Duration((1 - b.tokens) * float64(l.refill)))
	}
	b.tokens--
	return true, 0
}

// evict makes room. Called with mu held, only when the map is full.
func (l *Limiter) evict(now time.Time) {
	level := func(b *bucket) float64 {
		t := b.tokens + float64(now.Sub(b.last))/float64(l.refill)
		return min(t, l.burst)
	}
	for _, floor := range []float64{l.burst, l.burst - 1} {
		for k, b := range l.b {
			if level(b) >= floor {
				delete(l.b, k)
			}
		}
		if len(l.b) < l.max {
			return
		}
	}
	var fullest string
	most := -1.0
	for k, b := range l.b {
		if t := level(b); t > most {
			fullest, most = k, t
		}
	}
	delete(l.b, fullest)
}

// maxUser is the longest name Backoff remembers (usernames are at most 64).
const maxUser = 64

// Backoff slows down password guessing against one account. After Free
// failures in a row, each further failure imposes a wait of Base, then twice
// that, and so on up to Max. A success clears it. Failures older than Forget
// are forgotten.
//
// It counts twice, so that a stranger's guesses never keep the person out
// (Begin): each place guesses come from (an address, or a device that proved
// it signed in before) has its own count, and the account has one for all the
// places it doesn't know. The account's count goes by places, not guesses, so
// one address alone never makes anyone else wait; and a place the account
// signed in from before doesn't wait for it at all.
//
// Callers key it by the username as typed (lower-cased), whether or not the
// account exists, and answer a waiting account exactly as they would an
// unknown one waiting, so it reveals nothing about which accounts exist.
type Backoff struct {
	Free   int
	Base   time.Duration
	Max    time.Duration
	Forget time.Duration

	mu  sync.Mutex
	max int
	m   map[string]*strike // by account, and by account + "\x00" + place
	n   int                // numbers attempts that count by themselves
	now func() time.Time
}

type strike struct {
	fails   int
	last    time.Time       // last failure
	until   time.Time       // no attempt before this
	pending map[string]int  // attempts being checked now, by what they count as
	seen    map[string]bool // what counted already, while there are free failures left
}

// Defaults for NewBackoff: 5 free failures, then 1 s doubling up to 10 min;
// forgotten after an hour without failures.
const (
	BackoffFree   = 5
	BackoffBase   = time.Second
	BackoffMax    = 10 * time.Minute
	BackoffForget = time.Hour
)

// NewBackoff makes a Backoff with the default schedule.
func NewBackoff() *Backoff {
	return &Backoff{Free: BackoffFree, Base: BackoffBase, Max: BackoffMax, Forget: BackoffForget,
		max: DefaultMax, m: map[string]*strike{}, now: time.Now}
}

// Attempt is a password being checked. It counts from Begin on, so guesses
// sent at the same moment can't all pass before the first one fails. End it
// with Fail or OK; Cancel (safe to defer) ends one that wasn't checked.
type Attempt struct {
	b    *Backoff
	keys []attemptKey
}

type attemptKey struct{ key, as string }

// Begin starts checking a password for user from a place, or says how long to
// wait first (nil Attempt). known: the account signed in from there before,
// so only the place's own failures count.
func (b *Backoff) Begin(user, place string, known bool) (*Attempt, time.Duration) {
	if len(user) > maxUser { // no account has such a name, and it would take our memory
		return &Attempt{}, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	at := &Attempt{b: b, keys: []attemptKey{{user + "\x00" + place, strconv.Itoa(b.n)}}}
	if !known {
		at.keys = append(at.keys, attemptKey{user, place})
	}
	now := b.now()
	var wait time.Duration
	for _, k := range at.keys {
		wait = max(wait, b.waitLocked(k.key, k.as, now))
	}
	if wait > 0 {
		return nil, wait
	}
	for _, k := range at.keys {
		s := b.strikeLocked(k.key, now)
		if s.pending == nil {
			s.pending = map[string]int{}
		}
		s.pending[k.as]++
	}
	return at, 0
}

func (a *Attempt) end(done func(s *strike, k attemptKey, now time.Time)) {
	if a.b == nil {
		return
	}
	b := a.b
	a.b = nil
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for _, k := range a.keys {
		s := b.m[k.key]
		if s == nil {
			s = b.strikeLocked(k.key, now) // cleared meanwhile
		}
		if s.pending[k.as]--; s.pending[k.as] <= 0 {
			delete(s.pending, k.as)
		}
		if done != nil {
			done(s, k, now)
		}
		if s.fails == 0 && len(s.pending) == 0 {
			delete(b.m, k.key)
		}
	}
}

// Fail ends an attempt with a wrong password.
func (a *Attempt) Fail() {
	b := a.b
	a.end(func(s *strike, k attemptKey, now time.Time) {
		if s.fails <= b.Free && s.seen[k.as] {
			s.last = now
			return
		}
		b.failLocked(s, k.as, now)
	})
}

// OK ends an attempt with the right password: the failures it waited behind
// are cleared.
func (a *Attempt) OK() {
	a.end(func(s *strike, _ attemptKey, _ time.Time) { s.clear() })
}

// Cancel ends an attempt whose password wasn't checked; after Fail or OK it
// does nothing.
func (a *Attempt) Cancel() { a.end(nil) }

func (s *strike) clear() { s.fails, s.seen, s.last, s.until = 0, nil, time.Time{}, time.Time{} }

// waitLocked is how long an attempt that counts as `as` must wait.
func (b *Backoff) waitLocked(key, as string, now time.Time) time.Duration {
	s := b.m[key]
	if s == nil {
		return 0
	}
	if s.fails > 0 && now.Sub(s.last) >= b.Forget {
		s.clear()
	}
	if d := s.until.Sub(now); d > 0 {
		return d
	}
	switch busy := len(s.pending); {
	case s.fails > b.Free && busy > 0: // one at a time now
		return b.Base
	case s.fails <= b.Free && s.fails+busy > b.Free && s.pending[as] == 0 && !s.seen[as]:
		return b.Base // those being checked may all be wrong
	}
	return 0
}

func (b *Backoff) strikeLocked(key string, now time.Time) *strike {
	s := b.m[key]
	if s == nil {
		if len(b.m) >= b.max {
			b.evict(now)
		}
		s = &strike{}
		b.m[key] = s
	}
	return s
}

func (b *Backoff) failLocked(s *strike, as string, now time.Time) time.Duration {
	if s.fails > 0 && now.Sub(s.last) >= b.Forget {
		s.clear()
	}
	s.fails++
	s.last = now
	if s.fails <= b.Free {
		if s.seen == nil {
			s.seen = map[string]bool{}
		}
		s.seen[as] = true
		return 0
	}
	s.seen = nil // from here on every failure counts
	d := b.Base
	for i := s.fails - b.Free - 1; i > 0 && d < b.Max; i-- {
		d *= 2
	}
	d = min(d, b.Max)
	s.until = now.Add(d)
	return d
}

// Wait is how long the account makes a place it doesn't know wait (0: now).
func (b *Backoff) Wait(user string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.waitLocked(user, "", b.now())
}

// Fail records a failed password from one more place the account doesn't
// know, and returns the wait it now imposes on such places.
func (b *Backoff) Fail(user string) time.Duration {
	if len(user) > maxUser {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.n++
	return b.failLocked(b.strikeLocked(user, now), strconv.Itoa(b.n), now)
}

// Success clears the account's failures, from every place.
func (b *Backoff) Success(user string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, s := range b.m {
		if k == user || strings.HasPrefix(k, user+"\x00") {
			s.clear()
			if len(s.pending) == 0 {
				delete(b.m, k)
			}
		}
	}
}

func (b *Backoff) evict(now time.Time) {
	var oldest string
	var oldestT time.Time
	for k, s := range b.m {
		if len(s.pending) > 0 {
			continue
		}
		if now.Sub(s.last) >= b.Forget || (s.fails <= b.Free && now.Sub(s.last) >= time.Minute) {
			delete(b.m, k)
			continue
		}
		if oldest == "" || s.last.Before(oldestT) {
			oldest, oldestT = k, s.last
		}
	}
	if len(b.m) >= b.max && oldest != "" {
		delete(b.m, oldest)
	}
}

// RetryAfter rounds a wait up to whole seconds, at least 1.
func RetryAfter(d time.Duration) int {
	n := int((d + time.Second - 1) / time.Second)
	if n < 1 {
		n = 1
	}
	return n
}

// LogFailure logs a refused login in one stable line for fail2ban and the
// like, never with the password:
//
//	login failed: ip=203.0.113.9 user="alice" via=http reason=wrong_password
//
// via is http or xmpp; reason is one of wrong_password, unknown_user,
// disabled, backoff, rate_limited, busy. The username is quoted and cut to 64
// bytes, so whatever was typed can't forge another line.
func LogFailure(via, ip, user, reason string) {
	if len(user) > 64 {
		user = user[:64]
	}
	log.Printf("login failed: ip=%s user=%s via=%s reason=%s", ip, strconv.Quote(user), via, reason)
}
