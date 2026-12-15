// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"encoding/json"
	"testing"
	"time"
)

// Fix-soon (WebSocket op rate limit): a typing flood reaches the others only
// up to the typing budget (each costs a database query), and an op flood
// gets rate_limited instead of an answer to every op.
func TestWSOpRateLimit(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	wa, wb := alice.ws(0), bob.ws(0)
	defer wa.close()
	defer wb.close()

	for range 60 {
		wa.send(map[string]any{"op": "typing", "conv": c.ID, "on": true})
	}
	wa.send(map[string]any{"op": "ping"})
	if f := wa.next(5 * time.Second); f.Op != "pong" {
		t.Fatalf("after typing flood: %+v", f)
	}
	time.Sleep(300 * time.Millisecond)
	wb.send(map[string]any{"op": "ping"})
	typing := 0
	for {
		f := wb.next(5 * time.Second)
		if f.Op == "pong" {
			break
		}
		var ev struct{ Type string }
		json.Unmarshal(f.Event, &ev)
		if f.Op == "ephemeral" && ev.Type == "typing" {
			typing++
		}
	}
	if typing < 5 || typing > 12 {
		t.Fatalf("bob got %d typing frames from a flood of 60 (budget 10)", typing)
	}

	for range 400 {
		wa.send(map[string]any{"op": "ping"})
	}
	pongs, limited := 0, false
	for !limited {
		f := wa.next(5 * time.Second)
		switch {
		case f.Op == "pong":
			pongs++
		case f.Op == "error" && f.Error != nil && f.Error.Code == "rate_limited":
			limited = true
		default:
			t.Fatalf("unexpected frame: %+v", f)
		}
	}
	if pongs >= 400 {
		t.Fatalf("%d pongs for 400 pings", pongs)
	}
}
