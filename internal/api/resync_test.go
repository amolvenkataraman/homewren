// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// Fix-soon (event cursor): a position past the server's last seq (the
// server was restored from an older backup) gets events.resync on the
// long-poll and the WebSocket, instead of a silent wait; GET /sync gives a
// good position again.
func TestEventsResyncAfterRestore(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	alice.direct(bob)
	cur := alice.poll(0, 0).Next
	ahead := cur + 1000

	res, b := e.raw("GET", fmt.Sprintf("/v1/events?after=%d&timeout=1", ahead), alice.token, nil, "")
	var eb struct{ Error struct{ Code string } }
	json.Unmarshal(b, &eb)
	if res.StatusCode != 409 || eb.Error.Code != "events.resync" {
		t.Fatalf("poll ahead: %d %s", res.StatusCode, b)
	}
	// A position the server has reached is fine, even with nothing new.
	if r := alice.poll(cur, 0); r.Next != cur {
		t.Fatalf("poll at the head: %+v", r)
	}

	w := alice.ws(cur)
	defer w.close()
	w.send(map[string]any{"op": "sync", "after": ahead})
	f := w.next(5 * time.Second)
	if f.Op != "error" || f.Error == nil || f.Error.Code != "events.resync" {
		t.Fatalf("ws sync ahead: %+v", f)
	}
	// New events aren't pushed from the bad position...
	alice.direct(e.user("charlie"))
	time.Sleep(300 * time.Millisecond)
	w.send(map[string]any{"op": "ping"})
	if f := w.next(5 * time.Second); f.Op != "pong" {
		t.Fatalf("pushed after a refused sync: %+v", f)
	}
	// ...until a sync from GET /sync's seq.
	var snap struct{ Seq int64 }
	alice.must("GET", "/v1/sync", nil, &snap)
	w.send(map[string]any{"op": "sync", "after": snap.Seq})
	if f := w.next(5 * time.Second); f.Op != "events" {
		t.Fatalf("sync after resync: %+v", f)
	}
}
