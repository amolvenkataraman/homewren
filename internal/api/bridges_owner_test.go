// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Bridges profile, one owner per bridge (spec §10, owner's decision
// 2026-12-15): starting a chat with net/… (bridge.open), lookup, bridged
// people shared across owners, %2F in paths, and the migration from the
// address-range model.

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/store"
	"homewren/migrations"
)

// serveOpens runs the fake bridge's open-chat loop until the test ends:
// each bridge.open goes to answer, whose body (nil: no answer) is posted
// to /bridge/opens/{id}. It uses no t.Fatal (another goroutine).
func (b *fakeBridge) serveOpens(answer func(store.OpenRequest) map[string]any) {
	var r eventsResp
	b.must("GET", "/v1/events?after=0&timeout=0", "", nil, &r)
	after := r.Next
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			req, _ := http.NewRequest("GET", fmt.Sprintf("%s/v1/events?after=%d&timeout=1", b.e.srv.URL, after), nil)
			req.Header.Set("Authorization", "Bearer "+b.token)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			var page eventsResp
			json.NewDecoder(res.Body).Decode(&page)
			res.Body.Close()
			if page.Next > after {
				after = page.Next
			}
			for _, ev := range page.Events {
				if ev.Type != "bridge.open" {
					continue
				}
				var d store.OpenRequest
				if json.Unmarshal(ev.Data, &d) != nil {
					continue
				}
				if body := answer(d); body != nil {
					b.post("/v1/bridge/opens/"+d.ID, body)
				}
			}
		}
	}()
	b.e.t.Cleanup(func() { close(stop); <-done })
}

// post is a bridge call without t.Fatal, for goroutines; it returns the status.
func (b *fakeBridge) post(path string, body any) int {
	bs, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", b.e.srv.URL+path, strings.NewReader(string(bs)))
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	res.Body.Close()
	return res.StatusCode
}

// discordOpener answers like a Discord bridge: digits are people (a
// direct portal), "nobody" is bridge.not_found, "private" not_allowed,
// "down" unreachable, "silent" never answers; anything else bad_request.
func discordOpener(b *fakeBridge) func(store.OpenRequest) map[string]any {
	fail := func(code, msg string) map[string]any {
		return map[string]any{"error": map[string]string{"code": code, "message": msg}}
	}
	return func(d store.OpenRequest) map[string]any {
		switch d.Target {
		case "nobody":
			return fail("bridge.not_found", "No one on Discord has that ID")
		case "private":
			return fail("bridge.not_allowed", "They don't accept direct messages")
		case "down":
			return fail("bridge.unreachable", "Discord isn't answering")
		case "silent":
			return nil
		}
		if strings.Trim(d.Target, "0123456789") != "" {
			return fail("bad_request", "A Discord ID is a number")
		}
		addr := "discord/" + d.Target
		bs, _ := json.Marshal(map[string]any{"display_name": "User " + d.Target, "remote_id": d.Target})
		req, _ := http.NewRequest("PUT", b.e.srv.URL+"/v1/bridge/users/"+url.PathEscape(addr), strings.NewReader(string(bs)))
		req.Header.Set("Authorization", "Bearer "+b.token)
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
		body := map[string]any{"type": "direct", "remote_id": "dm-" + d.Target, "members": []string{addr}, "open": d.ID}
		if strings.HasPrefix(d.Target, "7") {
			delete(body, "open") // a bridge that doesn't say it answers the owner
		}
		bs, _ = json.Marshal(body)
		req, _ = http.NewRequest("POST", b.e.srv.URL+"/v1/bridge/conversations", strings.NewReader(string(bs)))
		req.Header.Set("Authorization", "Bearer "+b.token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil
		}
		defer res.Body.Close()
		var out struct {
			ID    string
			Error struct{ Code, Message string }
		}
		json.NewDecoder(res.Body).Decode(&out)
		if res.StatusCode >= 400 {
			return fail(out.Error.Code, out.Error.Message)
		}
		return map[string]any{"conv": out.ID}
	}
}

// B20. Starting a chat with net/… (§10.5): the bridge opens the portal, or
// its error reaches the person; no bridge, a pending or silent one, and a
// bad answer each get their code.
func TestB20OpenChat(t *testing.T) {
	e := newEnv(t)
	e.api.SetBridgeOpenTimeout(700 * time.Millisecond)
	alice := e.user("alice")
	bob := e.user("bob")
	b := discordBridge(e, alice)
	b.serveOpens(discordOpener(b))

	var c store.Conversation
	if st := alice.must("POST", "/v1/conversations", map[string]any{"target": "discord/80351110224678912"}, &c); st != 200 {
		t.Fatalf("open: %d", st)
	}
	if c.Type != "direct" || c.Tier != "external" || len(c.Bridges) != 1 || c.Bridges[0].Net != "discord" {
		t.Fatalf("opened %+v", c)
	}
	var dave bool
	for _, m := range c.Members {
		dave = dave || (m.Addr == "discord/80351110224678912" && m.Kind == "bridged")
	}
	if !dave {
		t.Fatalf("members %+v", c.Members)
	}
	// Again: the same portal, by target or as a direct chat.
	var again store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"target": "Discord/80351110224678912"}, &again)
	if again.ID != c.ID {
		t.Fatalf("again %s vs %s", again.ID, c.ID)
	}
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"discord/80351110224678912"}}, &again)
	if again.ID != c.ID {
		t.Fatalf("direct %s vs %s", again.ID, c.ID)
	}
	// A direct chat with someone not yet opened goes through the bridge too.
	var d2 store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"discord/42"}}, &d2)
	if d2.ID == "" || d2.ID == c.ID {
		t.Fatalf("direct open %+v", d2)
	}

	for _, tc := range []struct{ target, code string }{
		{"discord/nobody", "bridge.not_found"},
		{"discord/private", "bridge.not_allowed"},
		{"discord/down", "bridge.unreachable"},
		{"discord/hello there", "bad_request"},
		{"discord/silent", "bridge.offline"},
		{"slack/alice", "bridge.none"},
		{"discord/", "bad_request"},
		{"/bob", "bad_request"},
		{"discord/" + strings.Repeat("9", 201), "bad_request"},
	} {
		_, err := alice.call("POST", "/v1/conversations", map[string]any{"target": tc.target}, nil)
		errCode(t, err, tc.code)
	}
	_, err := alice.call("POST", "/v1/conversations", map[string]any{"target": "discord/nobody"}, nil)
	if err == nil || err.Status != 404 || !strings.Contains(err.Msg, "No one on Discord") {
		t.Fatalf("the bridge's message: %+v", err)
	}
	_, err = alice.call("POST", "/v1/conversations", map[string]any{"target": "discord/down"}, nil)
	if err == nil || err.Status != 502 {
		t.Fatalf("unreachable: %+v", err)
	}
	_, err = alice.call("POST", "/v1/conversations", map[string]any{"target": "discord/silent"}, nil)
	if err == nil || err.Status != 503 {
		t.Fatalf("timeout: %+v", err)
	}
	_, err = alice.call("POST", "/v1/conversations", map[string]any{"target": "discord/1", "type": "group"}, nil)
	errCode(t, err, "bad_request")
	// bob has no Discord bridge; alice's isn't his.
	_, err = bob.call("POST", "/v1/conversations", map[string]any{"target": "discord/80351110224678912"}, nil)
	errCode(t, err, "bridge.none")
	if err.Status != 404 {
		t.Fatalf("bridge.none status %d", err.Status)
	}
	// The owner asked: their rules for who may reach them don't stop it,
	// when the bridge names the request it answers (open); a portal the
	// bridge makes on its own still follows them (§6.10, §10.5).
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"discord": map[string]any{"strangers": "refuse"}}}, nil)
	var asked store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"target": "discord/555"}, &asked)
	if asked.ID == "" || asked.Request != "" {
		t.Fatalf("the owner's own open under refuse: %+v", asked)
	}
	_, err = alice.call("POST", "/v1/conversations", map[string]any{"target": "discord/777"}, nil)
	errCode(t, err, "reach.denied")
	// open must name a waiting request of this bridge, and not with invited_by.
	_, err = b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "direct", "remote_id": "dm-x", "members": []string{"discord/555"},
		"open": "o_0190a0a0a0a07000800000000000000a"}, nil)
	errCode(t, err, "bad_request")
	// Bridges don't open chats.
	_, err = b.call("POST", "/v1/conversations", "", map[string]any{"target": "discord/1"}, nil)
	errCode(t, err, "forbidden")
}

// B20b. The answer endpoint: only for a waiting request of this bridge,
// with a portal of its own or a listed error code.
func TestB20OpenAnswers(t *testing.T) {
	e := newEnv(t)
	e.api.SetBridgeOpenTimeout(3 * time.Second)
	alice := e.user("alice")
	bob := e.user("bob")
	b := discordBridge(e, alice)
	bb := e.registerBridge(alice, map[string]any{"owner": "bob", "net": "discord", "name": "Discord", "federated": false})
	b.putUser("discord/5", "Five", "5")
	bb.putUser("discord/5", "Five", "5")
	bobsPortal := bb.portal("direct", "", "", "dm-5", "discord/5")
	household := alice.group("Home", bob)

	_, err := b.call("POST", "/v1/bridge/opens/o_0190a0a0a0a07000800000000000000a", "", map[string]any{"conv": household.ID}, nil)
	errCode(t, err, "not_found")
	_, err = b.call("POST", "/v1/bridge/opens/nonsense", "", map[string]any{"conv": household.ID}, nil)
	errCode(t, err, "not_found")
	_, err = bob.call("POST", "/v1/bridge/opens/o_0190a0a0a0a07000800000000000000a", map[string]any{"conv": household.ID}, nil)
	errCode(t, err, "forbidden")

	// While alice waits: wrong answers are refused, and the right one ends it.
	type result struct {
		c   store.Conversation
		err *apiErr
	}
	res := make(chan result, 1)
	var r0 eventsResp
	b.must("GET", "/v1/events?after=0&timeout=0", "", nil, &r0)
	go func() {
		var c store.Conversation
		bs, _ := json.Marshal(map[string]any{"target": "discord/5"})
		req, _ := http.NewRequest("POST", e.srv.URL+"/v1/conversations", strings.NewReader(string(bs)))
		req.Header.Set("Authorization", "Bearer "+alice.token)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			res <- result{err: &apiErr{Code: err.Error()}}
			return
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			res <- result{err: &apiErr{Status: r.StatusCode}}
			return
		}
		json.NewDecoder(r.Body).Decode(&c)
		res <- result{c: c}
	}()
	var open store.OpenRequest
	for deadline := time.Now().Add(3 * time.Second); open.ID == "" && time.Now().Before(deadline); {
		var r eventsResp
		b.must("GET", fmt.Sprintf("/v1/events?after=%d&timeout=1", r0.Next), "", nil, &r)
		for _, ev := range r.Events {
			if ev.Type == "bridge.open" {
				json.Unmarshal(ev.Data, &open)
			}
		}
	}
	if open.Target != "5" || open.Addr != "discord/5" || open.By != "alice" || !open.ExpiresAt.After(time.Now()) {
		t.Fatalf("bridge.open %+v", open)
	}
	// Another bridge can't answer it; a household chat or another owner's
	// portal isn't an answer; nor is an unlisted code.
	_, err = bb.call("POST", "/v1/bridge/opens/"+open.ID, "", map[string]any{"conv": bobsPortal.ID}, nil)
	errCode(t, err, "not_found")
	_, err = b.call("POST", "/v1/bridge/opens/"+open.ID, "", map[string]any{"conv": household.ID}, nil)
	errCode(t, err, "bad_request")
	_, err = b.call("POST", "/v1/bridge/opens/"+open.ID, "", map[string]any{"conv": bobsPortal.ID}, nil)
	errCode(t, err, "bad_request")
	_, err = b.call("POST", "/v1/bridge/opens/"+open.ID, "", map[string]any{"error": map[string]string{"code": "forbidden", "message": "x"}}, nil)
	errCode(t, err, "bad_request")
	_, err = b.call("POST", "/v1/bridge/opens/"+open.ID, "", map[string]any{}, nil)
	errCode(t, err, "bad_request")
	p := b.portal("direct", "", "", "dm-5", "discord/5")
	if st := b.must("POST", "/v1/bridge/opens/"+open.ID, "", map[string]any{"conv": p.ID}, nil); st != 204 {
		t.Fatalf("answer %d", st)
	}
	got := <-res
	if got.err != nil || got.c.ID != p.ID {
		t.Fatalf("alice got %+v", got)
	}
	// Answered once: a second answer finds nothing.
	_, err = b.call("POST", "/v1/bridge/opens/"+open.ID, "", map[string]any{"conv": p.ID}, nil)
	errCode(t, err, "not_found")
	// bob's bridge never heard of alice's request.
	var rb eventsResp
	bb.must("GET", "/v1/events?after=0&timeout=0", "", nil, &rb)
	if hasType(rb.Events, "bridge.open") {
		t.Fatal("bob's bridge saw alice's bridge.open")
	}
}

// B21. Lookup of net/… names the person's bridge and the lock a new
// portal starts with; it never asks the bridge (§10.5).
func TestB21LookupBridged(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bob := e.user("bob")
	b := discordBridge(e, alice)
	mx := e.registerBridge(alice, map[string]any{"net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"matrix.org"}})
	type opt struct {
		Network, Addr, Trust, Level, Why, Code string
		Available, Preferred                   bool
		Bridge                                 *struct{ ID, Name, Net, User, Level string }
	}
	look := func(c *client, param, q string) []opt {
		t.Helper()
		var r struct {
			Addr    string
			Options []opt
		}
		c.must("GET", "/v1/lookup?"+param+"="+url.QueryEscape(q), nil, &r)
		return r.Options
	}
	o := look(alice, "q", "discord/80351110224678912")
	if len(o) != 1 || o[0].Network != "discord" || o[0].Addr != "discord/80351110224678912" || o[0].Trust != "bridge" || !o[0].Available || !o[0].Preferred ||
		o[0].Level != "compromised" || o[0].Bridge == nil || o[0].Bridge.ID != b.bridge.ID || o[0].Bridge.Name != "Discord" || o[0].Bridge.User != "*discord/alice" {
		t.Fatalf("discord lookup %+v", o)
	}
	// A federated network fails closed before the bridge reports the room;
	// a leading @ and case don't matter.
	o = look(alice, "addr", "matrix/@Bob:matrix.org")
	if len(o) != 1 || o[0].Addr != "matrix/bob:matrix.org" || o[0].Bridge == nil || o[0].Bridge.ID != mx.bridge.ID || o[0].Level != "compromised" {
		t.Fatalf("matrix lookup %+v", o)
	}
	// No bridge for the network.
	o = look(bob, "q", "discord/1")
	if len(o) != 1 || o[0].Available || o[0].Code != "bridge.none" || o[0].Bridge != nil {
		t.Fatalf("bob's lookup %+v", o)
	}
	o = look(alice, "q", "whatsapp/+15550100")
	if len(o) != 1 || o[0].Code != "bridge.none" || o[0].Network != "whatsapp" {
		t.Fatalf("no whatsapp bridge %+v", o)
	}
	// Paused: offline.
	alice.must("PATCH", "/v1/me/bridges/"+b.bridge.ID, map[string]any{"disabled": true}, nil)
	if o = look(alice, "q", "discord/1"); o[0].Code != "bridge.offline" || o[0].Available {
		t.Fatalf("paused %+v", o)
	}
	// Below open reach: reach.denied.
	alice.must("PATCH", "/v1/admin/users/alice", map[string]any{"reach": "verified"}, nil)
	if o = look(alice, "q", "matrix/bob:matrix.org"); o[0].Code != "reach.denied" || o[0].Available {
		t.Fatalf("reach %+v", o)
	}
	// Plain usernames and remote addresses still work as before.
	if o = look(alice, "q", "bob"); len(o) != 1 || o[0].Network != "hfcp" {
		t.Fatalf("local %+v", o)
	}
}

// B22. Bridged people are shared per network: two owners' bridges use the
// same discord/… user, but neither acts or sees in the other's portals (§10.3).
func TestB22SharedIdentity(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bob := e.user("bob")
	a := e.registerBridge(alice, map[string]any{"owner": "alice", "net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"home.example"}})
	b := e.registerBridge(alice, map[string]any{"owner": "bob", "net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"home.example"}})
	if a.bridge.User != "*matrix/alice" || b.bridge.User != "*matrix/bob" {
		t.Fatalf("users %s %s", a.bridge.User, b.bridge.User)
	}
	ua := a.putUser("matrix/@dave:remote.example", "Dave", "@dave:remote.example")
	ub := b.putUser("matrix/dave:remote.example", "Dave R.", "@dave:remote.example")
	if ua.ID != ub.ID || ub.Addr != "matrix/dave:remote.example" {
		t.Fatalf("not shared: %+v %+v", ua, ub)
	}
	pa := a.portal("direct", "", "", "!a:remote.example", "matrix/dave:remote.example")
	pb := b.portal("direct", "", "", "!b:remote.example", "matrix/dave:remote.example")
	a.sendAs("matrix/dave:remote.example", pa.ID, "$1", "hi Alice")
	// Bridge B can't post as Dave into alice's portal, nor see it.
	_, err := b.call("POST", "/v1/conversations/"+pa.ID+"/messages", "matrix/dave:remote.example", map[string]any{"txn": "x", "type": "msg.text",
		"body": map[string]string{"text": "spoofed"}, "origin": map[string]string{"net": "matrix", "remote_id": "$x"}}, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("GET", "/v1/conversations/"+pa.ID+"/messages", "", nil, nil)
	errCode(t, err, "not_found")
	_, err = b.call("POST", "/v1/conversations/"+pa.ID+"/messages", "bob", map[string]any{"txn": "y", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("POST", "/v1/conversations/"+pa.ID+"/messages", "alice", map[string]any{"txn": "z", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil)
	errCode(t, err, "bridge.act_as")
	// Nor the other way round.
	_, err = a.call("POST", "/v1/conversations/"+pb.ID+"/messages", "matrix/dave:remote.example", map[string]any{"txn": "w", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil)
	errCode(t, err, "bridge.act_as")
	// Each sees only its own portal.
	for _, tc := range []struct {
		br   *fakeBridge
		want string
	}{{a, pa.ID}, {b, pb.ID}} {
		var list []store.Conversation
		tc.br.must("GET", "/v1/conversations", "", nil, &list)
		if len(list) != 1 || list[0].ID != tc.want {
			t.Fatalf("%s sees %+v", tc.br.bridge.User, list)
		}
	}
	// A bridge has one address for a remote_id.
	_, err = b.call("PUT", "/v1/bridge/users/"+url.PathEscape("matrix/dave2:remote.example"), "", map[string]any{"display_name": "X", "remote_id": "@dave:remote.example"}, nil)
	errCode(t, err, "conflict.username")
	// A Discord bridge can't name Matrix people.
	d := discordBridge(e, alice)
	_, err = d.call("PUT", "/v1/bridge/users/"+url.PathEscape("matrix/eve:x.example"), "", map[string]any{"display_name": "Eve"}, nil)
	errCode(t, err, "bad_request")
	_ = bob
}

// Two owners' bridges share the people of a network, and neither can point
// the other's contact at someone else, or learn whom the other knows (§10.3).
func TestBridgesKeepTheirOwnContacts(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	e.user("bob")
	mk := func(owner string) *fakeBridge {
		return e.registerBridge(alice, map[string]any{"owner": owner, "net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"home.example"}})
	}
	a, b := mk("alice"), mk("bob")
	byRemote := func(br *fakeBridge, rid string) string {
		var u store.User
		if st, err := br.call("GET", "/v1/bridge/users?remote_id="+url.QueryEscape(rid), "", nil, &u); err != nil && st != 404 {
			t.Fatalf("lookup: %d %+v", st, err)
		}
		return u.Addr
	}
	const doctor, id = "matrix/doctor:remote.example", "@doctor:remote.example"
	a.putUser(doctor, "Doctor", id)
	pa := a.portal("direct", "", "", "!a:remote.example", doctor)

	// Bob's bridge doesn't know the doctor yet, however it asks.
	missing := "matrix/nobody:remote.example"
	for _, addr := range []string{doctor, missing} {
		esc := url.PathEscape(addr)
		_, err := b.call("GET", "/v1/bridge/users/"+esc, "", nil, nil)
		errCode(t, err, "not_found")
		_, err = b.call("PUT", "/v1/bridge/users/"+esc+"/presence", "", map[string]any{"state": "online"}, nil)
		errCode(t, err, "not_found")
		_, err = b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "direct", "remote_id": "!x", "members": []string{addr}}, nil)
		errCode(t, err, "bridge.act_as")
	}
	if got := byRemote(b, id); got != "" {
		t.Fatalf("bob's bridge finds %s", got)
	}

	// Bob's bridge uses the doctor's ID for another address, and the
	// doctor's address with another ID: alice's bridge keeps its contact.
	b.putUser("matrix/other:remote.example", "Other", id)
	b.putUser(doctor, "Doctor", "@someone-else:remote.example")
	if got := byRemote(a, id); got != doctor {
		t.Fatalf("alice's bridge finds %s for the doctor", got)
	}
	a.putUser(doctor, "Doctor", id)
	a.sendAs(doctor, pa.ID, "$1", "see you Monday")

	// An honest second bridge: the same person, new to it, then known.
	const dave, daveID = "matrix/dave:remote.example", "@dave:remote.example"
	in := map[string]any{"display_name": "Dave", "remote_id": daveID}
	for _, br := range []*fakeBridge{a, b} {
		for _, want := range []int{201, 200} {
			if st := br.must("PUT", "/v1/bridge/users/"+url.PathEscape(dave), "", in, nil); st != want {
				t.Fatalf("PUT: %d, want %d", st, want)
			}
		}
		if got := byRemote(br, daveID); got != dave {
			t.Fatalf("finds %q", got)
		}
	}
	b.portal("direct", "", "", "!b:remote.example", dave)
}

// B24. "/" in an address travels as %2F in a path segment (§3.2).
func TestB24EscapedPaths(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := e.registerBridge(alice, map[string]any{"net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"home.example"}})
	b.must("PATCH", "/v1/bridge", "", map[string]any{"relays_household": true}, nil)
	var u store.User
	b.must("PUT", "/v1/bridge/users/matrix%2Fbob%3Aexample.org", "", map[string]any{"display_name": "Bob"}, &u)
	if u.Addr != "matrix/bob:example.org" {
		t.Fatalf("PUT %+v", u)
	}
	b.must("GET", "/v1/bridge/users/matrix%2Fbob:example.org", "", nil, &u)
	if u.DisplayName != "Bob" {
		t.Fatalf("GET %+v", u)
	}
	b.putUser("matrix/carol:example.org", "Carol", "")
	p := b.portal("group", "Room", "", "!r:example.org", "matrix/bob:example.org", "matrix/carol:example.org")
	// The bridge removes a member by escaped address (acting as the owner).
	if st := b.must("DELETE", "/v1/conversations/"+p.ID+"/members/matrix%2Fcarol%3Aexample.org", "alice", nil, nil); st != 200 && st != 204 {
		t.Fatalf("remove %d", st)
	}
	var c store.Conversation
	alice.must("GET", "/v1/conversations/"+p.ID, nil, &c)
	for _, m := range c.Members {
		if m.Addr == "matrix/carol:example.org" {
			t.Fatal("carol still a member")
		}
	}
	// alice removes one too, from her own app.
	if st := alice.must("DELETE", "/v1/conversations/"+p.ID+"/members/"+url.PathEscape("matrix/bob:example.org"), nil, nil); st != 200 && st != 204 {
		t.Fatalf("alice remove %d", st)
	}
	// An unescaped "/" is another path: no such route.
	res, _ := e.raw("GET", "/v1/bridge/users/matrix/bob:example.org", b.token, nil, "")
	if res.StatusCode != 404 && res.StatusCode != 405 {
		t.Fatalf("unescaped slash: %d", res.StatusCode)
	}
}

// B25. Migration 0015 (§10.9): a bridge with one granting person gets them
// as owner; one with none or several is paused with a note; addresses
// move to net/… and *net/…; remote_id duplicates are kept apart.
func TestB25MigrationToOwners(t *testing.T) {
	ctx := context.Background()
	name := fmt.Sprintf("homewren_test_mig_%d_%d", os.Getpid(), dbSeq.Add(1))
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	pool, err := pgxpool.New(ctx, dbURL(name))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	before := fstest.MapFS{}
	all, _ := fs.Glob(migrations.FS, "*.sql")
	for _, f := range all {
		if f < "0015" {
			b, _ := fs.ReadFile(migrations.FS, f)
			before[f] = &fstest.MapFile{Data: b}
		}
	}
	if err := store.Migrate(ctx, pool, before); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, u := range []string{"alice", "bob", "charlie"} {
		exec(`INSERT INTO users (id, localpart, display_name, password_hash) VALUES ($1, $2, $3, 'x')`, "u_"+u, u, u)
	}
	bridge := func(id, net, prefix string, grants ...string) {
		exec(`INSERT INTO users (id, localpart, display_name, password_hash, kind) VALUES ($1, $2, $3, '!bridge', 'bot')`, "u_"+id, prefix+"bridge", net)
		exec(`INSERT INTO devices (id, user_id, name, token_hash) VALUES ($1, $2, 'bridge', $3)`, "d_"+id, "u_"+id, []byte(id))
		exec(`INSERT INTO bridges (id, net, prefix, name, federated, user_id, device_id) VALUES ($1, $2, $3, $4, false, $5, $6)`, id, net, prefix, net, "u_"+id, "d_"+id)
		exec(`UPDATE users SET bridge_id=$1 WHERE id=$2`, id, "u_"+id)
		for _, g := range grants {
			exec(`INSERT INTO bridge_grants (user_id, bridge_id) VALUES ($1, $2)`, "u_"+g, id)
		}
	}
	bridge("b_mx", "matrix", "mx.", "alice")
	bridge("b_dc", "discord", "dc.", "alice", "bob")
	bridge("b_sg", "signal", "sg.")
	bridge("b_mx2", "matrix", "mz.", "alice") // alice's second Matrix bridge
	bridged := func(id, bridgeID, lp, remoteID string) {
		exec(`INSERT INTO users (id, localpart, display_name, password_hash, kind, bridge_id, remote_id) VALUES ($1, $2, $3, '!bridged', 'bridged', $4, $5)`,
			id, lp, lp, bridgeID, remoteID)
	}
	bridged("u_dave", "b_mx", "mx.dave__remote.example", "@dave:remote.example")
	bridged("u_dave2", "b_mx2", "mz.dave__remote.example", "@Dave:remote.example")
	bridged("u_sam", "b_dc", "dc.1001", "1001")
	bridged("u_odd", "b_sg", "sg.x", "")

	if err := store.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	type row struct {
		owner    *string
		disabled bool
		note     *string
		user     string
	}
	get := func(id string) row {
		t.Helper()
		var r row
		if err := pool.QueryRow(ctx, `SELECT b.owner_id, b.disabled_at IS NOT NULL, b.note, u.localpart FROM bridges b JOIN users u ON u.id = b.user_id WHERE b.id=$1`, id).
			Scan(&r.owner, &r.disabled, &r.note, &r.user); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := get("b_mx"); r.owner == nil || *r.owner != "u_alice" || r.disabled || r.user != "*matrix/alice" {
		t.Fatalf("one grant: %+v", r)
	}
	for _, id := range []string{"b_dc", "b_sg", "b_mx2"} {
		if r := get(id); r.owner != nil || !r.disabled || r.note == nil || r.user != "*"+map[string]string{"b_dc": "discord", "b_sg": "signal", "b_mx2": "matrix"}[id]+"/!"+id {
			t.Fatalf("%s: %+v", id, r)
		}
	}
	addr := func(id string) (string, *string) {
		var lp string
		var rid *string
		pool.QueryRow(ctx, `SELECT localpart, (SELECT remote_id FROM bridge_people WHERE user_id=users.id AND bridge_id=users.bridge_id) FROM users WHERE id=$1`, id).Scan(&lp, &rid)
		return lp, rid
	}
	if lp, rid := addr("u_dave"); lp != "matrix/dave:remote.example" || rid == nil || *rid != "@dave:remote.example" {
		t.Fatalf("dave %s %v", lp, rid)
	}
	if lp, rid := addr("u_dave2"); lp != "matrix/dave:remote.example~2" || rid != nil {
		t.Fatalf("dave's duplicate %s %v", lp, rid)
	}
	if lp, _ := addr("u_sam"); lp != "discord/1001" {
		t.Fatalf("sam %s", lp)
	}
	if lp, _ := addr("u_odd"); lp != "signal/x" {
		t.Fatalf("no remote_id %s", lp)
	}
	var grants bool
	pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name='bridge_grants')`).Scan(&grants)
	if grants {
		t.Fatal("bridge_grants kept")
	}
	// The server starts on it: the owned bridge works, an admin can give
	// another one an owner.
	st := store.New(pool, "", 50)
	if err := st.Init(ctx, "http://localhost"); err != nil {
		t.Fatal(err)
	}
	if b := st.BridgeByID("b_mx"); b == nil || !b.Usable() || b.Owner == nil || *b.Owner != "alice" {
		t.Fatalf("loaded %+v", b)
	}
	f, d := false, "bob"
	if b, _, err := st.UpdateBridge(ctx, "b_dc", store.BridgeUpdate{Owner: &d, Disabled: &f}, true); err != nil || b.User != "*discord/bob" || !b.Usable() {
		t.Fatalf("naming an owner: %+v %v", b, err)
	}
}
