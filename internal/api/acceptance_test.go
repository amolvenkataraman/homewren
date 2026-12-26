// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// One test per acceptance test in docs/02-PROTOTYPE-TODAY.md (17 is manual).

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"homewren/internal/config"
	"homewren/internal/store"
)

// 1. Register alice and bob; log in as each from two devices (four tokens).
func TestA01Accounts(t *testing.T) {
	e := newEnv(t)
	e.register("alice")
	e.register("bob")
	a1, a2 := e.login("alice", "phone"), e.login("alice", "laptop")
	b1, b2 := e.login("bob", "phone"), e.login("bob", "laptop")
	seen := map[string]bool{}
	for _, c := range []*client{a1, a2, b1, b2} {
		if seen[c.token] || seen[c.device] {
			t.Fatal("tokens and devices must be distinct")
		}
		seen[c.token], seen[c.device] = true, true
		var me store.User
		c.must("GET", "/v1/me", nil, &me)
		if me.ID != c.user.ID {
			t.Fatal("me mismatch")
		}
	}
	if a1.user.Addr != "alice" {
		t.Fatalf("no domain: addresses are bare, got %q", a1.user.Addr)
	}
	if _, err := e.call("POST", "/v1/auth/register", "", map[string]string{"username": "alice", "password": "whatever123"}, nil); err == nil || err.Code != "conflict.username" {
		t.Fatalf("duplicate username: %+v", err)
	}
	if _, err := e.call("POST", "/v1/auth/login", "", map[string]string{"username": "alice", "password": "nope-nope"}, nil); err == nil || err.Code != "auth.invalid" {
		t.Fatalf("bad password: %+v", err)
	}
	a1.must("POST", "/v1/auth/logout", nil, nil)
	if _, err := a1.call("GET", "/v1/me", nil, nil); err == nil || err.Code != "auth.required" {
		t.Fatalf("revoked token still works: %+v", err)
	}
	a2.must("GET", "/v1/me", nil, nil)
}

// 2. Creating a direct chat twice returns the same conversation.
func TestA02DirectDedupe(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c1 := a.direct(b)
	var c2 store.Conversation
	if st := a.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"bob"}}, &c2); st != 200 {
		t.Fatalf("second create should be 200, got %d", st)
	}
	var c3 store.Conversation
	b.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"alice"}}, &c3)
	if c1.ID != c2.ID || c1.ID != c3.ID {
		t.Fatal("direct conversation not deduplicated")
	}
	if c1.Federation != "off" || c1.Host != nil || strings.Contains(c1.ID, "@") {
		t.Fatalf("new conversation should be local: %+v", c1)
	}
}

// 3. Same txn from the same device returns the identical message; one row.
func TestA03Idempotent(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	req := map[string]any{"txn": "t1", "type": "msg.text", "body": map[string]string{"text": "hi"}}
	var m1, m2 store.Message
	if st := a.must("POST", "/v1/conversations/"+c.ID+"/messages", req, &m1); st != 201 {
		t.Fatalf("want 201, got %d", st)
	}
	if st := a.must("POST", "/v1/conversations/"+c.ID+"/messages", req, &m2); st != 200 {
		t.Fatalf("retry: want 200, got %d", st)
	}
	if m1.ID != m2.ID || m1.N != m2.N || m1.N != 1 {
		t.Fatalf("retry returned a different message: %+v %+v", m1, m2)
	}
	var count int
	e.pool.QueryRow(context.Background(), `SELECT count(*) FROM messages`).Scan(&count)
	if count != 1 {
		t.Fatalf("want 1 row, got %d", count)
	}
	req["body"] = map[string]string{"text": "different"}
	if _, err := a.call("POST", "/v1/conversations/"+c.ID+"/messages", req, nil); err == nil || err.Code != "conflict.txn" {
		t.Fatalf("reused txn: %+v", err)
	}
}

// 4. Bob's two devices both get msg.new: one over WebSocket within 1 s, one via long-poll.
func TestA04Delivery(t *testing.T) {
	e := newEnv(t)
	a, b1 := e.user("alice"), e.user("bob")
	b2 := e.login("bob", "bob-2")
	c := a.direct(b1)
	seq := b1.poll(0, 0).Next
	ws := b1.ws(seq)
	polled := make(chan eventsResp, 1)
	go func() { polled <- b2.poll(seq, 10) }()
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	sent := a.say(c.ID, "hello bob")
	f := ws.next(time.Second)
	if time.Since(start) > time.Second || f.Op != "events" || len(f.Events) != 1 || f.Events[0].Type != "msg.new" {
		t.Fatalf("ws: %+v", f)
	}
	if m := msgOf(t, f.Events[0]); m.ID != sent.ID || m.Body.Text != "hello bob" {
		t.Fatalf("ws message: %+v", m)
	}
	select {
	case r := <-polled:
		if len(r.Events) != 1 || r.Events[0].Type != "msg.new" || r.Next != f.Events[0].Seq {
			t.Fatalf("long-poll: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("long-poll didn't return")
	}
}

// 5. n = 1..20 with no gaps under 20 concurrent sends from 4 devices.
func TestA05ConcurrentNumbering(t *testing.T) {
	e := newEnv(t)
	a1, b1 := e.user("alice"), e.user("bob")
	devs := []*client{a1, e.login("alice", "a2"), b1, e.login("bob", "b2")}
	c := a1.direct(b1)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			devs[i%4].say(c.ID, fmt.Sprintf("m%d", i))
		}(i)
	}
	wg.Wait()
	h := a1.history(c.ID)
	if len(h) != 20 {
		t.Fatalf("want 20, got %d", len(h))
	}
	for i, m := range h {
		if m.N != int64(i+1) {
			t.Fatalf("gap: position %d has n=%d", i, m.N)
		}
	}
}

// 6. Paging with before and limit returns exactly the expected messages in order.
func TestA06Paging(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	for i := 1; i <= 12; i++ {
		a.say(c.ID, fmt.Sprintf("m%d", i))
	}
	var p struct {
		Messages []store.Message
		More     bool
	}
	b.must("GET", "/v1/conversations/"+c.ID+"/messages?limit=5", nil, &p)
	if !p.More || len(p.Messages) != 5 || p.Messages[0].N != 8 || p.Messages[4].N != 12 {
		t.Fatalf("page 1: %+v", p)
	}
	b.must("GET", "/v1/conversations/"+c.ID+"/messages?before=8&limit=5", nil, &p)
	if !p.More || p.Messages[0].N != 3 || p.Messages[4].N != 7 {
		t.Fatalf("page 2: %+v", p)
	}
	b.must("GET", "/v1/conversations/"+c.ID+"/messages?before=3&limit=5", nil, &p)
	if p.More || len(p.Messages) != 2 || p.Messages[0].N != 1 || p.Messages[0].Body.Text != "m1" {
		t.Fatalf("page 3: %+v", p)
	}
}

// 7. Editing: Bob gets msg.edited, history shows the new text, revisions keep the old.
func TestA07Edit(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	m := a.say(c.ID, "helo")
	seq := b.poll(0, 0).Next
	var edited store.Message
	a.must("PATCH", "/v1/messages/"+m.ID, map[string]any{"body": map[string]string{"text": "hello"}}, &edited)
	if !edited.Edited || edited.Body.Text != "hello" {
		t.Fatalf("edit result: %+v", edited)
	}
	r := b.poll(seq, 5)
	if len(r.Events) != 1 || r.Events[0].Type != "msg.edited" || msgOf(t, r.Events[0]).Body.Text != "hello" {
		t.Fatalf("events: %+v", r)
	}
	if h := b.history(c.ID); h[0].Body.Text != "hello" {
		t.Fatal("history not updated")
	}
	var old string
	e.pool.QueryRow(context.Background(), `SELECT body->>'text' FROM revisions WHERE message_id=$1`, m.ID).Scan(&old)
	if old != "helo" {
		t.Fatalf("revision: %q", old)
	}
	if _, err := b.call("PATCH", "/v1/messages/"+m.ID, map[string]any{"body": map[string]string{"text": "x"}}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("bob editing alice's message: %+v", err)
	}
}

// 8. Deleting makes a tombstone for everyone and keeps n reserved.
func TestA08Delete(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	a.say(c.ID, "one")
	m2 := a.say(c.ID, "two")
	var tomb store.Message
	a.must("DELETE", "/v1/messages/"+m2.ID, nil, &tomb)
	if !tomb.Deleted || tomb.Body != nil || tomb.N != 2 {
		t.Fatalf("tombstone: %+v", tomb)
	}
	h := b.history(c.ID)
	if len(h) != 2 || !h[1].Deleted || h[1].Body != nil || h[1].Files != nil {
		t.Fatalf("history: %+v", h)
	}
	if m3 := a.say(c.ID, "three"); m3.N != 3 {
		t.Fatalf("n not reserved: %d", m3.N)
	}
}

// 9. Bob reacts then removes it; both events arrive; no reaction remains.
func TestA09Reactions(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	m := a.say(c.ID, "hi")
	seq := a.poll(0, 0).Next
	key := url.PathEscape("👍")
	b.must("PUT", "/v1/messages/"+m.ID+"/reactions/"+key, nil, nil)
	b.must("PUT", "/v1/messages/"+m.ID+"/reactions/"+key, nil, nil) // idempotent, no event
	if h := a.history(c.ID); len(h[0].Reactions["👍"]) != 1 || h[0].Reactions["👍"][0] != "bob" {
		t.Fatalf("reaction missing: %+v", h[0].Reactions)
	}
	b.must("DELETE", "/v1/messages/"+m.ID+"/reactions/"+key, nil, nil)
	r := a.poll(seq, 0)
	if got := strings.Join(types(r.Events), ","); got != "reaction.added,reaction.removed" {
		t.Fatalf("events: %s", got)
	}
	if h := a.history(c.ID); h[0].Reactions != nil {
		t.Fatalf("reaction should be gone: %+v", h[0].Reactions)
	}
}

// 10. Bob marks read up to 3: Alice sees his marker; his unread count is 0.
func TestA10ReadMarkers(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	for i := 0; i < 3; i++ {
		a.say(c.ID, "x")
	}
	var list []store.Conversation
	b.must("GET", "/v1/conversations", nil, &list)
	if *list[0].Unread != 3 {
		t.Fatalf("bob unread before: %d", *list[0].Unread)
	}
	b.must("POST", "/v1/conversations/"+c.ID+"/read", map[string]int{"n": 3}, nil)
	b.must("POST", "/v1/conversations/"+c.ID+"/read", map[string]int{"n": 1}, nil) // never decreases
	a.must("GET", "/v1/conversations", nil, &list)
	for _, m := range list[0].Members {
		if m.Addr == "bob" && m.ReadN != 3 {
			t.Fatalf("bob's marker: %d", m.ReadN)
		}
		if m.Addr == "alice" && m.ReadN != 3 {
			t.Fatalf("sending should advance alice's own marker: %d", m.ReadN)
		}
	}
	if *list[0].Unread != 0 {
		t.Fatalf("alice's own messages shouldn't be unread: %d", *list[0].Unread)
	}
	b.must("GET", "/v1/conversations", nil, &list)
	if *list[0].Unread != 0 {
		t.Fatalf("bob unread after: %d", *list[0].Unread)
	}
}

// 11. An ephemeral message reaches online devices and is never stored.
func TestA11Ephemeral(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	ws := b.ws(b.poll(0, 0).Next)
	var m store.Message
	a.must("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "e1", "type": "msg.text", "persist": false, "body": map[string]string{"text": "secret sauce"}}, &m)
	if m.N != 0 || m.Persist {
		t.Fatalf("ephemeral: %+v", m)
	}
	f := ws.next(time.Second)
	var ev struct {
		Type string
		Data store.Message
	}
	json.Unmarshal(f.Event, &ev)
	if f.Op != "ephemeral" || ev.Type != "msg.new" || ev.Data.Body.Text != "secret sauce" {
		t.Fatalf("frame: %+v", f)
	}
	if len(b.history(c.ID)) != 0 || len(b.search("sauce")) != 0 {
		t.Fatal("ephemeral message leaked into history or search")
	}
	var n int
	e.pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM messages) + (SELECT count(*) FROM events WHERE data::text LIKE '%sauce%')`).Scan(&n)
	if n != 0 {
		t.Fatal("ephemeral message reached the database")
	}
}

// 12. Typing arrives over WebSocket and never in /v1/events.
func TestA12Typing(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	seq := b.poll(0, 0).Next
	bw := b.ws(seq)
	aw := a.ws(seq)
	aw.send(map[string]any{"op": "typing", "conv": c.ID, "on": true})
	f := bw.next(time.Second)
	var ev struct {
		Type string
		Data struct {
			Addr string
			On   bool
		}
	}
	json.Unmarshal(f.Event, &ev)
	if f.Op != "ephemeral" || ev.Type != "typing" || ev.Data.Addr != "alice" || !ev.Data.On {
		t.Fatalf("typing frame: %+v", f)
	}
	if _, ok := aw.try(200 * time.Millisecond); ok {
		t.Fatal("typing echoed to sender")
	}
	if r := b.poll(seq, 0); len(r.Events) != 0 {
		t.Fatalf("typing in /v1/events: %+v", r)
	}
}

func pngBytes(t *testing.T, w, h int) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fileInfo struct {
	ID   string
	Mime string
	Size int64
	W, H *int
}

func (c *client) upload(data []byte, ctype string) fileInfo {
	c.e.t.Helper()
	res, b := c.e.raw("POST", "/v1/media", c.token, bytes.NewReader(data), ctype)
	if res.StatusCode != 200 {
		c.e.t.Fatalf("upload: %d %s", res.StatusCode, b)
	}
	var f fileInfo
	json.Unmarshal(b, &f)
	return f
}

// 13. PNG upload: id, size, MIME, dimensions; same bytes same id; Bob downloads it.
func TestA13Media(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	data := pngBytes(t, 7, 3)
	f := a.upload(data, "image/png")
	if !strings.HasPrefix(f.ID, "sha256:") || f.Size != int64(len(data)) || f.Mime != "image/png" || f.W == nil || *f.W != 7 || *f.H != 3 {
		t.Fatalf("upload: %+v", f)
	}
	if g := a.upload(data, "application/octet-stream"); g.ID != f.ID || g.Mime != "image/png" {
		t.Fatalf("re-upload: %+v", g)
	}
	if res, _ := e.raw("GET", "/v1/media/"+f.ID, b.token, nil, ""); res.StatusCode != 404 {
		t.Fatalf("bob shouldn't see an unshared file: %d", res.StatusCode)
	}
	var m store.Message
	a.must("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "f1", "type": "msg.file", "files": []map[string]string{{"id": f.ID, "name": "dot.png"}}}, &m)
	if len(m.Files) != 1 || m.Files[0].Mime != "image/png" || *m.Files[0].W != 7 || m.Files[0].URL == "" {
		t.Fatalf("message files: %+v", m.Files)
	}
	res, body := e.raw("GET", "/v1/media/"+f.ID, b.token, nil, "")
	if res.StatusCode != 200 || !bytes.Equal(body, data) || res.Header.Get("Content-Type") != "image/png" || res.Header.Get("Content-Disposition") != "inline" {
		t.Fatalf("download: %d %v", res.StatusCode, res.Header)
	}
}

// 14. Groups: the size limit, and a removed member stops receiving events and new history.
func TestA14Groups(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.GroupLimit = 10 })
	a, b, c := e.user("alice"), e.user("bob"), e.user("carol")
	g := a.group("Family", b, c)
	if len(g.Members) != 3 || g.Type != "group" || *g.Title != "Family" {
		t.Fatalf("group: %+v", g)
	}
	var extra []*client
	for i := 0; i < 8; i++ {
		extra = append(extra, e.user(fmt.Sprintf("u%d", i)))
	}
	for _, u := range extra[:7] {
		a.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": u.user.Addr}, nil)
	}
	if _, err := a.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": extra[7].user.Addr}, nil); err == nil || err.Code != "limit.group_size" {
		t.Fatalf("11th member: %+v", err)
	}
	a.say(g.ID, "before")
	seq := c.poll(0, 0).Next
	if _, err := b.call("DELETE", "/v1/conversations/"+g.ID+"/members/carol", nil, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-owner removing: %+v", err)
	}
	a.must("DELETE", "/v1/conversations/"+g.ID+"/members/carol", nil, nil)
	a.say(g.ID, "after")
	r := c.poll(seq, 0)
	if got := strings.Join(types(r.Events), ","); got != "member.removed" {
		t.Fatalf("carol's events after removal: %s", got)
	}
	h := c.history(g.ID)
	if len(h) != 1 || h[0].Body.Text != "before" {
		t.Fatalf("carol's history: %+v", h)
	}
	if _, err := c.call("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "x", "type": "msg.text", "body": map[string]string{"text": "hi"}}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("removed member sending: %+v", err)
	}
}

// 15. Search finds Alice's word for Bob, and nothing for Dave.
func TestA15Search(t *testing.T) {
	e := newEnv(t)
	a, b, d := e.user("alice"), e.user("bob"), e.user("dave")
	c := a.direct(b)
	a.say(c.ID, "the quick brown fox")
	if r := b.search("brown"); len(r) != 1 || r[0].Body.Text != "the quick brown fox" {
		t.Fatalf("bob: %+v", r)
	}
	if r := d.search("brown"); len(r) != 0 {
		t.Fatalf("dave: %+v", r)
	}
}

// 16. Kill the WebSocket, send three messages, reconnect from the last seq: exactly those three.
func TestA16Reconnect(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	a.say(c.ID, "zero")
	seq := b.poll(0, 0).Next
	w := b.ws(seq)
	w.close()
	var want []string
	for i := 1; i <= 3; i++ {
		want = append(want, a.say(c.ID, fmt.Sprintf("m%d", i)).ID)
	}
	w2 := b.ws(seq) // ws() consumes the initial batch, so sync again by hand
	w2.send(map[string]any{"op": "sync", "after": seq})
	f := w2.next(2 * time.Second)
	if len(f.Events) != 3 {
		t.Fatalf("want 3 events, got %d", len(f.Events))
	}
	for i, ev := range f.Events {
		if ev.Type != "msg.new" || msgOf(t, ev).ID != want[i] || (i > 0 && ev.Seq <= f.Events[i-1].Seq) {
			t.Fatalf("event %d: %+v", i, ev)
		}
	}
}

// 18. Discovery.
func TestA18Discovery(t *testing.T) {
	e := newEnv(t)
	var d map[string]any
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	if d["hfcp"] != "0.1" || d["api"] != e.cfg.PublicURL+"/v1" || d["domain"] != nil {
		t.Fatalf("discovery: %+v", d)
	}
	if lim := d["limits"].(map[string]any); lim["group_size"].(float64) != 50 {
		t.Fatalf("limits: %+v", lim)
	}
}

// 19. Seq ordering under concurrent commits: no client ever skips an event.
func TestA19SeqOrdering(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	ctx := context.Background()
	seq := b.poll(0, 0).Next

	// Hold an event write open: take the counter, insert, don't commit.
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var held int64
	if err := tx.QueryRow(ctx, `UPDATE event_seq SET v = v + 1 RETURNING v`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO events (seq, conv_id, type, data) VALUES ($1, $2, 'test.held', '{}')`, held, c.ID); err != nil {
		t.Fatal(err)
	}
	sent := make(chan store.Message, 1)
	go func() { sent <- a.say(c.ID, "after the held one") }()
	if r := b.poll(seq, 1); len(r.Events) != 0 {
		t.Fatalf("saw events while an earlier seq was uncommitted: %v", types(r.Events))
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-sent
	r := b.poll(seq, 5)
	if len(r.Events) < 1 || r.Events[0].Seq != held {
		t.Fatalf("first event should be the held one (%d): %+v", held, r.Events)
	}

	// 200 concurrent mixed writes; a poller must see a strictly increasing, gap-free list.
	g := a.group("busy", b)
	m := a.say(c.ID, "react to me")
	start := b.poll(0, 0).Next
	var got []int64
	var writersDone atomic.Bool
	pollerDone := make(chan struct{})
	go func() {
		defer close(pollerDone)
		cur := start
		for {
			finished := writersDone.Load() // read before polling, so the last poll covers every write
			r := b.poll(cur, 1)
			for _, ev := range r.Events {
				got = append(got, ev.Seq)
			}
			cur = r.Next
			if finished && len(r.Events) == 0 {
				return
			}
		}
	}()
	var wg sync.WaitGroup
	emojis := []string{"👍", "❤️", "😂", "😮"}
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 4 {
			case 0:
				a.say(c.ID, "x")
			case 1:
				b.say(g.ID, "y")
			case 2:
				b.call("PUT", "/v1/messages/"+m.ID+"/reactions/"+url.PathEscape(emojis[i%16/4]), nil, nil)
			case 3:
				b.call("POST", "/v1/conversations/"+c.ID+"/read", map[string]int{"n": i}, nil)
			}
		}(i)
	}
	wg.Wait()
	writersDone.Store(true)
	<-pollerDone
	var want []int64
	rows, _ := e.pool.Query(ctx, `SELECT seq FROM events WHERE seq > $1 AND conv_id IN ($2, $3) ORDER BY seq`, start, c.ID, g.ID)
	for rows.Next() {
		var s int64
		rows.Scan(&s)
		want = append(want, s)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("poller saw %d events, database has %d\n got %v\nwant %v", len(got), len(want), got, want)
	}
	if !sort.SliceIsSorted(got, func(i, j int) bool { return got[i] < got[j] }) {
		t.Fatal("events out of order")
	}
}

// 20. Deleted means gone: no old text in any replayed event, and no revisions.
func TestA20DeletedIsGone(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	m := a.say(c.ID, "embarrassing typo")
	a.must("PATCH", "/v1/messages/"+m.ID, map[string]any{"body": map[string]string{"text": "still embarrassing"}}, nil)
	a.must("DELETE", "/v1/messages/"+m.ID, nil, nil)
	r := b.poll(0, 0)
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "embarrassing") {
		t.Fatalf("old text in event replay: %s", raw)
	}
	n := 0
	for _, ev := range r.Events {
		if strings.HasPrefix(ev.Type, "msg.") {
			n++
			if mm := msgOf(t, ev); !mm.Deleted || mm.Body != nil {
				t.Fatalf("%s should replay as a tombstone: %+v", ev.Type, mm)
			}
		}
	}
	if n != 3 {
		t.Fatalf("want msg.new, msg.edited, msg.deleted; got %v", types(r.Events))
	}
	var revs int
	e.pool.QueryRow(context.Background(), `SELECT count(*) FROM revisions WHERE message_id=$1`, m.ID).Scan(&revs)
	if revs != 0 {
		t.Fatal("revisions survived delete")
	}
	var leak bool
	e.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM events WHERE data::text LIKE '%embarrassing%')`).Scan(&leak)
	if leak {
		t.Fatal("old text stored in the events table")
	}
}

type syncResp struct {
	Seq           int64
	Conversations []store.Conversation
	Messages      map[string][]store.Message
}

// 21. A fresh device bootstraps with /v1/sync then /v1/events and matches one that was online.
func TestA21Bootstrap(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	m1 := a.say(c.ID, "one")
	a.say(c.ID, "two")
	var s syncResp
	b2 := e.login("bob", "new-phone")
	b2.must("GET", "/v1/sync", nil, &s)
	if len(s.Conversations) != 1 || len(s.Messages[c.ID]) != 2 || *s.Conversations[0].Unread != 2 {
		t.Fatalf("sync: %+v", s)
	}
	a.must("PATCH", "/v1/messages/"+m1.ID, map[string]any{"body": map[string]string{"text": "uno"}}, nil)
	m3 := a.say(c.ID, "three")
	state := map[string]store.Message{}
	for _, m := range s.Messages[c.ID] {
		state[m.ID] = m
	}
	for _, ev := range b2.poll(s.Seq, 0).Events {
		if strings.HasPrefix(ev.Type, "msg.") {
			m := msgOf(t, ev)
			state[m.ID] = m
		}
	}
	h := b.history(c.ID)
	if len(state) != len(h) {
		t.Fatalf("state has %d messages, history %d", len(state), len(h))
	}
	for _, m := range h {
		got, _ := json.Marshal(state[m.ID])
		want, _ := json.Marshal(m)
		if string(got) != string(want) {
			t.Fatalf("message %s differs:\n got %s\nwant %s", m.ID, got, want)
		}
	}
	if state[m1.ID].Body.Text != "uno" || state[m3.ID].N != 3 {
		t.Fatal("bootstrap missed later changes")
	}
}

// 22. Ephemeral messages can't carry files.
func TestA22EphemeralFiles(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	f := a.upload(pngBytes(t, 2, 2), "image/png")
	_, err := a.call("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "e", "type": "msg.file", "persist": false, "files": []map[string]string{{"id": f.ID}}}, nil)
	if err == nil || err.Code != "bad_request" {
		t.Fatalf("ephemeral with files: %+v", err)
	}
}

// 23. Shared upload ownership, and GC of unreferenced files.
func TestA23SharedUploadAndGC(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	data := pngBytes(t, 4, 4)
	fa := a.upload(data, "image/png")
	fb := b.upload(data, "image/png")
	if fa.ID != fb.ID {
		t.Fatal("same bytes, different ids")
	}
	if res, _ := e.raw("GET", "/v1/media/"+fb.ID, b.token, nil, ""); res.StatusCode != 200 {
		t.Fatalf("bob can't download his own upload: %d", res.StatusCode)
	}
	ctx := context.Background()
	if ids, _ := e.st.CollectGarbage(ctx, 24*time.Hour); len(ids) != 0 {
		t.Fatal("GC removed a fresh upload")
	}
	e.pool.Exec(ctx, `UPDATE files SET created_at = now() - interval '25 hours'`)
	e.pool.Exec(ctx, `UPDATE uploads SET created_at = now() - interval '25 hours'`)
	ids, err := e.st.CollectGarbage(ctx, 24*time.Hour)
	if err != nil || len(ids) != 1 || ids[0] != fa.ID {
		t.Fatalf("GC: %v %v", ids, err)
	}
	e.disk.Remove(ids[0])
	if res, _ := e.raw("GET", "/v1/media/"+fa.ID, a.token, nil, ""); res.StatusCode != 404 {
		t.Fatalf("collected file still served: %d", res.StatusCode)
	}
}

// 24. Signed media URLs work without a token; tampered ones don't.
func TestA24SignedURL(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	f := a.upload(pngBytes(t, 2, 2), "image/png")
	var m store.Message
	a.must("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "f", "type": "msg.file", "files": []map[string]string{{"id": f.ID}}}, &m)
	h := b.history(c.ID)
	u, _ := url.Parse(h[0].Files[0].URL)
	path := u.Path + "?" + u.RawQuery
	if res, _ := e.raw("GET", path, "", nil, ""); res.StatusCode != 200 {
		t.Fatalf("signed URL: %d", res.StatusCode)
	}
	q := u.Query()
	q.Set("exp", fmt.Sprint(time.Now().Add(-time.Hour).Unix()))
	if res, _ := e.raw("GET", u.Path+"?"+q.Encode(), "", nil, ""); res.StatusCode != 403 {
		t.Fatalf("expired URL: %d", res.StatusCode)
	}
	q = u.Query()
	q.Set("sig", strings.Repeat("0", 32))
	if res, _ := e.raw("GET", u.Path+"?"+q.Encode(), "", nil, ""); res.StatusCode != 403 {
		t.Fatalf("tampered URL: %d", res.StatusCode)
	}
}

// 25. Hindi words and partial words are found.
func TestA25HindiAndPartial(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	a.say(c.ID, "आज खाना बना लिया")
	a.say(c.ID, "khana ready hai")
	if r := b.search("खाना"); len(r) != 1 || !strings.Contains(r[0].Body.Text, "खाना") {
		t.Fatalf("hindi: %+v", r)
	}
	if r := b.search("khan"); len(r) != 1 || r[0].Body.Text != "khana ready hai" {
		t.Fatalf("partial: %+v", r)
	}
}

// 26. A family emoji reaction is accepted; a 65-byte key isn't.
func TestA26EmojiKeys(t *testing.T) {
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	c := a.direct(b)
	m := a.say(c.ID, "hi")
	b.must("PUT", "/v1/messages/"+m.ID+"/reactions/"+url.PathEscape("👨‍👩‍👧‍👦"), nil, nil)
	if h := a.history(c.ID); len(h[0].Reactions["👨‍👩‍👧‍👦"]) != 1 {
		t.Fatalf("family emoji: %+v", h[0].Reactions)
	}
	for _, bad := range []string{strings.Repeat("a", 65), "ab", " "} {
		if _, err := b.call("PUT", "/v1/messages/"+m.ID+"/reactions/"+url.PathEscape(bad), nil, nil); err == nil || err.Code != "bad_request" {
			t.Fatalf("key %q: %+v", bad, err)
		}
	}
}

// 27. Domains and federation states.
func TestA27DomainAndFederation(t *testing.T) {
	// No domain: opening a group fails.
	e := newEnv(t)
	a, b := e.user("alice"), e.user("bob")
	g := a.group("Family", b)
	if _, err := a.call("PATCH", "/v1/conversations/"+g.ID, map[string]string{"federation": "on"}, nil); err == nil || err.Code != "federation.no_domain" {
		t.Fatalf("no domain: %+v", err)
	}
	// Changing the domain is free while nothing has been federated.
	ctx := context.Background()
	e.st.Domain = "home.example"
	if err := e.st.Init(ctx, e.cfg.PublicURL); err != nil {
		t.Fatalf("adding a domain: %v", err)
	}
	e.st.Domain = "other.example"
	if err := e.st.Init(ctx, e.cfg.PublicURL); err != nil {
		t.Fatalf("changing an unused domain: %v", err)
	}
	e.st.Domain = "home.example"
	if err := e.st.Init(ctx, e.cfg.PublicURL); err != nil {
		t.Fatal(err)
	}
	// With a domain: only an owner can open it; addresses become qualified.
	if _, err := b.call("PATCH", "/v1/conversations/"+g.ID, map[string]string{"federation": "on"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-owner: %+v", err)
	}
	seq := b.poll(0, 0).Next
	var c store.Conversation
	a.must("PATCH", "/v1/conversations/"+g.ID, map[string]string{"federation": "on"}, &c)
	if c.Federation != "on" || c.Members[0].Addr != "alice@home.example" {
		t.Fatalf("opened: %+v", c)
	}
	if r := b.poll(seq, 0); len(r.Events) != 1 || r.Events[0].Type != "conv.updated" {
		t.Fatalf("events: %v", types(r.Events))
	}
	if m := a.say(g.ID, "hi"); m.From.Addr != "alice@home.example" {
		t.Fatalf("from: %s", m.From.Addr)
	}
	d := a.direct(b)
	if d.Members[0].Addr != "alice" {
		t.Fatalf("local conversations stay bare: %+v", d.Members)
	}
	var me store.User
	a.must("GET", "/v1/me", nil, &me)
	if me.Addr != "alice" {
		t.Fatalf("outside conversations addresses are bare: %s", me.Addr)
	}
	if _, err := a.call("PATCH", "/v1/conversations/"+g.ID, map[string]string{"federation": "off"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("back to off: %+v", err)
	}
	a.must("PATCH", "/v1/conversations/"+g.ID, map[string]string{"federation": "locked"}, &c)
	if c.Federation != "locked" || c.Members[0].Addr != "alice@home.example" {
		t.Fatalf("locked: %+v", c)
	}
	a.must("PATCH", "/v1/conversations/"+g.ID, map[string]string{"federation": "on"}, &c)
	// Now the domain is fixed.
	e.st.Domain = "other.example"
	if err := e.st.Init(ctx, e.cfg.PublicURL); err == nil {
		t.Fatal("domain changed after federation was used")
	}
	e.st.Domain = ""
	if err := e.st.Init(ctx, e.cfg.PublicURL); err == nil {
		t.Fatal("domain removed after federation was used")
	}
}

// 28. Bare and qualified input both work; other domains are rejected.
func TestA28AddressInput(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Domain = "home.example" })
	a, b, c := e.user("alice"), e.user("bob"), e.user("carol")
	g := a.group("G", b)
	a.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": "carol@home.example"}, nil)
	a.must("DELETE", "/v1/conversations/"+g.ID+"/members/carol", nil, nil)
	a.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": "carol"}, nil)
	if _, err := a.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": "dave@elsewhere.example"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("remote address: %+v", err)
	}
	_ = c
}

// 29. History setting: joined hides earlier messages; shared reveals them; events still start at join.
func TestA29History(t *testing.T) {
	e := newEnv(t)
	a, b, d := e.user("alice"), e.user("bob"), e.user("dave")
	g := a.group("G", b)
	for i := 0; i < 5; i++ {
		a.say(g.ID, fmt.Sprintf("early %d", i))
	}
	a.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": "dave"}, nil)
	if h := d.history(g.ID); len(h) != 0 {
		t.Fatalf("joined: dave sees %d earlier messages", len(h))
	}
	if r := d.search("early"); len(r) != 0 {
		t.Fatal("joined: search leaks earlier messages")
	}
	if _, err := b.call("PATCH", "/v1/conversations/"+g.ID, map[string]string{"history": "shared"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-owner: %+v", err)
	}
	seq := d.poll(0, 0).Next
	var c store.Conversation
	a.must("PATCH", "/v1/conversations/"+g.ID, map[string]string{"history": "shared"}, &c)
	if c.History != "shared" {
		t.Fatalf("history: %+v", c)
	}
	if h := d.history(g.ID); len(h) != 5 {
		t.Fatalf("shared: dave sees %d messages", len(h))
	}
	if r := d.search("early"); len(r) != 5 {
		t.Fatalf("shared search: %d", len(r))
	}
	if r := d.poll(seq, 0); len(r.Events) != 1 || r.Events[0].Type != "conv.updated" {
		t.Fatalf("dave's events: %v", types(r.Events))
	}
	for _, ev := range d.poll(0, 0).Events {
		if ev.Type == "msg.new" {
			t.Fatal("dave received events from before he joined")
		}
	}
}

// 30. Web clients live on other origins: CORS preflights, headers and cross-origin WebSockets work.
func TestA30CrossOrigin(t *testing.T) {
	e := newEnv(t)
	a := e.user("alice")
	req, _ := http.NewRequest("OPTIONS", e.srv.URL+"/v1/conversations", nil)
	req.Header.Set("Origin", "https://webmail.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "authorization, content-type")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 || res.Header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(res.Header.Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight: %d %v", res.StatusCode, res.Header)
	}
	req, _ = http.NewRequest("GET", e.srv.URL+"/v1/me", nil)
	req.Header.Set("Origin", "https://webmail.example")
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("simple request: %d %v", res.StatusCode, res.Header)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://webmail.example"}}})
	if err != nil {
		t.Fatalf("cross-origin websocket: %v", err)
	}
	conn.Close(websocket.StatusNormalClosure, "")

	// A restricted list only allows the listed origin.
	e2 := newEnv(t, func(c *config.Config) { c.CORSOrigins = []string{"https://chat-app.example"} })
	for origin, want := range map[string]string{"https://chat-app.example": "https://chat-app.example", "https://evil.example": ""} {
		req, _ = http.NewRequest("GET", e2.srv.URL+"/.well-known/hfcp", nil)
		req.Header.Set("Origin", origin)
		res, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if got := res.Header.Get("Access-Control-Allow-Origin"); got != want {
			t.Fatalf("origin %s: got %q want %q", origin, got, want)
		}
	}
	if _, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e2.srv.URL, "http")+"/v1/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}}); err == nil {
		t.Fatal("websocket from a disallowed origin was accepted")
	}
}

// 31. Encryption is required: behind a proxy, only requests from a trusted
// proxy that received them over HTTPS are served.
func TestA31TransportSecurity(t *testing.T) {
	behind := func(c *config.Config) {
		c.Insecure = false
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	}
	e := newEnv(t, behind)
	get := func(env *env, path string, hdr map[string]string) (int, string) {
		req, _ := http.NewRequest("GET", env.srv.URL+path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var eb struct{ Error struct{ Code string } }
		json.NewDecoder(res.Body).Decode(&eb)
		return res.StatusCode, eb.Error.Code
	}
	cases := []struct {
		hdr  map[string]string
		want int
	}{
		{nil, 403},
		{map[string]string{"X-Forwarded-Proto": "http"}, 403},
		{map[string]string{"X-Forwarded-Proto": "https, http"}, 403},
		{map[string]string{"X-Forwarded-Proto": "https"}, 200},
		{map[string]string{"Forwarded": `for=192.0.2.1;proto=https`}, 200},
	}
	for _, c := range cases {
		st, code := get(e, "/.well-known/hfcp", c.hdr)
		if st != c.want || (st == 403 && code != "transport.insecure") {
			t.Fatalf("%v: got %d %s, want %d", c.hdr, st, code, c.want)
		}
	}
	if st, _ := get(e, "/healthz", nil); st != 200 {
		t.Fatalf("healthz should work for local health checks: %d", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/v1/ws"
	if _, _, err := websocket.Dial(ctx, wsURL, nil); err == nil {
		t.Fatal("plain WebSocket without a proxy header was accepted")
	}
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"X-Forwarded-Proto": {"https"}}})
	if err != nil {
		t.Fatalf("WebSocket via proxy: %v", err)
	}
	conn.Close(websocket.StatusNormalClosure, "")

	// Headers from an address that isn't a trusted proxy are ignored.
	e2 := newEnv(t, behind, func(c *config.Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")} })
	if st, _ := get(e2, "/.well-known/hfcp", map[string]string{"X-Forwarded-Proto": "https"}); st != 403 {
		t.Fatalf("untrusted proxy header honoured: %d", st)
	}
}

// 32. Client conveniences: the sender's own messages echo txn, one message can
// be fetched by id (visibility enforced), member.added carries the new member,
// and discovery says whether registration is open.
func TestA32ClientConveniences(t *testing.T) {
	e := newEnv(t)
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	g := alice.group("Family", bob)
	before := alice.poll(0, 0).Next

	var sent store.Message
	alice.must("POST", "/v1/conversations/"+g.ID+"/messages",
		map[string]any{"txn": "pending-42", "type": "msg.text", "body": map[string]string{"text": "hi"}}, &sent)
	if sent.Txn != "pending-42" {
		t.Fatalf("POST response txn = %q", sent.Txn)
	}
	var got store.Message
	alice.must("GET", "/v1/messages/"+sent.ID, nil, &got)
	if got.Txn != "pending-42" || got.Body.Text != "hi" {
		t.Fatalf("sender's GET: %+v", got)
	}
	got = store.Message{}
	bob.must("GET", "/v1/messages/"+sent.ID, nil, &got)
	if got.Txn != "" {
		t.Fatalf("txn leaked to another member: %q", got.Txn)
	}
	if st, err := carol.call("GET", "/v1/messages/"+sent.ID, nil, nil); st != 404 || err.Code != "not_found" {
		t.Fatalf("non-member fetched a message: %d", st)
	}
	if st, _ := alice.call("GET", "/v1/messages/m_00000000000000000000000000000000", nil, nil); st != 404 {
		t.Fatalf("unknown message: %d", st)
	}
	for _, ev := range alice.poll(before, 0).Events {
		if ev.Type == "msg.new" && !strings.Contains(string(ev.Data), `"txn":"pending-42"`) {
			t.Fatalf("sender's msg.new lacks txn: %s", ev.Data)
		}
	}
	for _, ev := range bob.poll(before, 0).Events {
		if strings.Contains(string(ev.Data), "pending-42") {
			t.Fatalf("txn in another member's event: %s", ev.Data)
		}
	}

	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": "carol"}, nil)
	var found bool
	for _, ev := range bob.poll(before, 0).Events {
		if ev.Type == "member.added" {
			var d struct{ Addr, By, DisplayName, Role string }
			var raw map[string]string
			json.Unmarshal(ev.Data, &raw)
			d.Addr, d.By, d.DisplayName, d.Role = raw["addr"], raw["by"], raw["display_name"], raw["role"]
			if d.Addr != "carol" || d.By != "alice" || d.DisplayName == "" || d.Role != "member" {
				t.Fatalf("member.added: %s", ev.Data)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("no member.added")
	}

	var disc map[string]any
	e.call("GET", "/.well-known/hfcp", "", nil, &disc)
	if disc["registration"] != "open" {
		t.Fatalf("registration = %v", disc["registration"])
	}
	e2 := newEnv(t, func(c *config.Config) { c.AllowRegister = false })
	disc = nil
	e2.call("GET", "/.well-known/hfcp", "", nil, &disc)
	if disc["registration"] != "closed" {
		t.Fatalf("registration = %v", disc["registration"])
	}
}

// 33. Thumbnails (spec §6.6): made on first request, rotated by EXIF, signed
// per variant; none for non-images or images over 50 megapixels.
func TestA33Thumbnails(t *testing.T) {
	e := newEnv(t)
	a, b, carol := e.user("alice"), e.user("bob"), e.user("carol")
	c := a.direct(b)

	// 2000×1000 PNG with a translucent alpha channel.
	alpha := image.NewNRGBA(image.Rect(0, 0, 2000, 1000))
	for i := 0; i < len(alpha.Pix); i += 4 {
		alpha.Pix[i+1], alpha.Pix[i+3] = 180, 100
	}
	var pb bytes.Buffer
	png.Encode(&pb, alpha)
	// 1200×800 JPEG, red left half and blue right half, EXIF orientation 6 (rotate 90° clockwise).
	halves := image.NewRGBA(image.Rect(0, 0, 1200, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 1200; x++ {
			col := color.RGBA{255, 0, 0, 255}
			if x >= 600 {
				col = color.RGBA{0, 0, 255, 255}
			}
			halves.SetRGBA(x, y, col)
		}
	}
	var jb bytes.Buffer
	jpeg.Encode(&jb, halves, &jpeg.Options{Quality: 90})
	jpg := withOrientation(jb.Bytes(), 6)

	fp := a.upload(pb.Bytes(), "image/png")
	fj := a.upload(jpg, "image/jpeg")
	ft := a.upload([]byte("just some text\n"), "text/plain")
	fh := a.upload(hugePNGHeader(10000, 6000), "image/png")
	if *fj.W != 800 || *fj.H != 1200 {
		t.Fatalf("rotated JPEG upload: %dx%d", *fj.W, *fj.H)
	}
	if fh.Mime != "image/png" || *fh.W != 10000 {
		t.Fatalf("huge PNG upload: %+v", fh)
	}
	a.must("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "thumbs", "type": "msg.file",
		"files": []map[string]string{{"id": fp.ID}, {"id": fj.ID}, {"id": ft.ID}, {"id": fh.ID}}}, nil)
	h := b.history(c.ID)
	files := h[len(h)-1].Files
	if len(files) != 4 {
		t.Fatalf("files: %+v", files)
	}
	refP, refJ, refT, refH := files[0], files[1], files[2], files[3]
	if *refJ.W != 800 || *refJ.H != 1200 || *refP.W != 2000 || *refP.H != 1000 {
		t.Fatalf("file sizes: %dx%d %dx%d", *refJ.W, *refJ.H, *refP.W, *refP.H)
	}
	if refP.Thumb == "" || refJ.Thumb == "" || refT.Thumb != "" || refH.Thumb != "" {
		t.Fatalf("thumb presence: %q %q %q %q", refP.Thumb, refJ.Thumb, refT.Thumb, refH.Thumb)
	}
	rel := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u.Path + "?" + u.RawQuery
	}
	if q, _ := url.Parse(refJ.Thumb); q.Query().Get("variant") != "thumb" {
		t.Fatalf("thumb URL: %s", refJ.Thumb)
	}

	// Concurrent first fetches make the thumbnail once.
	before := e.disk.ThumbsMade()
	var wg sync.WaitGroup
	var bad atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := http.Get(refJ.Thumb)
			if err != nil {
				bad.Add(1)
				return
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode != 200 {
				bad.Add(1)
			}
		}()
	}
	wg.Wait()
	if bad.Load() != 0 || e.disk.ThumbsMade()-before != 1 {
		t.Fatalf("concurrent fetches: %d failed, %d made", bad.Load(), e.disk.ThumbsMade()-before)
	}

	// The JPEG thumbnail: no token needed, rotated, about 427×640.
	res, body := e.raw("GET", rel(refJ.Thumb), "", nil, "")
	hd := res.Header
	if res.StatusCode != 200 || hd.Get("Content-Type") != "image/jpeg" || hd.Get("Content-Disposition") != "inline" ||
		hd.Get("Cache-Control") != "private, max-age=86400" || hd.Get("X-Content-Type-Options") != "nosniff" || hd.Get("Content-Security-Policy") == "" {
		t.Fatalf("JPEG thumb: %d %v", res.StatusCode, hd)
	}
	img, err := jpeg.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if bb := img.Bounds(); bb.Dx() < 425 || bb.Dx() > 429 || bb.Dy() != 640 {
		t.Fatalf("JPEG thumb size %v", bb)
	}
	isRed := func(c color.Color) bool { r, g, b, _ := c.RGBA(); return r > 0xC000 && g < 0x4000 && b < 0x4000 }
	isBlue := func(c color.Color) bool { r, g, b, _ := c.RGBA(); return b > 0xC000 && r < 0x4000 && g < 0x4000 }
	if !isRed(img.At(200, 100)) || !isBlue(img.At(200, 540)) {
		t.Fatalf("JPEG thumb not rotated: top %v, bottom %v", img.At(200, 100), img.At(200, 540))
	}
	// The original is served unchanged.
	if res, body := e.raw("GET", rel(refJ.URL), "", nil, ""); res.StatusCode != 200 || !bytes.Equal(body, jpg) {
		t.Fatalf("original: %d", res.StatusCode)
	}

	// The PNG thumbnail keeps its transparency, so it stays a PNG.
	res, body = e.raw("GET", rel(refP.Thumb), "", nil, "")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("PNG thumb: %d %v", res.StatusCode, res.Header)
	}
	img, err = png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if bb := img.Bounds(); bb.Dx() > 640 || bb.Dy() > 640 || bb.Dx() != 640 {
		t.Fatalf("PNG thumb size %v", bb)
	}
	if _, _, _, al := img.At(5, 5).RGBA(); al == 0xFFFF {
		t.Fatal("PNG thumb lost its alpha")
	}
	// The bearer token works too, with the same access rule as the original.
	if res, _ := e.raw("GET", "/v1/media/"+fp.ID+"?variant=thumb", b.token, nil, ""); res.StatusCode != 200 {
		t.Fatalf("bearer thumb: %d", res.StatusCode)
	}
	if st, err := e.call("GET", "/v1/media/"+fp.ID+"?variant=thumb", carol.token, nil, nil); st != 404 || err.Code != "not_found" {
		t.Fatalf("outsider fetched a thumb: %d", st)
	}

	// Swapping the variant breaks the signature, both ways.
	u, _ := url.Parse(refJ.Thumb)
	q := u.Query()
	q.Del("variant")
	if res, _ := e.raw("GET", u.Path+"?"+q.Encode(), "", nil, ""); res.StatusCode != 403 && res.StatusCode != 401 {
		t.Fatalf("thumb signature opened the original: %d", res.StatusCode)
	}
	u, _ = url.Parse(refJ.URL)
	q = u.Query()
	q.Set("variant", "thumb")
	if res, _ := e.raw("GET", u.Path+"?"+q.Encode(), "", nil, ""); res.StatusCode != 403 && res.StatusCode != 401 {
		t.Fatalf("original signature opened the thumb: %d", res.StatusCode)
	}

	// No thumbnail for text, or for an image over 50 megapixels (refused from its header alone).
	made := e.disk.ThumbsMade()
	for _, id := range []string{ft.ID, fh.ID} {
		if st, err := e.call("GET", "/v1/media/"+id+"?variant=thumb", b.token, nil, nil); st != 404 || err.Code != "not_found" {
			t.Fatalf("thumb of %s: %d", id, st)
		}
	}
	if st, _ := e.call("GET", rel(e.st.Signer.ThumbURL(fh.ID, b.user.ID, time.Now())), "", nil, nil); st != 404 {
		t.Fatalf("signed thumb of huge PNG: %d", st)
	}
	if e.disk.ThumbsMade() != made {
		t.Fatal("made a thumbnail for a refused file")
	}
}

// withOrientation inserts an APP1 Exif segment (big-endian TIFF, IFD0 with
// tag 0x0112) right after a JPEG's SOI marker.
func withOrientation(jpg []byte, orient uint16) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	binary.Write(&tiff, binary.BigEndian, []uint16{42})
	binary.Write(&tiff, binary.BigEndian, []uint32{8})
	binary.Write(&tiff, binary.BigEndian, []uint16{1, 0x0112, 3})
	binary.Write(&tiff, binary.BigEndian, []uint32{1})
	binary.Write(&tiff, binary.BigEndian, []uint16{orient, 0})
	binary.Write(&tiff, binary.BigEndian, []uint32{0})
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	seg := []byte{0xFF, 0xD8, 0xFF, 0xE1, byte((len(payload) + 2) >> 8), byte(len(payload) + 2)}
	seg = append(seg, payload...)
	return append(seg, jpg[2:]...)
}

// hugePNGHeader is a valid PNG signature and IHDR claiming w×h, with no pixels.
func hugePNGHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := binary.BigEndian.AppendUint32([]byte("IHDR"), w)
	chunk = binary.BigEndian.AppendUint32(chunk, h)
	chunk = append(chunk, 8, 6, 0, 0, 0) // 8-bit RGBA
	binary.Write(&b, binary.BigEndian, uint32(13))
	b.Write(chunk)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	binary.Write(&b, binary.BigEndian, uint32(0))
	b.WriteString("IEND")
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE([]byte("IEND")))
	return b.Bytes()
}
