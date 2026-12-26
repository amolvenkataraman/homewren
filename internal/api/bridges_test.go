// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Bridges profile (spec §10): acceptance tests B1… (docs/02-PROTOTYPE-TODAY.md).
// The fake bridge is just an HTTP client holding a bridge token, as a real
// bridge process would be. Every bridge has one owner (owner's decision
// 2026-12-15): alice, unless a test says otherwise.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"homewren/internal/config"
	"homewren/internal/store"
)

type fakeBridge struct {
	e      *env
	token  string
	bridge store.Bridge
}

// callH is e.call with extra headers; it also returns the response headers.
func (e *env) callH(method, path, token string, hdr map[string]string, in, out any) (int, http.Header, *apiErr) {
	e.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 {
		var eb struct {
			Error struct {
				Code, Message string
				RetryAfter    int `json:"retry_after"`
			} `json:"error"`
		}
		json.Unmarshal(b, &eb)
		return res.StatusCode, res.Header, &apiErr{res.StatusCode, eb.Error.Code, fmt.Sprintf("%s (retry_after %d)", eb.Error.Message, eb.Error.RetryAfter)}
	}
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s %s: decode %q: %v", method, path, b, err)
		}
	}
	return res.StatusCode, res.Header, nil
}

// registerBridge creates a bridge with POST /admin/bridges (approved), for
// body's owner, alice when it names none.
func (e *env) registerBridge(admin *client, body map[string]any) *fakeBridge {
	e.t.Helper()
	if body["owner"] == nil {
		body["owner"] = "alice"
	}
	var out struct {
		Bridge store.Bridge `json:"bridge"`
		Token  string       `json:"token"`
	}
	if st := admin.must("POST", "/v1/admin/bridges", body, &out); st != 201 {
		e.t.Fatalf("register bridge: %d", st)
	}
	return &fakeBridge{e: e, token: out.Token, bridge: out.Bridge}
}

// myBridge is a person's own POST /me/bridges.
func (e *env) myBridge(owner *client, body map[string]any) *fakeBridge {
	e.t.Helper()
	var out struct {
		Bridge store.Bridge `json:"bridge"`
		Token  string       `json:"token"`
	}
	if st := owner.must("POST", "/v1/me/bridges", body, &out); st != 201 {
		e.t.Fatalf("create bridge: %d", st)
	}
	return &fakeBridge{e: e, token: out.Token, bridge: out.Bridge}
}

// call acts as the bridge itself, or as addr with HFCP-Act-As.
func (b *fakeBridge) call(method, path, actAs string, in, out any) (int, *apiErr) {
	b.e.t.Helper()
	h := map[string]string{}
	if actAs != "" {
		h["HFCP-Act-As"] = actAs
	}
	st, _, err := b.e.callH(method, path, b.token, h, in, out)
	return st, err
}

func (b *fakeBridge) must(method, path, actAs string, in, out any) int {
	b.e.t.Helper()
	st, err := b.call(method, path, actAs, in, out)
	if err != nil {
		b.e.t.Fatalf("bridge %s %s as %q: %d %s: %s", method, path, actAs, err.Status, err.Code, err.Msg)
	}
	return st
}

func (b *fakeBridge) putUser(username, name, remoteID string) store.User {
	b.e.t.Helper()
	var u store.User
	b.must("PUT", "/v1/bridge/users/"+url.PathEscape(username), "", map[string]any{"display_name": name, "remote_id": remoteID, "remote": "@" + strings.ToLower(name)}, &u)
	return u
}

// portal makes a portal for the bridge's owner (owner, if given, must be
// them: the field is optional).
func (b *fakeBridge) portal(typ, title, owner, remoteID string, members ...string) store.Conversation {
	b.e.t.Helper()
	var c store.Conversation
	body := map[string]any{"type": typ, "remote_id": remoteID, "members": members}
	if owner != "" {
		body["owner"] = owner
	}
	if title != "" {
		body["title"] = title
	}
	b.must("POST", "/v1/bridge/conversations", "", body, &c)
	return c
}

func (b *fakeBridge) sendAs(addr, convID, remoteID, text string) store.Message {
	b.e.t.Helper()
	var m store.Message
	b.must("POST", "/v1/conversations/"+convID+"/messages", addr, map[string]any{
		"txn": b.bridge.Net + ":" + remoteID, "type": "msg.text", "body": map[string]string{"text": text},
		"origin": map[string]string{"net": b.bridge.Net, "remote_id": remoteID}, "sent": "2026-12-14T10:00:00Z"}, &m)
	return m
}

func (b *fakeBridge) poll(after int64) eventsResp {
	b.e.t.Helper()
	var r eventsResp
	b.must("GET", fmt.Sprintf("/v1/events?after=%d", after), "", nil, &r)
	return r
}

func discordBridge(e *env, admin *client) *fakeBridge {
	e.t.Helper()
	return e.registerBridge(admin, map[string]any{"owner": "alice", "net": "discord", "name": "Discord", "federated": false,
		"reaches": []string{"discord.com", "gateway.discord.gg", "cdn.discordapp.com"}})
}

func hasType(evs []store.Event, typ string) bool {
	for _, e := range evs {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func errCode(t *testing.T, err *apiErr, want string) {
	t.Helper()
	if err == nil || err.Code != want {
		t.Fatalf("want %s, got %+v", want, err)
	}
}

// B1. Setting up: one bridge per owner and network, its own user
// *<net>/<owner>, tokens, pausing, and no discovery listing (§10.1).
func TestB1BridgeRegistration(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice") // the first account: an admin
	bob := e.user("bob")
	charlie := e.user("charlie")

	b := discordBridge(e, alice)
	if !strings.HasPrefix(b.token, "hfcp_bridge_") {
		t.Fatalf("token %q", b.token)
	}
	br := b.bridge
	if br.Net != "discord" || br.Owner == nil || *br.Owner != "alice" || br.User != "*discord/alice" || br.Federated || len(br.Reaches) != 3 ||
		!br.AllowRefused || br.NeedsApproval {
		t.Fatalf("bridge %+v", br)
	}
	if r := br.Reaches[0]; r.Action == nil || *r.Action != "refuse" || r.Category == nil || *r.Category != "platforms" {
		t.Fatalf("discord.com should be a refused platform: %+v", r)
	}
	// One per owner and network; only admins use /admin/bridges, which
	// names an owner; prefixes are gone; federated is required.
	_, err := alice.call("POST", "/v1/admin/bridges", map[string]any{"owner": "alice", "net": "discord", "name": "X", "federated": false}, nil)
	errCode(t, err, "conflict.username")
	_, err = bob.call("POST", "/v1/admin/bridges", map[string]any{"owner": "bob", "net": "x", "name": "X", "federated": false}, nil)
	errCode(t, err, "forbidden")
	_, err = alice.call("POST", "/v1/admin/bridges", map[string]any{"net": "x", "name": "X", "federated": false}, nil)
	errCode(t, err, "bad_request")
	_, err = alice.call("POST", "/v1/admin/bridges", map[string]any{"owner": "alice", "net": "x", "prefix": "x.", "name": "X", "federated": false}, nil)
	errCode(t, err, "bad_request")
	_, err = alice.call("POST", "/v1/admin/bridges", map[string]any{"owner": "alice", "net": "x", "name": "X"}, nil)
	errCode(t, err, "bad_request")
	_, err = alice.call("POST", "/v1/admin/bridges", map[string]any{"owner": "nobody", "net": "x", "name": "X", "federated": false}, nil)
	errCode(t, err, "bad_request")
	// An admin sets one up for a named person.
	cb := e.registerBridge(alice, map[string]any{"owner": "charlie", "net": "discord", "name": "Discord", "federated": false, "reaches": []string{"discord.com"}})
	if cb.bridge.User != "*discord/charlie" || cb.bridge.NeedsApproval {
		t.Fatalf("charlie's bridge %+v", cb.bridge)
	}
	// "/" and "*" are never in usernames: those are bridged addresses.
	for _, name := range []string{"discord/mallory", "*discord/bob", "*eve", "a/b"} {
		_, err = e.call("POST", "/v1/auth/register", "", map[string]string{"username": name, "password": "password-x"}, nil)
		errCode(t, err, "bad_request")
		_, err = alice.call("POST", "/v1/admin/users", map[string]any{"username": name, "password": "password-x"}, nil)
		errCode(t, err, "bad_request")
		_, err = bob.call("POST", "/v1/bots", map[string]any{"username": name, "display_name": "X"}, nil)
		if err == nil || err.Status != 400 {
			t.Fatalf("bot named %q: %+v", name, err)
		}
	}

	// The bridge's own user is a bot driven by the token, its owner's.
	var me store.User
	b.must("GET", "/v1/me", "", nil, &me)
	if me.Addr != "*discord/alice" || me.Kind != "bot" || me.Bot == nil || me.Bot.Owner != "alice" {
		t.Fatalf("bridge user %+v", me)
	}
	var self struct {
		store.Bridge
		Device string
	}
	b.must("GET", "/v1/bridge", "", nil, &self)
	if self.ID != br.ID || self.Device == "" || self.Owner == nil || *self.Owner != "alice" {
		t.Fatalf("GET /bridge %+v", self)
	}
	// People can't use /bridge endpoints; others don't see it.
	_, err = bob.call("GET", "/v1/bridge", nil, nil)
	errCode(t, err, "forbidden")
	_, err = bob.call("GET", "/v1/lookup?addr="+url.QueryEscape("*discord/alice"), nil, nil)
	errCode(t, err, "not_found")
	_, err = bob.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"*discord/alice"}}, nil)
	errCode(t, err, "not_found")
	var dir []store.User
	bob.must("GET", "/v1/users?q=", nil, &dir)
	for _, u := range dir {
		if strings.HasPrefix(u.Addr, "*") {
			t.Fatalf("bob's directory lists %s", u.Addr)
		}
	}

	// Discovery names the profile only: bridges are private to their owners.
	var d map[string]any
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	if _, ok := d["bridges"]; ok || !strings.Contains(fmt.Sprint(d["profiles"]), "bridges") {
		t.Fatalf("discovery %+v", d)
	}
	var list []store.Bridge
	alice.must("GET", "/v1/admin/bridges", nil, &list)
	if len(list) != 2 {
		t.Fatalf("admin list %+v", list)
	}
	alice.must("GET", "/v1/me/bridges", nil, &list)
	if len(list) != 1 || list[0].ID != br.ID {
		t.Fatalf("alice's bridges %+v", list)
	}
	charlie.must("GET", "/v1/me/bridges", nil, &list)
	if len(list) != 1 || list[0].ID != cb.bridge.ID {
		t.Fatalf("charlie's bridges %+v", list)
	}
	// Someone else's bridge isn't there for you.
	_, err = bob.call("PATCH", "/v1/me/bridges/"+br.ID, map[string]any{"disabled": true}, nil)
	errCode(t, err, "not_found")

	// A new token from the owner: the old one stops working.
	var out struct{ Token string }
	alice.must("POST", "/v1/me/bridges/"+br.ID+"/token", nil, &out)
	if _, err := b.call("GET", "/v1/me", "", nil, nil); err == nil || err.Status != 401 {
		t.Fatalf("old token still works: %+v", err)
	}
	b.token = out.Token
	b.must("GET", "/v1/me", "", nil, nil)

	// The owner pauses it: the token stops; resuming restores it.
	alice.must("PATCH", "/v1/me/bridges/"+br.ID, map[string]any{"disabled": true}, nil)
	if _, err := b.call("GET", "/v1/me", "", nil, nil); err == nil || err.Status != 401 {
		t.Fatalf("paused bridge still works: %+v", err)
	}
	alice.must("PATCH", "/v1/me/bridges/"+br.ID, map[string]any{"disabled": false}, nil)
	b.must("GET", "/v1/me", "", nil, nil)
	// Deleting frees the network for a new one.
	if st := charlie.must("DELETE", "/v1/me/bridges/"+cb.bridge.ID, nil, nil); st != 204 {
		t.Fatalf("delete %d", st)
	}
	if again := e.registerBridge(alice, map[string]any{"owner": "charlie", "net": "discord", "name": "Discord 2", "federated": false}); again.bridge.User != "*discord/charlie" {
		t.Fatalf("a new bridge after delete %+v", again.bridge)
	}
}

// B23. A bridge reaching a refused host needs an admin's approval: a
// person's own waits (bridge.pending), an admin approves with
// allow_refused, and new hosts need it again (§10.1).
func TestB23AdminApproval(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice") // admin
	bob := e.user("bob")
	body := map[string]any{"net": "discord", "name": "Discord", "federated": false, "reaches": []string{"discord.com"}}
	b := e.myBridge(bob, body)
	if !b.bridge.NeedsApproval || b.bridge.AllowRefused || b.bridge.User != "*discord/bob" {
		t.Fatalf("bob's bridge %+v", b.bridge)
	}
	_, err := b.call("GET", "/v1/bridge", "", nil, nil)
	errCode(t, err, "bridge.pending")
	var lk struct{ Options []map[string]any }
	bob.must("GET", "/v1/lookup?q="+url.QueryEscape("discord/123456"), nil, &lk)
	if len(lk.Options) != 1 || lk.Options[0]["code"] != "bridge.pending" || lk.Options[0]["available"] == true {
		t.Fatalf("lookup while pending %+v", lk)
	}
	_, err = bob.call("POST", "/v1/conversations", map[string]any{"target": "discord/123456"}, nil)
	errCode(t, err, "bridge.pending")
	// Only an admin approves.
	_, err = bob.call("PATCH", "/v1/me/bridges/"+b.bridge.ID, map[string]any{"allow_refused": true}, nil)
	errCode(t, err, "forbidden")
	_, err = bob.call("POST", "/v1/me/bridges", map[string]any{"net": "slack", "name": "Slack", "federated": false, "allow_refused": true}, nil)
	errCode(t, err, "forbidden")
	var ok store.Bridge
	alice.must("PATCH", "/v1/admin/bridges/"+b.bridge.ID, map[string]any{"allow_refused": true}, &ok)
	if ok.NeedsApproval || !ok.AllowRefused {
		t.Fatalf("approved %+v", ok)
	}
	b.must("GET", "/v1/bridge", "", nil, nil)
	// The owner changes what it reaches: approval again.
	bob.must("PATCH", "/v1/me/bridges/"+b.bridge.ID, map[string]any{"reaches": []string{"discord.com", "cdn.discordapp.com"}}, &ok)
	if !ok.NeedsApproval {
		t.Fatalf("new hosts need approval %+v", ok)
	}
	_, err = b.call("GET", "/v1/bridge", "", nil, nil)
	errCode(t, err, "bridge.pending")
	// Hosts that aren't refused need nothing.
	if h := e.myBridge(bob, map[string]any{"net": "irc", "name": "IRC", "federated": true, "reaches": []string{"irc.libera.chat"}}); h.bridge.NeedsApproval {
		t.Fatalf("irc %+v", h.bridge)
	}
	// An admin's own: confirmed at creation with allow_refused, or pending
	// like anyone's until they approve it.
	if a := e.myBridge(alice, map[string]any{"net": "discord", "name": "Discord", "federated": false, "reaches": []string{"discord.com"}, "allow_refused": true}); a.bridge.NeedsApproval {
		t.Fatalf("admin's confirmed bridge %+v", a.bridge)
	}
	a2 := e.myBridge(alice, map[string]any{"net": "whatsapp", "name": "WhatsApp", "federated": false, "reaches": []string{"whatsapp.net"}})
	if !a2.bridge.NeedsApproval {
		t.Fatalf("admin's unconfirmed bridge %+v", a2.bridge)
	}
}

// B2. Bridged people: <net>/<id>, shared per network, unlisted, no sign-in (§10.3).
func TestB2BridgedUsers(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)

	var u store.User
	if st := b.must("PUT", "/v1/bridge/users/discord%2F1001", "", map[string]any{"display_name": "Sam (Discord)", "remote_id": "1001", "remote": "sam"}, &u); st != 201 {
		t.Fatalf("create: %d", st)
	}
	if u.Addr != "discord/1001" || u.Kind != "bridged" || u.Bridged == nil || u.Bridged.Net != "discord" || u.Bridged.Remote != "sam" {
		t.Fatalf("bridged user %+v", u)
	}
	if st := b.must("PUT", "/v1/bridge/users/discord%2F1001", "", map[string]any{"display_name": "Sammy (Discord)", "remote_id": "1001", "remote": "sam"}, &u); st != 200 || u.DisplayName != "Sammy (Discord)" {
		t.Fatalf("update: %d %+v", st, u)
	}
	b.putUser("discord/1002", "Kit", "1002")
	var found store.User
	b.must("GET", "/v1/bridge/users?remote_id=1002", "", nil, &found)
	if found.Addr != "discord/1002" {
		t.Fatalf("by remote id: %+v", found)
	}
	b.must("GET", "/v1/bridge/users/"+url.PathEscape("discord/1002"), "", nil, &found)
	if found.Addr != "discord/1002" || found.DisplayName != "Kit" {
		t.Fatalf("by address: %+v", found)
	}
	// No listing: one person at a time.
	_, err := b.call("GET", "/v1/bridge/users", "", nil, nil)
	errCode(t, err, "bad_request")
	_, err = b.call("GET", "/v1/bridge/users?remote_id=nope", "", nil, nil)
	errCode(t, err, "not_found")
	// remote_id is unique per network; addresses must be <net>/<id>.
	_, err = b.call("PUT", "/v1/bridge/users/discord%2F1003", "", map[string]any{"display_name": "X", "remote_id": "1001"}, nil)
	errCode(t, err, "conflict.username")
	for _, name := range []string{"alice", "matrix%2Fx", "%2Adiscord%2Falice", "discord%2Fa%20b", "discord%2F", "discord%2Fa%40b"} {
		_, err = b.call("PUT", "/v1/bridge/users/"+name, "", map[string]any{"display_name": "X", "remote_id": "z" + name}, nil)
		errCode(t, err, "bad_request")
	}
	// Case and a leading @ don't make a new person; remote_id defaults to
	// the id as sent.
	var kit store.User
	b.must("PUT", "/v1/bridge/users/"+url.PathEscape("discord/@KitCat"), "", map[string]any{"display_name": "Kit Cat"}, &kit)
	if kit.Addr != "discord/kitcat" {
		t.Fatalf("canonical address %+v", kit)
	}
	b.must("GET", "/v1/bridge/users?remote_id=KitCat", "", nil, &found)
	if found.Addr != "discord/kitcat" {
		t.Fatalf("remote_id as sent: %+v", found)
	}
	// Not in the directory, no sign-in.
	var users []store.User
	alice.must("GET", "/v1/users?q=", nil, &users)
	for _, x := range users {
		if x.Kind == "bridged" {
			t.Fatalf("directory lists bridged user %+v", x)
		}
	}
	_, err = e.call("POST", "/v1/auth/login", "", map[string]string{"username": "discord/1001", "password": "!bridged"}, nil)
	errCode(t, err, "auth.invalid")
}

// Two owners' bridges meeting the same new person at once (both in one
// Discord server) both get the shared record, not a 500 from the race.
func TestB2BridgedUserRace(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	e.user("bob")
	bridges := []*fakeBridge{discordBridge(e, alice), e.registerBridge(alice, map[string]any{"owner": "bob", "net": "discord", "name": "Bob's Discord",
		"federated": false, "reaches": []string{"discord.com"}})}
	for round := range 20 {
		addr := fmt.Sprintf("discord/%d", 5000+round)
		var wg sync.WaitGroup
		errs := make(chan *apiErr, 8)
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := bridges[i%2].call("PUT", "/v1/bridge/users/"+url.PathEscape(addr), "", map[string]any{"display_name": "Judy", "remote_id": addr[len("discord/"):]}, nil)
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("%s: %+v", addr, *err)
			}
		}
	}
}

// B3. HFCP-Act-As: the owner and the network's people, only in the
// bridge's portals with its owner in them (§10.2).
func TestB3ActAs(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bob := e.user("bob")
	charlie := e.user("charlie")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")

	// Not outside a portal, not even GET /me.
	_, err := b.call("GET", "/v1/me", "discord/1001", nil, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("GET", "/v1/me", "alice", nil, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("GET", "/v1/me", "nobody", nil, nil)
	errCode(t, err, "bridge.act_as")
	// Only bridges act as others.
	_, _, err = e.callH("GET", "/v1/me", bob.token, map[string]string{"HFCP-Act-As": "alice"}, nil, nil)
	errCode(t, err, "bridge.act_as")
	// Endpoints a bridge never uses, and no people directory or lookup.
	for _, ep := range [][2]string{{"GET", "/v1/me/devices"}, {"POST", "/v1/me/password"}, {"GET", "/v1/admin/users"}, {"GET", "/v1/users"},
		{"GET", "/v1/me/bridges"}, {"POST", "/v1/me/bridges"}, {"GET", "/v1/lookup?addr=bob"}} {
		_, err := b.call(ep[0], ep[1], "discord/1001", map[string]string{}, nil)
		errCode(t, err, "forbidden")
		_, err = b.call(ep[0], ep[1], "", map[string]string{}, nil)
		errCode(t, err, "forbidden")
	}

	// Acting as alice is limited to the bridge's portals she belongs to.
	g := alice.group("Family", bob)
	_, err = b.call("POST", "/v1/conversations/"+g.ID+"/messages", "alice", map[string]any{"txn": "x1", "type": "msg.text", "body": map[string]string{"text": "hi"}}, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("POST", "/v1/conversations/"+g.ID+"/messages", "discord/1001", map[string]any{"txn": "x1", "type": "msg.text", "body": map[string]string{"text": "hi"}}, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("GET", "/v1/conversations", "alice", nil, nil)
	errCode(t, err, "bridge.act_as")
	p := b.portal("group", "Discord #general", "", "chan-1", "discord/1001")
	var m store.Message
	b.must("POST", "/v1/conversations/"+p.ID+"/messages", "alice", map[string]any{"txn": "dc:alice-own", "type": "msg.text", "body": map[string]string{"text": "from alice's phone"}}, &m)
	if m.From.Addr != "alice" {
		t.Fatalf("sent as %+v", m.From)
	}
	// Never as another household member, even in its portal.
	_, err = b.call("POST", "/v1/conversations/"+p.ID+"/messages", "bob", map[string]any{"txn": "x3", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil)
	errCode(t, err, "bridge.act_as")
	// As its owner, only the portal actions.
	_, err = b.call("PATCH", "/v1/me", "alice", map[string]any{"display_name": "Mallory"}, nil)
	errCode(t, err, "bridge.act_as")
	// The bridge can't pull in other people.
	_, err = b.call("POST", "/v1/conversations/"+p.ID+"/members", "alice", map[string]string{"addr": "bob"}, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "remote_id": "chan-2", "members": []string{"bob"}}, nil)
	errCode(t, err, "bridge.act_as")
	// A portal's owner is the bridge's owner.
	_, err = b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "owner": "charlie", "remote_id": "chan-3", "members": []string{"discord/1001"}}, nil)
	errCode(t, err, "bridge.act_as")
	_ = charlie

	// Once alice leaves the portal, the bridge can't act there or see it.
	b.must("DELETE", "/v1/conversations/"+p.ID+"/members/"+url.PathEscape("discord/1001"), "alice", nil, nil)
	alice.must("DELETE", "/v1/conversations/"+p.ID+"/members/alice", nil, nil)
	_, err = b.call("POST", "/v1/conversations/"+p.ID+"/messages", "discord/1001", map[string]any{"txn": "dc:x2", "type": "msg.text", "body": map[string]string{"text": "no"}}, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("GET", "/v1/conversations/"+p.ID, "", nil, nil)
	errCode(t, err, "not_found")
}

// B19. Owner scoping: a bridge's token sees its owner's portals and
// nothing else of the household (§10.2).
func TestB19OwnerScoping(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bob := e.user("bob")
	charlie := e.user("charlie")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "", "chan-1", "discord/1001")
	r0 := b.poll(0)

	dm := bob.direct(alice)
	bobs := bob.group("Bob's notes")
	fam := charlie.group("Charlie and Bob", bob)
	for _, c := range []string{dm.ID, bobs.ID, fam.ID} {
		bob.say(c, "household only")
	}
	alice.say(p.ID, "to discord")

	r := b.poll(r0.Next)
	for _, ev := range r.Events {
		if ev.Conv != nil && *ev.Conv != p.ID {
			t.Fatalf("the bridge saw %s in %s", ev.Type, *ev.Conv)
		}
	}
	if !hasType(r.Events, "msg.new") {
		t.Fatalf("no portal message: %v", types(r.Events))
	}
	var sync struct{ Conversations []store.Conversation }
	b.must("GET", "/v1/sync", "", nil, &sync)
	var list []store.Conversation
	b.must("GET", "/v1/conversations", "", nil, &list)
	if len(sync.Conversations) != 1 || len(list) != 1 || list[0].ID != p.ID {
		t.Fatalf("sync %d, list %+v", len(sync.Conversations), list)
	}
	for _, c := range []string{dm.ID, bobs.ID, fam.ID} {
		_, err := b.call("GET", "/v1/conversations/"+c, "", nil, nil)
		errCode(t, err, "not_found")
		_, err = b.call("GET", "/v1/conversations/"+c+"/messages", "", nil, nil)
		errCode(t, err, "not_found")
	}
	var sr struct{ Messages []store.Message }
	b.must("GET", "/v1/search?q=household", "", nil, &sr)
	if len(sr.Messages) != 0 {
		t.Fatalf("search leaked %+v", sr.Messages)
	}
}

// B4. Portals: tier external, the bridge in the lock (red for Discord), features narrowed.
func TestB4Portals(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bob := e.user("bob")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam (Discord)", "1001")
	b.putUser("discord/1002", "Kit (Discord)", "1002")

	// Portals are its owner's: no one else's, and no other household members.
	_, err := b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "owner": "bob", "remote_id": "chan-1", "members": []string{"discord/1001"}}, nil)
	errCode(t, err, "bridge.act_as")
	_, err = b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "remote_id": "chan-1", "members": []string{"discord/1001", "bob"}}, nil)
	errCode(t, err, "bridge.act_as")

	// The bridge declares what it carries: Discord has no read markers.
	b.must("PATCH", "/v1/bridge", "", map[string]any{"features": []string{"edit", "delete", "reactions", "replies", "files"}}, nil)

	var c store.Conversation
	if st := b.must("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "title": "#general", "remote_id": "chan-1",
		"members": []string{"discord/1001"}}, &c); st != 201 {
		t.Fatalf("create portal: %d", st)
	}
	var again store.Conversation
	if st := b.must("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "owner": "alice", "remote_id": "chan-1", "members": []string{}}, &again); st != 200 || again.ID != c.ID {
		t.Fatalf("again: %d %s", st, again.ID)
	}
	var byRemote store.Conversation
	b.must("GET", "/v1/bridge/conversations?remote_id=chan-1", "", nil, &byRemote)
	if byRemote.ID != c.ID {
		t.Fatal("lookup by remote_id")
	}

	// alice sees it as an external, red conversation that names Discord.
	var got store.Conversation
	alice.must("GET", "/v1/conversations/"+c.ID, nil, &got)
	if got.Tier != "external" || got.Security.Level != "compromised" || len(got.Bridges) != 1 || got.Bridges[0].Net != "discord" {
		t.Fatalf("portal: tier %s lock %+v bridges %+v", got.Tier, got.Security, got.Bridges)
	}
	party := got.Security.Parties[0]
	if party.Kind != "bridge" || party.Name != "Discord" || party.Level != "compromised" || !strings.Contains(party.Why, "discord.com") {
		t.Fatalf("party %+v", party)
	}
	feats := strings.Join(got.Features, ",")
	if strings.Contains(feats, "read") || !strings.Contains(feats, "edit") || !strings.Contains(feats, "search") || strings.Contains(feats, "ephemeral") {
		t.Fatalf("features %s", feats)
	}
	var owner, sam bool
	for _, m := range got.Members {
		if m.Addr == "alice" && m.Role == "owner" {
			owner = true
		}
		if m.Addr == "discord/1001" && m.Kind == "bridged" && m.Bridged != nil && m.Bridged.Net == "discord" {
			sam = true
		}
	}
	if !owner || !sam {
		t.Fatalf("members %+v", got.Members)
	}

	// A direct portal pairs the owner with one bridged user.
	_, err = b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "direct", "owner": "alice", "remote_id": "dm-x", "members": []string{"discord/1001", "discord/1002"}}, nil)
	errCode(t, err, "bad_request")
	d := b.portal("direct", "", "alice", "dm-1002", "discord/1002")
	if d.Type != "direct" || d.Tier != "external" {
		t.Fatalf("direct portal %+v", d)
	}
	// alice opening a direct chat with discord/1002 finds the same one.
	var dd store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"discord/1002"}}, &dd)
	if dd.ID != d.ID {
		t.Fatalf("direct: %s vs %s", dd.ID, d.ID)
	}
	// A local conversation is untouched.
	l := alice.group("Home", bob)
	if l.Tier != "hfcp" || l.Security.Level != "local" || len(l.Bridges) != 0 {
		t.Fatalf("local conv %+v", l)
	}
}

// B5. Messages from the remote network: origin, txn, edits, reactions, deletes, read.
func TestB5RemoteMessages(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")

	m := b.sendAs("discord/1001", p.ID, "m1", "hello from discord")
	var origin store.Origin
	json.Unmarshal(m.Origin, &origin)
	if m.From.Addr != "discord/1001" || origin.Net != "discord" || origin.RemoteID != "m1" || origin.Imported || m.TS.Sent == nil {
		t.Fatalf("message %+v origin %+v", m, origin)
	}
	if m.Txn != "discord:m1" {
		t.Fatalf("the bridge sees its txn: %q", m.Txn)
	}
	// A remote user who joins later may reply to what the bridge relayed before.
	b.putUser("discord/1002", "Kim", "1002")
	b.must("POST", "/v1/conversations/"+p.ID+"/members", "discord/1001", map[string]string{"addr": "discord/1002"}, nil)
	var re store.Message
	b.must("POST", "/v1/conversations/"+p.ID+"/messages", "discord/1002", map[string]any{"txn": "discord:m0", "type": "msg.text",
		"body": map[string]string{"text": "late reply"}, "reply_to": m.ID, "origin": map[string]string{"net": "discord", "remote_id": "m0"}}, &re)
	if re.ReplyTo == nil || *re.ReplyTo != m.ID {
		t.Fatalf("late reply %+v", re)
	}
	// A retry is the same message; the remote id can't be reused.
	var again store.Message
	if st := b.must("POST", "/v1/conversations/"+p.ID+"/messages", "discord/1001", map[string]any{"txn": "discord:m1", "type": "msg.text",
		"body": map[string]string{"text": "hello from discord"}, "origin": map[string]string{"net": "discord", "remote_id": "m1"}, "sent": "2026-12-14T10:00:00Z"}, &again); st != 200 || again.ID != m.ID {
		t.Fatalf("retry: %d %s", st, again.ID)
	}
	_, err := b.call("POST", "/v1/conversations/"+p.ID+"/messages", "discord/1001", map[string]any{"txn": "other", "type": "msg.text",
		"body": map[string]string{"text": "dup"}, "origin": map[string]string{"net": "discord", "remote_id": "m1"}}, nil)
	errCode(t, err, "conflict.txn")
	_, err = b.call("POST", "/v1/conversations/"+p.ID+"/messages", "discord/1001", map[string]any{"txn": "w1", "type": "msg.text",
		"body": map[string]string{"text": "x"}, "origin": map[string]string{"net": "whatsapp", "remote_id": "w1"}}, nil)
	errCode(t, err, "bad_request")
	_, err = alice.call("POST", "/v1/conversations/"+p.ID+"/messages", map[string]any{"txn": "a1", "type": "msg.text",
		"body": map[string]string{"text": "x"}, "origin": map[string]string{"net": "discord", "remote_id": "fake"}}, nil)
	errCode(t, err, "bad_request")

	var byRemote store.Message
	b.must("GET", "/v1/bridge/messages?conv="+p.ID+"&remote_id=m1", "", nil, &byRemote)
	if byRemote.ID != m.ID {
		t.Fatal("lookup by remote id")
	}
	// alice sees it with origin, and the bridge's device.
	hist := alice.history(p.ID)
	if len(hist) != 2 || hist[0].Txn != "" || len(hist[0].Origin) == 0 {
		t.Fatalf("alice's view %+v", hist)
	}
	// Edits, reactions, read and deletes as the bridged user.
	b.must("PATCH", "/v1/messages/"+m.ID, "discord/1001", map[string]any{"body": map[string]string{"text": "hello (edited)"}}, nil)
	b.must("PUT", "/v1/messages/"+m.ID+"/reactions/"+url.PathEscape("👍"), "discord/1001", nil, nil)
	am := alice.say(p.ID, "hi Sam")
	b.must("POST", "/v1/conversations/"+p.ID+"/read", "discord/1001", map[string]int64{"n": am.N}, nil)
	b.must("PUT", "/v1/messages/"+am.ID+"/reactions/"+url.PathEscape("❤️"), "discord/1001", nil, nil)
	var cur store.Message
	alice.must("GET", "/v1/messages/"+m.ID, nil, &cur)
	if !cur.Edited || cur.Body.Text != "hello (edited)" || len(cur.Reactions["👍"]) != 1 {
		t.Fatalf("after edit and react: %+v", cur)
	}
	// It can't edit alice's message as Sam.
	_, err = b.call("PATCH", "/v1/messages/"+am.ID, "discord/1001", map[string]any{"body": map[string]string{"text": "nope"}}, nil)
	errCode(t, err, "forbidden")
	b.must("DELETE", "/v1/messages/"+m.ID, "discord/1001", nil, nil)
	var gone store.Message
	alice.must("GET", "/v1/messages/"+m.ID, nil, &gone)
	if !gone.Deleted || gone.Body != nil || gone.Reactions != nil {
		t.Fatalf("deleted %+v", gone)
	}
	var conv store.Conversation
	alice.must("GET", "/v1/conversations/"+p.ID, nil, &conv)
	for _, mb := range conv.Members {
		if mb.Addr == "discord/1001" && mb.ReadN != am.N {
			t.Fatalf("read marker %d", mb.ReadN)
		}
	}
}

// B6. The bridge's feed: its portals and conversations with its users, not others.
func TestB6BridgeFeed(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bob := e.user("bob")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	private := alice.group("Private", bob)
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")

	var sync struct {
		Seq           int64
		Conversations []store.Conversation
	}
	b.must("GET", "/v1/sync", "", nil, &sync)
	if len(sync.Conversations) != 1 || sync.Conversations[0].ID != p.ID {
		t.Fatalf("bridge sync %+v", sync.Conversations)
	}
	// Act-As doesn't change the feed.
	var sync2 struct{ Conversations []store.Conversation }
	b.must("GET", "/v1/sync", "discord/1001", nil, &sync2)
	if len(sync2.Conversations) != 1 {
		t.Fatalf("sync with act-as %+v", sync2.Conversations)
	}

	fbc := &client{e: e, token: b.token}
	ws := fbc.ws(sync.Seq)
	alice.say(private.ID, "secret")
	hello := alice.say(p.ID, "hello Discord")
	f := ws.next(5 * time.Second)
	if f.Op != "events" || len(f.Events) != 1 || f.Events[0].Type != "msg.new" || msgOf(t, f.Events[0]).ID != hello.ID {
		t.Fatalf("bridge ws got %+v", f)
	}
	if msgOf(t, f.Events[0]).From.Device == "" {
		t.Fatal("from.device missing")
	}
	r := b.poll(sync.Seq)
	for _, ev := range r.Events {
		if ev.Conv != nil && *ev.Conv == private.ID {
			t.Fatalf("bridge sees a conversation it isn't in: %+v", ev)
		}
	}
	// Its own echo carries its device.
	m := b.sendAs("discord/1001", p.ID, "m9", "echo")
	f = ws.next(5 * time.Second)
	got := msgOf(t, f.Events[0])
	if got.ID != m.ID || got.From.Device != m.From.Device || got.Txn != "discord:m9" {
		t.Fatalf("echo %+v", got)
	}
	// No reading outside: history, search and messages elsewhere are not found.
	_, err := b.call("GET", "/v1/conversations/"+private.ID+"/messages", "", nil, nil)
	errCode(t, err, "not_found")
	var sr struct{ Messages []store.Message }
	b.must("GET", "/v1/search?q=secret", "", nil, &sr)
	if len(sr.Messages) != 0 {
		t.Fatalf("search leaked %+v", sr.Messages)
	}
}

// B7. Household protection and labelled relay (§10.5, §10.6): people
// never put bridged people into household chats; other household members
// join a portal only when the bridge relays them, labelled; the bridge
// sees a portal only while its owner is in it.
func TestB7HouseholdRelay(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bob := e.user("bob")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	g := alice.group("Family", bob)
	_, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]string{"addr": "discord/1001"}, nil)
	errCode(t, err, "forbidden")
	_, err = alice.call("POST", "/v1/conversations", map[string]any{"type": "group", "title": "X", "members": []string{"bob", "discord/1001"}}, nil)
	errCode(t, err, "forbidden")
	_, err = bob.call("POST", "/v1/conversations", map[string]any{"type": "group", "title": "X", "members": []string{"*discord/alice"}}, nil)
	errCode(t, err, "not_found")

	p := b.portal("group", "#general", "", "chan-1", "discord/1001")
	// Without labelled relay, only alice is in her portal.
	_, err = alice.call("POST", "/v1/conversations/"+p.ID+"/members", map[string]string{"addr": "bob"}, nil)
	errCode(t, err, "forbidden")
	var self store.Bridge
	b.must("PATCH", "/v1/bridge", "", map[string]any{"relays_household": true}, &self)
	if !self.RelaysHousehold {
		t.Fatalf("relays_household %+v", self)
	}
	// It's the bridge's to say, not the owner's.
	_, err = alice.call("PATCH", "/v1/me/bridges/"+b.bridge.ID, map[string]any{"relays_household": false}, nil)
	errCode(t, err, "bad_request")
	var mine []store.Bridge
	alice.must("GET", "/v1/me/bridges", nil, &mine)
	if len(mine) != 1 || !mine[0].RelaysHousehold {
		t.Fatalf("alice's view %+v", mine)
	}
	alice.must("POST", "/v1/conversations/"+p.ID+"/members", map[string]string{"addr": "bob"}, nil)
	r0 := b.poll(0)
	hi := bob.say(p.ID, "hi from Bob")
	r := b.poll(r0.Next)
	var got bool
	for _, ev := range r.Events {
		if ev.Type == "msg.new" {
			m := msgOf(t, ev)
			got = got || (m.ID == hi.ID && m.From.Addr == "bob")
		}
	}
	if !got {
		t.Fatalf("the bridge didn't get Bob's message to relay: %v", types(r.Events))
	}
	// alice leaves (Sam gone first: a group with people from elsewhere
	// needs a local owner): the bridge sees no more of it, though bob stays.
	b.must("DELETE", "/v1/conversations/"+p.ID+"/members/"+url.PathEscape("discord/1001"), "alice", nil, nil)
	alice.must("DELETE", "/v1/conversations/"+p.ID+"/members/alice", nil, nil)
	r1 := b.poll(0)
	later := bob.say(p.ID, "after alice left")
	r2 := b.poll(r1.Next)
	for _, ev := range r2.Events {
		if ev.Type == "msg.new" && msgOf(t, ev).ID == later.ID {
			t.Fatal("the bridge saw a portal after its owner left")
		}
	}
	_, err = b.call("GET", "/v1/conversations/"+p.ID+"/messages", "", nil, nil)
	errCode(t, err, "not_found")
}

// B8. Backfill: imported messages before the first live one, no unread, idempotent.
func TestB8Import(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")
	batch := map[string]any{"messages": []map[string]any{
		{"as": "discord/1001", "txn": "discord:h1", "type": "msg.text", "body": map[string]string{"text": "old one"}, "origin": map[string]string{"net": "discord", "remote_id": "h1"}, "sent": "2026-01-01T10:00:00Z"},
		{"as": "alice", "txn": "discord:h2", "type": "msg.text", "body": map[string]string{"text": "old two"}, "origin": map[string]string{"net": "discord", "remote_id": "h2"}, "sent": "2026-01-01T10:01:00Z"},
	}}
	var out struct{ Messages []store.Message }
	b.must("POST", "/v1/bridge/conversations/"+p.ID+"/import", "", batch, &out)
	if len(out.Messages) != 2 || out.Messages[0].N != 1 || out.Messages[1].N != 2 || out.Messages[1].From.Addr != "alice" {
		t.Fatalf("import %+v", out.Messages)
	}
	var o store.Origin
	json.Unmarshal(out.Messages[0].Origin, &o)
	if !o.Imported {
		t.Fatalf("origin %+v", o)
	}
	// Retrying the same batch is harmless.
	var out2 struct{ Messages []store.Message }
	b.must("POST", "/v1/bridge/conversations/"+p.ID+"/import", "", batch, &out2)
	if len(out2.Messages) != 2 || out2.Messages[0].ID != out.Messages[0].ID {
		t.Fatalf("retry %+v", out2.Messages)
	}
	var list []store.Conversation
	alice.must("GET", "/v1/conversations", nil, &list)
	if *list[0].Unread != 0 {
		t.Fatalf("imported messages are unread: %d", *list[0].Unread)
	}
	b.sendAs("discord/1001", p.ID, "live1", "live")
	_, err := b.call("POST", "/v1/bridge/conversations/"+p.ID+"/import", "", map[string]any{"messages": []map[string]any{
		{"as": "discord/1001", "txn": "discord:h3", "type": "msg.text", "body": map[string]string{"text": "late"}, "origin": map[string]string{"net": "discord", "remote_id": "h3"}}}}, nil)
	errCode(t, err, "conflict.import")
	alice.must("GET", "/v1/conversations", nil, &list)
	if *list[0].Unread != 1 {
		t.Fatalf("live message unread: %d", *list[0].Unread)
	}
}

// B9. Delivery status reaches the conversation as msg.status.
func TestB9Status(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")
	r0 := alice.poll(0, 0)
	m := alice.say(p.ID, "to discord")
	b.must("POST", "/v1/bridge/messages/"+m.ID+"/status", "", map[string]any{"status": "failed", "reason": "Missing Access"}, nil)
	r := alice.poll(r0.Next, 0)
	var st map[string]any
	for _, ev := range r.Events {
		if ev.Type == "msg.status" {
			json.Unmarshal(ev.Data, &st)
		}
	}
	if st["message"] != m.ID || st["status"] != "failed" || st["bridge"] != b.bridge.ID || st["reason"] != "Missing Access" {
		t.Fatalf("msg.status %+v in %v", st, types(r.Events))
	}
	// The message keeps it for its sender, until a later "sent".
	undelivered := func(c *client) *string {
		var page struct{ Messages []store.Message }
		c.must("GET", "/v1/conversations/"+m.Conv+"/messages", nil, &page)
		for _, x := range page.Messages {
			if x.ID == m.ID {
				return x.Undelivered
			}
		}
		t.Fatal("no message")
		return nil
	}
	if u := undelivered(alice); u == nil || *u != "Missing Access" {
		t.Fatalf("undelivered %v", u)
	}
	b.must("POST", "/v1/bridge/messages/"+m.ID+"/status", "", map[string]any{"status": "sent"}, nil)
	if u := undelivered(alice); u != nil {
		t.Fatalf("undelivered %q after sent", *u)
	}
	_, err := b.call("POST", "/v1/bridge/messages/"+m.ID+"/status", "", map[string]any{"status": "lost"}, nil)
	errCode(t, err, "bad_request")
	// Not for messages it can't see.
	g := alice.group("Home")
	hm := alice.say(g.ID, "home")
	_, err = b.call("POST", "/v1/bridge/messages/"+hm.ID+"/status", "", map[string]any{"status": "sent"}, nil)
	errCode(t, err, "not_found")
}

// B10. Rate limits answer rate_limited with retry_after and Retry-After.
func TestB10RateLimit(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.BridgeBurst = 3; c.BridgeRate = 0.5 })
	alice := e.user("alice")
	b := discordBridge(e, alice)
	for i := 0; i < 3; i++ {
		b.must("GET", "/v1/bridge", "", nil, nil)
	}
	st, h, err := e.callH("GET", "/v1/bridge", b.token, nil, nil, nil)
	if st != 429 || err == nil || err.Code != "rate_limited" || h.Get("Retry-After") != "2" || !strings.Contains(err.Msg, "retry_after 2") {
		t.Fatalf("want 429 with retry_after 2: %d %+v %q", st, err, h.Get("Retry-After"))
	}
	// People aren't limited by it.
	for i := 0; i < 5; i++ {
		alice.must("GET", "/v1/me", nil, nil)
	}
}

// B11. Deleting a bridge: its users leave, the lock recovers, messages stay.
func TestB11DeleteBridge(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "", "chan-1", "discord/1001")
	m := b.sendAs("discord/1001", p.ID, "m1", "hi alice")
	r0 := alice.poll(0, 0)
	if st := alice.must("DELETE", "/v1/me/bridges/"+b.bridge.ID, nil, nil); st != 204 {
		t.Fatalf("delete: %d", st)
	}
	r := alice.poll(r0.Next, 0)
	if !hasType(r.Events, "member.removed") {
		t.Fatalf("events %v", types(r.Events))
	}
	var c store.Conversation
	alice.must("GET", "/v1/conversations/"+p.ID, nil, &c)
	if len(c.Members) != 1 || c.Members[0].Addr != "alice" {
		t.Fatalf("after delete: %+v", c.Members)
	}
	var kept store.Message
	alice.must("GET", "/v1/messages/"+m.ID, nil, &kept)
	if kept.Body == nil || kept.Body.Text != "hi alice" {
		t.Fatalf("message gone %+v", kept)
	}
	if _, err := b.call("GET", "/v1/me", "", nil, nil); err == nil || err.Status != 401 {
		t.Fatalf("token still works %+v", err)
	}
	var list []store.Bridge
	alice.must("GET", "/v1/me/bridges", nil, &list)
	if len(list) != 0 {
		t.Fatalf("still listed %+v", list)
	}
	// The bridged person stays (another bridge may share them), and a new
	// bridge for the network takes the address *discord/alice again.
	nb := discordBridge(e, alice)
	if nb.bridge.User != "*discord/alice" {
		t.Fatalf("new bridge %+v", nb.bridge)
	}
	var sam store.User
	nb.must("GET", "/v1/bridge/users/"+url.PathEscape("discord/1001"), "", nil, &sam)
	if sam.DisplayName != "Sam" {
		t.Fatalf("shared person %+v", sam)
	}
}

// B12. Lock levels: federated networks name their servers; big tech is red; warned hosts amber; matrix.org amber.
func TestB12LockLevels(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	mx := e.registerBridge(alice, map[string]any{"net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"localhost"}})
	mx.putUser("matrix/sam", "Sam", "@sam:matrix.org")
	p := mx.portal("group", "Room", "alice", "!room:matrix.org", "matrix/sam")
	if p.Security.Level != "platform" || p.Tier != "external" {
		t.Fatalf("matrix portal %+v", p.Security)
	}
	r0 := alice.poll(0, 0)
	var c store.Conversation
	// matrix.org is one organisation with end-to-end encryption, like
	// Signal (list 2026-12-15.1): amber in an encrypted room.
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", map[string]any{"servers": []string{"matrix.org", "sam.example"}, "encrypted": true}, &c)
	if c.Security.Level != "middleman" || len(c.Bridges) != 1 || strings.Join(c.Bridges[0].Servers, ",") != "matrix.org,sam.example" {
		t.Fatalf("servers %+v %+v", c.Security, c.Bridges)
	}
	names := []string{}
	for _, p := range c.Security.Parties {
		names = append(names, p.Kind+":"+p.Name)
	}
	if strings.Join(names, ",") != "bridge:Matrix,network:matrix.org,network:sam.example" {
		t.Fatalf("parties %v", names)
	}
	if r := alice.poll(r0.Next, 0); !hasType(r.Events, "conv.updated") {
		t.Fatalf("no conv.updated for servers: %v", types(r.Events))
	}
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", []string{"matrix.org", "amazon.com"}, &c)
	if c.Security.Level != "compromised" {
		t.Fatalf("big tech server: %s", c.Security.Level)
	}
	// A bridge reached through a host that decrypts the traffic (ngrok HTTP) is red.
	tun := e.registerBridge(alice, map[string]any{"net": "irc", "name": "IRC", "federated": true, "reaches": []string{"*.ngrok-free.app"}})
	tun.putUser("irc/kit", "Kit", "kit")
	ip := tun.portal("group", "#hfcp", "alice", "#hfcp", "irc/kit")
	if ip.Security.Level != "compromised" || ip.Security.Parties[0].Host != "*.ngrok-free.app" {
		t.Fatalf("decrypting tunnel %+v", ip.Security)
	}
	// One that only passes encrypted traffic through (Tailscale) is amber.
	ts := e.registerBridge(alice, map[string]any{"net": "zulip", "name": "Zulip", "federated": false, "reaches": []string{"chat.tail1234.ts.net"}})
	ts.putUser("zulip/lee", "Lee", "lee")
	if zp := ts.portal("group", "general", "alice", "general", "zulip/lee"); zp.Security.Level != "middleman" {
		t.Fatalf("passthrough tunnel %+v", zp.Security)
	}
	// The same for a federated bridge's remote servers.
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", map[string]any{"servers": []string{"matrix.org", "hs.tail1234.ts.net"}, "encrypted": true}, &c)
	if c.Security.Level != "middleman" {
		t.Fatalf("server behind a passthrough tunnel: %s", c.Security.Level)
	}
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", []string{"matrix.org", "hs.ngrok.app"}, &c)
	if c.Security.Level != "compromised" {
		t.Fatalf("server behind a decrypting tunnel: %s", c.Security.Level)
	}
	// Changing what a bridge reaches recomputes its conversations.
	alice.must("PATCH", "/v1/admin/bridges/"+tun.bridge.ID, map[string]any{"reaches": []string{"irc.libera.chat"}}, nil)
	var ic store.Conversation
	alice.must("GET", "/v1/conversations/"+ip.ID, nil, &ic)
	if ic.Security.Level != "platform" {
		t.Fatalf("after reaches change %+v", ic.Security)
	}
}

// B13. Files both ways: the bridge uploads a remote attachment and sends it as
// a bridged user; it downloads what people send in its portals, and nothing else.
func TestB13Files(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")

	bc := &client{e: e, token: b.token}
	f := bc.upload([]byte("remote attachment bytes"), "text/plain")
	var m store.Message
	b.must("POST", "/v1/conversations/"+p.ID+"/messages", "discord/1001", map[string]any{"txn": "discord:f1", "type": "msg.file",
		"files": []map[string]string{{"id": f.ID, "name": "notes.txt"}}, "origin": map[string]string{"net": "discord", "remote_id": "f1"}}, &m)
	if len(m.Files) != 1 || m.Files[0].Name != "notes.txt" {
		t.Fatalf("file message %+v", m)
	}
	res, body := e.raw("GET", "/v1/media/"+f.ID, alice.token, nil, "")
	if res.StatusCode != 200 || string(body) != "remote attachment bytes" {
		t.Fatalf("alice download: %d", res.StatusCode)
	}
	// alice's file in the portal: the bridge can fetch it; a file elsewhere it can't.
	af := alice.upload([]byte("from alice"), "text/plain")
	var am store.Message
	alice.must("POST", "/v1/conversations/"+p.ID+"/messages", map[string]any{"txn": "af", "type": "msg.file", "files": []map[string]string{{"id": af.ID}}}, &am)
	if res, body := e.raw("GET", "/v1/media/"+af.ID, b.token, nil, ""); res.StatusCode != 200 || string(body) != "from alice" {
		t.Fatalf("bridge download: %d", res.StatusCode)
	}
	if res, _ := http.Get(am.Files[0].URL); res == nil || res.StatusCode != 200 {
		t.Fatal("signed URL")
	}
	g := alice.group("Home")
	hf := alice.upload([]byte("private file"), "text/plain")
	alice.must("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "hf", "type": "msg.file", "files": []map[string]string{{"id": hf.ID}}}, nil)
	if res, _ := e.raw("GET", "/v1/media/"+hf.ID, b.token, nil, ""); res.StatusCode == 200 {
		t.Fatal("bridge read a file from a conversation it isn't in")
	}
}

func matrixBridge(e *env, admin *client) *fakeBridge {
	e.t.Helper()
	return e.registerBridge(admin, map[string]any{"net": "matrix", "name": "Matrix", "federated": true,
		"reaches": []string{"home.example"}})
}

// B15. GET /bridge (and PATCH /bridge) names the bridge's own device, the
// one its sends carry in from.device (§10.2).
func TestB15BridgeDevice(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")
	var self struct {
		ID, Net, Prefix, Device string
	}
	b.must("GET", "/v1/bridge", "", nil, &self)
	m := b.sendAs("discord/1001", p.ID, "r1", "hi")
	if self.ID != b.bridge.ID || self.Device == "" || self.Device != m.From.Device {
		t.Fatalf("GET /bridge device %q, message from.device %q", self.Device, m.From.Device)
	}
	var declared struct{ Device string }
	b.must("PATCH", "/v1/bridge", "", map[string]any{"features": []string{"edit", "files"}}, &declared)
	if declared.Device != self.Device {
		t.Fatalf("PATCH /bridge device %q", declared.Device)
	}
}

// B16. A "sent" status may carry the remote message's ID; the bridge then
// finds the household's message by it (§10.4). It is set once per bridge.
func TestB16StatusRemoteID(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")
	m := alice.say(p.ID, "to discord")
	status := func(body map[string]any) *apiErr {
		_, err := b.call("POST", "/v1/bridge/messages/"+m.ID+"/status", "", body, nil)
		return err
	}
	if err := status(map[string]any{"status": "sent", "remote_id": "d-555"}); err != nil {
		t.Fatal(err)
	}
	if err := status(map[string]any{"status": "sent", "remote_id": "d-555"}); err != nil {
		t.Fatalf("the same remote_id again: %+v", err)
	}
	var found store.Message
	b.must("GET", "/v1/bridge/messages?conv="+p.ID+"&remote_id=d-555", "", nil, &found)
	if found.ID != m.ID {
		t.Fatalf("found %s, want %s", found.ID, m.ID)
	}
	errCode(t, status(map[string]any{"status": "sent", "remote_id": "d-556"}), "conflict.txn")
	errCode(t, status(map[string]any{"status": "failed", "remote_id": "d-557"}), "bad_request")
	// A remote ID a bridged message already has, or a bridged message itself.
	bm := b.sendAs("discord/1001", p.ID, "r9", "from discord")
	m2 := alice.say(p.ID, "again")
	_, err := b.call("POST", "/v1/bridge/messages/"+m2.ID+"/status", "", map[string]any{"status": "sent", "remote_id": "r9"}, nil)
	errCode(t, err, "conflict.txn")
	_, err = b.call("POST", "/v1/bridge/messages/"+bm.ID+"/status", "", map[string]any{"status": "sent", "remote_id": "r10"}, nil)
	errCode(t, err, "conflict.txn")
}

// B17. A bridge, as itself, deletes a bridged user's message in its own
// portal (a remote moderator removed it, §10.4); nothing else.
func TestB17ModerationDelete(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := discordBridge(e, alice)
	b.putUser("discord/1001", "Sam", "1001")
	p := b.portal("group", "#general", "alice", "chan-1", "discord/1001")
	bm := b.sendAs("discord/1001", p.ID, "spam-1", "buy now")
	am := alice.say(p.ID, "hello")
	r0 := alice.poll(0, 0)
	var out store.Message
	if st := b.must("DELETE", "/v1/messages/"+bm.ID, "", nil, &out); st != 200 || !out.Deleted {
		t.Fatalf("moderation delete: %d %+v", st, out)
	}
	if r := alice.poll(r0.Next, 0); !hasType(r.Events, "msg.deleted") {
		t.Fatalf("alice should see msg.deleted: %v", types(r.Events))
	}
	_, err := b.call("DELETE", "/v1/messages/"+am.ID, "", nil, nil)
	if err == nil || (err.Code != "forbidden" && err.Code != "not_found") {
		t.Fatalf("the bridge deleted a household message: %+v", err)
	}
	// Not in another bridge's portal, though the bridged person is the same.
	bob := e.user("bob")
	bb := e.registerBridge(alice, map[string]any{"owner": "bob", "net": "discord", "name": "Discord", "federated": false})
	bb.putUser("discord/1001", "Sam", "1001")
	bp := bb.portal("group", "#bobs", "", "chan-b", "discord/1001")
	gm := bb.sendAs("discord/1001", bp.ID, "g-1", "in bob's portal")
	_, err = b.call("DELETE", "/v1/messages/"+gm.ID, "", nil, nil)
	if err == nil || (err.Code != "forbidden" && err.Code != "not_found") {
		t.Fatalf("the bridge deleted in another owner's portal: %+v", err)
	}
	_ = bob
}

// B18. A portal that answers a remote invitation (invited_by) follows the
// owner's contact rules for the network (§6.10, §10.4): allowed by default;
// with "requests" it is held in the owner's Requests, the bridge can't act
// as them in it, and bridge.request tells the bridge the answer; "refuse"
// is reach.denied.
func TestB18InvitationRequests(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := matrixBridge(e, alice)
	b.putUser("matrix/charlie:remote.example", "Charlie", "@charlie:remote.example")
	b.putUser("matrix/dave:remote.example", "Dave", "@dave:remote.example")
	invite := func(room, from string) (store.Conversation, *apiErr) {
		var c store.Conversation
		_, err := b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "title": "Club " + room, "owner": "alice",
			"remote_id": room, "members": []string{"alice", from}, "invited_by": from}, &c)
		return c, err
	}
	// Default for a bridged network: allow.
	c1, err := invite("!a:remote.example", "matrix/charlie:remote.example")
	if err != nil || c1.Request != "" {
		t.Fatalf("default rule: %+v %q", err, c1.Request)
	}
	_, err = invite("!x:remote.example", "alice")
	errCode(t, err, "bad_request")

	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"matrix": map[string]any{"strangers": "requests", "contacts": false}}}, nil)
	r0 := b.poll(0)
	c2, err := invite("!b:remote.example", "matrix/dave:remote.example")
	if err != nil || c2.Request != "pending" {
		t.Fatalf("requests rule: %+v %q", err, c2.Request)
	}
	var again store.Conversation
	b.must("GET", "/v1/bridge/conversations?remote_id="+url.QueryEscape("!b:remote.example"), "", nil, &again)
	if again.ID != c2.ID || again.Request != "pending" {
		t.Fatalf("lookup: %+v", again)
	}
	var reqs []struct {
		Conv store.Conversation
		From struct{ Addr, Network string }
	}
	alice.must("GET", "/v1/requests", nil, &reqs)
	if len(reqs) != 1 || reqs[0].Conv.ID != c2.ID {
		t.Fatalf("alice's requests: %+v", reqs)
	}
	b.sendAs("matrix/dave:remote.example", c2.ID, "$d1", "hi Alice")
	if _, err := b.call("POST", "/v1/conversations/"+c2.ID+"/messages", "alice", map[string]any{"txn": "a1", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil); err == nil {
		t.Fatal("the bridge acted as alice in a request she hasn't accepted")
	}
	// Without an invitation, a stranger's portal under "requests" is refused.
	_, err = b.call("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "title": "x", "owner": "alice",
		"remote_id": "!c:remote.example", "members": []string{"alice", "matrix/dave:remote.example"}}, nil)
	errCode(t, err, "reach.denied")

	alice.must("POST", "/v1/requests/"+c2.ID+"/accept", nil, nil)
	r1 := b.poll(r0.Next)
	var answer map[string]any
	for _, ev := range r1.Events {
		if ev.Type == "bridge.request" {
			json.Unmarshal(ev.Data, &answer)
		}
	}
	if answer["conv"] != c2.ID || answer["addr"] != "alice" || answer["accepted"] != true {
		t.Fatalf("bridge.request %+v in %v", answer, types(r1.Events))
	}
	b.must("POST", "/v1/conversations/"+c2.ID+"/messages", "alice", map[string]any{"txn": "a2", "type": "msg.text", "body": map[string]string{"text": "hello Dave"}}, nil)
	again = store.Conversation{}
	b.must("GET", "/v1/bridge/conversations?remote_id="+url.QueryEscape("!b:remote.example"), "", nil, &again)
	if again.Request != "" {
		t.Fatalf("accepted portal still %q", again.Request)
	}

	// Declined: the bridge learns it, the person sees nothing more.
	b.putUser("matrix/eve:remote.example", "Eve", "@eve:remote.example")
	c3, _ := invite("!d:remote.example", "matrix/eve:remote.example")
	alice.must("POST", "/v1/requests/"+c3.ID+"/decline", nil, nil)
	r2 := b.poll(r1.Next)
	answer = nil
	for _, ev := range r2.Events {
		if ev.Type == "bridge.request" {
			json.Unmarshal(ev.Data, &answer)
		}
	}
	if answer["conv"] != c3.ID || answer["accepted"] != false {
		t.Fatalf("declined bridge.request %+v", answer)
	}
	b.must("GET", "/v1/bridge/conversations?remote_id="+url.QueryEscape("!d:remote.example"), "", nil, &again)
	if again.Request != "declined" {
		t.Fatalf("declined portal %q", again.Request)
	}

	// Refuse: reach.denied, nothing created.
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"matrix": map[string]any{"strangers": "refuse"}}}, nil)
	b.putUser("matrix/frank:remote.example", "Frank", "@frank:remote.example")
	_, err = invite("!e:remote.example", "matrix/frank:remote.example")
	errCode(t, err, "reach.denied")
	if _, err := b.call("GET", "/v1/bridge/conversations?remote_id="+url.QueryEscape("!e:remote.example"), "", nil, nil); err == nil {
		t.Fatal("a refused invitation left a portal")
	}
}
