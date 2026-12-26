// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import "time"

// WebSocket op budgets (fix-soon: WebSocket op rate limit). Every op a
// socket sends costs from one budget; typing, which costs a database query,
// also from its own. Presence and call ops keep their own limits
// (presence.go, calls_v2.go). A socket over budget gets a rate_limited error
// frame (at most one a second); one that keeps flooding is closed.
var (
	WSOpBurst      = 120.0 // ops at once
	WSOpRate       = 30.0  // ops a second, sustained
	WSTypingBurst  = 10.0  // typing ops at once (apps send one per conversation every 3 s or so)
	WSTypingRate   = 1.0   // typing ops a second, sustained; extra ones are dropped
	WSRefusedLimit = 2000  // refused ops before the socket is closed

	// WSQuietPing: homewren pings a socket (every 30 s, 10 s for the pong) only
	// once its client has sent nothing for this long. The apps ping on their
	// own: the web every 25 s, Android every 25 s on screen and every 3 min
	// in the background, so a phone isn't woken by homewren too. A client that
	// dies silently is noticed within about 4 minutes.
	WSQuietPing = 200 * time.Second
)

// tokens is a single token bucket.
type tokens struct {
	n, burst, rate float64
	last           time.Time
}

func newTokens(burst, rate float64) tokens { return tokens{n: burst, burst: burst, rate: rate} }

func (t *tokens) take(now time.Time) bool {
	if !t.last.IsZero() {
		t.n = min(t.burst, t.n+now.Sub(t.last).Seconds()*t.rate)
	}
	t.last = now
	if t.n < 1 {
		return false
	}
	t.n--
	return true
}

// wsBudget is one socket's op budgets.
type wsBudget struct {
	ops, typing tokens
	refused     int
	warned      time.Time
}

func newWSBudget() *wsBudget {
	return &wsBudget{ops: newTokens(WSOpBurst, WSOpRate), typing: newTokens(WSTypingBurst, WSTypingRate)}
}

// op charges one op. ok: handle it. warn: send a rate_limited frame now.
// closeIt: the socket has kept flooding.
func (b *wsBudget) op(kind string, now time.Time) (ok, warn, closeIt bool) {
	if b.ops.take(now) {
		if kind != "typing" || b.typing.take(now) {
			return true, false, false
		}
		return false, false, false // a dropped typing op: advisory, no answer
	}
	b.refused++
	if b.refused > WSRefusedLimit {
		return false, false, true
	}
	if now.Sub(b.warned) >= time.Second {
		b.warned = now
		return false, true, false
	}
	return false, false, false
}
