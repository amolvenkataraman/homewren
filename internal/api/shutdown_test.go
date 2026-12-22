// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"testing"
	"time"
)

// Fix-soon (clean shutdown): BeginShutdown answers open long-polls at once
// and closes WebSockets, so Shutdown doesn't wait out its deadline on them.
func TestBeginShutdownEndsLongPollsAndSockets(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	w := alice.ws(0)
	next := alice.poll(0, 0).Next
	got := make(chan eventsResp, 1)
	go func() { got <- alice.poll(next, 60) }()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	e.api.BeginShutdown()
	select {
	case r := <-got:
		if len(r.Events) != 0 || r.Next != next {
			t.Fatalf("long-poll at shutdown: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("long-poll still open after BeginShutdown")
	}
	for {
		if _, ok := w.try(3 * time.Second); !ok {
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("WebSocket still open after BeginShutdown")
		}
	}
}
