// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"homewren/internal/store"
)

// bigChat fills a chat with n messages of about 128 KB each.
func bigChat(t *testing.T, e *env, from *client, conv string, n int) {
	t.Helper()
	first := from.say(conv, "small")
	if _, err := e.pool.Exec(context.Background(), `WITH s AS (UPDATE event_seq SET v = v + $2 RETURNING v - $2 AS v),
		m AS (INSERT INTO messages (id, conv_id, n, seq, sender_id, device_id, txn, txn_hash, type, body, fallback)
			SELECT 'm_' || md5($1 || i::text), m.conv_id, m.n + i, s.v + i, m.sender_id, m.device_id, 'big' || i, m.txn_hash, m.type,
				jsonb_build_object('text', repeat('😀', 16000)), repeat('😀', 16000)
			FROM messages m, s, generate_series(1, $2::int) i WHERE m.id = $1 RETURNING id, conv_id, n, seq),
		c AS (UPDATE conversations SET last_n = last_n + $2 WHERE id = (SELECT conv_id FROM messages WHERE id = $1))
		INSERT INTO events (seq, type, conv_id, data) SELECT seq, 'msg.new', conv_id, jsonb_build_object('id', id) FROM m`,
		first.ID, n); err != nil {
		t.Fatal(err)
	}
}

// One member filling a chat with huge messages must not make the server
// build answers of any size for everyone in it: a batch ends by its size
// too, and nothing is skipped (spec §7, §8).
func TestBigMessagesAreServedInParts(t *testing.T) {
	const n, mb = 150, 1 << 20
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	quiet := alice.direct(bob)
	alice.say(quiet.ID, "still here")
	g := alice.group("Family", bob)
	bigChat(t, e, alice, g.ID, n)
	get := func(path string, out any) int {
		t.Helper()
		res, b := e.raw("GET", path, bob.token, nil, "")
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, res.StatusCode, b)
		}
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
		if len(b) > 9*mb {
			t.Errorf("GET %s: %d MB in one answer", strings.Split(path, "?")[0], len(b)/mb)
		}
		return len(b)
	}

	// The long-poll.
	seen, parts := map[string]int{}, 0
	for after := int64(0); ; parts++ {
		var p struct {
			Next   int64
			Events []store.Event
		}
		get(fmt.Sprintf("/v1/events?after=%d", after), &p)
		if len(p.Events) == 0 {
			break
		}
		for _, ev := range p.Events {
			if ev.Type == "msg.new" {
				seen[string(ev.Data[:42])]++
			}
		}
		after = p.Next
	}
	if len(seen) != n+2 {
		t.Errorf("long-poll: %d messages in %d parts, want %d", len(seen), parts, n+2)
	}

	// The snapshot: less of the big chat, all of the quiet one; the rest by paging.
	var snap struct {
		Conversations []store.Conversation
		Messages      map[string][]*store.Message
	}
	get("/v1/sync?limit=200", &snap)
	if len(snap.Messages[quiet.ID]) == 0 || len(snap.Messages[g.ID]) == 0 {
		t.Errorf("sync: %d messages of the quiet chat, %d of the big one", len(snap.Messages[quiet.ID]), len(snap.Messages[g.ID]))
	}
	got := snap.Messages[g.ID]
	want := got[len(got)-1].N
	if want != n+1 && want != n+2 {
		t.Errorf("sync: the newest message is %d", want)
	}
	for more := true; more; {
		for i := len(got) - 1; i >= 0; i-- {
			if got[i].N != want {
				t.Fatalf("history: message %d, want %d", got[i].N, want)
			}
			want--
		}
		var page struct {
			Messages []*store.Message
			More     bool
		}
		get(fmt.Sprintf("/v1/conversations/%s/messages?limit=200&before=%d", g.ID, want+1), &page)
		got, more = page.Messages, page.More
	}

	// The WebSocket sends every part, without waiting for something new.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/ws?token="+bob.token, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 30)
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"op":"sync","after":0}`)); err != nil {
		t.Fatal(err)
	}
	for total := 0; total < n+2; {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("WebSocket after %d messages: %v", total, err)
		}
		if len(b) > 9*mb {
			t.Errorf("WebSocket: %d MB in one frame", len(b)/mb)
		}
		var f struct{ Events []store.Event }
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		for _, ev := range f.Events {
			if ev.Type == "msg.new" {
				total++
			}
		}
	}
}
