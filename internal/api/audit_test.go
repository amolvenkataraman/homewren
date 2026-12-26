// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"homewren/internal/store"
)

// Found in the December 2026 review.

// A phone that loses its signal while its message is being stored: the
// message goes in, and the others hear of it.
func TestWriteFinishesWithoutItsClient(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	ws := bob.ws(bob.poll(0, 0).Next)

	gone, hangUp := context.WithCancel(context.Background())
	hangUp()
	r := httptest.NewRequest("POST", "/v1/conversations/"+c.ID+"/messages", strings.NewReader(`{"txn":"x","type":"msg.text","body":{"text":"still here"}}`)).WithContext(gone)
	r.Header.Set("Authorization", "Bearer "+alice.token)
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("send: %d %s", w.Code, w.Body)
	}
	if f := ws.next(3 * time.Second); f.Op != "events" || len(f.Events) == 0 || f.Events[0].Type != "msg.new" {
		t.Fatalf("bob heard %+v", f)
	}
}

func TestMessageSizeLimits(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	c := alice.direct(bob)
	big := strings.Repeat("a", 100_000)
	span := func(m map[string]any) map[string]any { return map[string]any{"text": "hi", "spans": []any{m}} }
	for name, in := range map[string]map[string]any{
		"fallback": {"type": "org.example.poll", "fallback": big},
		"href":     {"type": "msg.text", "body": span(map[string]any{"t": "link", "s": 0, "e": 2, "href": "https://a.example/" + big})},
		"addr":     {"type": "msg.text", "body": span(map[string]any{"t": "mention", "s": 0, "e": 2, "addr": big})},
		"NUL":      {"type": "msg.text", "body": map[string]any{"text": "a\x00b"}},
	} {
		in["txn"] = name
		if _, err := alice.call("POST", "/v1/conversations/"+c.ID+"/messages", in, nil); err == nil || err.Status != 400 {
			t.Errorf("%s: %+v, want 400", name, err)
		}
	}
	if _, err := alice.call("GET", "/v1/search?q=%00", nil, nil); err == nil || err.Status != 400 {
		t.Errorf("search for NUL: %+v, want 400", err)
	}
}

// Disabling someone stops the bots and bridges they own, and enabling them
// starts these again.
func TestDisabledOwnersAgentsStop(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(bob, map[string]any{"username": "chores", "display_name": "Chores", "reads": "all"})
	br := e.registerBridge(alice, map[string]any{"net": "discord", "name": "Discord", "owner": "bob", "federated": false, "reaches": []string{}})
	conv := bob.group("Home", alice)
	bob.must("POST", "/v1/conversations/"+conv.ID+"/members", map[string]any{"addr": "chores"}, nil)
	var hook struct{ URL string }
	bob.must("POST", "/v1/bots/chores/webhooks", map[string]any{"conv": conv.ID, "name": "h"}, &hook)
	post := func() int {
		st, _ := e.call("POST", hook.URL[strings.Index(hook.URL, "/v1/"):], "", map[string]any{"text": "hi"}, nil)
		return st
	}
	if st := post(); st != 204 {
		t.Fatalf("webhook before: %d", st)
	}
	ws := bot.ws(0)

	alice.must("PATCH", "/v1/admin/users/bob", map[string]any{"disabled": true}, nil)
	if _, err := bot.call("GET", "/v1/conversations", nil, nil); err == nil || err.Status != 401 {
		t.Errorf("the bot still works: %+v", err)
	}
	if st := post(); st != 404 {
		t.Errorf("webhook: %d, want 404", st)
	}
	if _, err := br.call("GET", "/v1/bridge/conversations?remote_id=x", "", nil, nil); err == nil || err.Code != "bridge.offline" {
		t.Errorf("the bridge still works: %+v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		if _, _, err := ws.c.Read(ctx); err != nil {
			break
		}
	}
	if ctx.Err() != nil {
		t.Error("the bot's socket stayed open")
	}

	alice.must("PATCH", "/v1/admin/users/bob", map[string]any{"disabled": false}, nil)
	bot.must("GET", "/v1/conversations", nil, nil)
	if st := post(); st != 204 {
		t.Errorf("webhook after: %d", st)
	}
}

// Only people are admins, so removing the last one is refused whatever else
// there is.
func TestOnlyPeopleAreAdmins(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	e.makeBot(alice, map[string]any{"username": "chores", "display_name": "Chores"})
	for _, body := range []map[string]any{{"admin": true}, {"disabled": true}, {"password": "long enough"}} {
		if _, err := alice.call("PATCH", "/v1/admin/users/chores", body, nil); err == nil || err.Status != 400 {
			t.Errorf("%v on a bot: %+v, want 400", body, err)
		}
	}
	e.pool.Exec(context.Background(), `UPDATE users SET admin=true WHERE localpart='chores'`)
	if _, err := alice.call("PATCH", "/v1/admin/users/alice", map[string]any{"admin": false}, nil); err == nil || err.Status != 403 {
		t.Errorf("removing the last admin: %+v, want 403", err)
	}
}

// When a group's last owner leaves, the longest-standing person takes over.
func TestGroupAlwaysHasAnOwner(t *testing.T) {
	e := newEnv(t)
	alice, bob, charlie, dave := e.user("alice"), e.user("bob"), e.user("charlie"), e.user("dave")
	e.makeBot(alice, map[string]any{"username": "chores", "display_name": "Chores", "public": true})
	g := alice.group("Home")
	for _, m := range []string{"chores", "charlie", "bob", "dave"} {
		alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": m}, nil)
	}
	at := dave.poll(0, 0).Next
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/alice", nil, nil)
	updated := false
	for _, ev := range dave.poll(at, 0).Events {
		updated = updated || ev.Type == "conv.updated"
	}
	if !updated {
		t.Error("nobody was told of the new owner")
	}
	var c store.Conversation
	bob.must("GET", "/v1/conversations/"+g.ID, nil, &c)
	for _, m := range c.Members {
		if want := map[bool]string{true: "owner", false: "member"}[m.Addr == "charlie"]; m.Role != want {
			t.Errorf("%s is %s, want %s", m.Addr, m.Role, want)
		}
	}
	charlie.must("DELETE", "/v1/conversations/"+g.ID+"/members/dave", nil, nil)
}

// Nobody is left alone in a direct call: it ends when one of the two hangs
// up, also when the one who answered was never connected.
func TestDirectCallEndsWhenOneLeaves(t *testing.T) {
	e, med, _ := callEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	d := alice.direct(bob)
	for _, connected := range []bool{false, true} {
		k := alice.startCall(d.ID, "audio").Call
		med.set(k.ID, alice)
		before := alice.seq()
		bob.joinCall(k.ID)
		if connected {
			med.set(k.ID, alice, bob)
			alice.waitCall(d.ID, func(c store.Call) bool { return len(c.Participants) == 2 })
		}
		bob.must("POST", "/v1/calls/"+k.ID+"/leave", nil, nil)
		if ended, _ := alice.waitEvent(before, "call.ended", k.ID); *ended.EndReason != "hangup" {
			t.Fatalf("connected %v: %+v", connected, ended)
		}
	}
}
