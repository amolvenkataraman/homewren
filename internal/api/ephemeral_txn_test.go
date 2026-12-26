// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"encoding/json"
	"testing"
	"time"

	"homewren/internal/store"
)

// Fix-soon (ephemeral dedupe): a persist:false send retried with the same
// txn returns the original and isn't delivered twice; the same txn with
// other content is conflict.txn.
func TestEphemeralTxnDedupe(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	ws := bob.ws(bob.poll(0, 0).Next)
	defer ws.close()
	path := "/v1/conversations/" + c.ID + "/messages"
	send := func(text string) (int, *store.Message, *apiErr) {
		var m store.Message
		st, err := alice.call("POST", path, map[string]any{"txn": "eph-1", "type": "msg.text", "persist": false, "body": map[string]string{"text": text}}, &m)
		return st, &m, err
	}
	st1, m1, err := send("psst")
	if err != nil || st1 != 201 {
		t.Fatalf("first: %d %+v", st1, err)
	}
	st2, m2, err := send("psst")
	if err != nil || st2 != 200 || m2.ID != m1.ID {
		t.Fatalf("retry: %d %+v id %s vs %s", st2, err, m2.ID, m1.ID)
	}
	if _, _, err := send("something else"); err == nil || err.Code != "conflict.txn" {
		t.Fatalf("same txn, other text: %+v", err)
	}
	// Bob got it once: the next frame after it is the pong.
	f := ws.next(2 * time.Second)
	var ev struct{ Data store.Message }
	json.Unmarshal(f.Event, &ev)
	if f.Op != "ephemeral" || ev.Data.ID != m1.ID {
		t.Fatalf("frame: %+v", f)
	}
	time.Sleep(200 * time.Millisecond)
	ws.send(map[string]any{"op": "ping"})
	if f := ws.next(2 * time.Second); f.Op != "pong" {
		t.Fatalf("delivered twice: %+v", f)
	}
}
