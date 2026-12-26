// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Security review, part 2: regression tests for bridges, third parties,
// TLS binding and bots (TestSEC2_…).

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/config"
	"homewren/internal/store"
)

// TestSEC2_PortalServerLevels (M1): a federated portal's remote servers take
// the level of the list entry they fall under. A one-company platform whose
// chats aren't end-to-end encrypted (discord.com) is red; an end-to-end
// encrypted one (signal.org, and matrix.org since list 2026-12-15.1) is
// amber while the room is encrypted, and red when it isn't (owner,
// 2026-12-15) or when the bridge hasn't said (fail closed).
func TestSEC2_PortalServerLevels(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	mx := e.registerBridge(alice, map[string]any{"net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"localhost"}})
	mx.putUser("matrix/bob", "Bob", "@bob:matrix.org")
	p := mx.portal("group", "Room", "alice", "!room:matrix.org", "matrix/bob")
	yes, no := true, false
	for _, c := range []struct {
		servers   []string
		encrypted *bool
		want      string
	}{
		{[]string{"bob.example"}, nil, "platform"},                 // no one-company host: encryption doesn't matter
		{[]string{"matrix.org", "bob.example"}, &yes, "middleman"}, // matrix.org as a contact's server, encrypted room
		{[]string{"matrix.org", "bob.example"}, &no, "compromised"},
		{[]string{"matrix.org", "bob.example"}, nil, "compromised"}, // not said: fail closed
		{[]string{"matrix.org", "discord.com"}, &yes, "compromised"},
		{[]string{"matrix.org", "signal.org"}, &yes, "middleman"},
		{[]string{"slack.com"}, &yes, "compromised"},
		{[]string{"signal.org", "discord.com"}, &yes, "compromised"},
	} {
		var body any = c.servers
		if c.encrypted != nil {
			body = map[string]any{"servers": c.servers, "encrypted": *c.encrypted}
		}
		var conv store.Conversation
		mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", body, &conv)
		if conv.Security.Level != c.want {
			t.Errorf("servers %v encrypted %v: %s, want %s (%+v)", c.servers, c.encrypted, conv.Security.Level, c.want, conv.Security.Parties)
		}
		if len(conv.Bridges) != 1 || (c.encrypted == nil) != (conv.Bridges[0].Encrypted == nil) {
			t.Errorf("bridges: %+v", conv.Bridges)
		}
		for _, party := range conv.Security.Parties {
			if party.Kind == "network" && party.Name == "discord.com" && party.Level != "compromised" {
				t.Errorf("discord.com party: %+v", party)
			}
			if party.Kind == "network" && party.Name == "signal.org" && (party.Level != "middleman" || !strings.Contains(party.Why, "end-to-end")) {
				t.Errorf("signal.org party: %+v", party)
			}
			if party.Kind == "network" && party.Name == "matrix.org" {
				want := "middleman"
				if c.encrypted == nil || !*c.encrypted {
					want = "compromised"
				}
				if party.Level != want || !strings.Contains(party.Why, "end-to-end encrypted") {
					t.Errorf("matrix.org party (encrypted %v): %+v", c.encrypted, party)
				}
			}
		}
	}
	// The response's encryption reaches the bridge's own view and the owner's.
	var conv store.Conversation
	alice.must("GET", "/v1/conversations/"+p.ID, nil, &conv)
	if conv.Security.Level != "compromised" {
		t.Errorf("owner's view: %+v", conv.Security)
	}
	if st, _ := mx.call("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", "matrix.org", nil); st != 400 {
		t.Errorf("a bad body: %d, want 400", st)
	}
}

// TestSEC2_MatrixOrgAccountLock (owner, 2026-12-15): a household member's
// Matrix account on matrix.org (the bridge reaches it, and the gateway
// names it among the room's servers) is amber in an end-to-end encrypted
// room, like Signal, and red in a room that isn't encrypted, because the
// company can then read every message, with conv.updated.
func TestSEC2_MatrixOrgAccountLock(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	mx := e.registerBridge(alice, map[string]any{"net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"matrix.org"}})
	if r := mx.bridge.Reaches; len(r) != 1 || r[0].Category == nil || *r[0].Category != "platforms-e2ee" || *r[0].Level != "middleman" || *r[0].Action != "refuse" {
		t.Fatalf("reaches: %+v", r)
	}
	mx.putUser("matrix/bob", "Bob", "@bob:bob.example")
	p := mx.portal("direct", "", "alice", "!dm:matrix.org", "matrix/bob")
	bridgeParty := func(c store.Conversation) store.Party {
		for _, party := range c.Security.Parties {
			if party.Kind == "bridge" {
				return party
			}
		}
		t.Fatalf("no bridge party: %+v", c.Security.Parties)
		return store.Party{}
	}
	// Encrypted: amber, the bridge party naming matrix.org.
	var conv store.Conversation
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", map[string]any{"servers": []string{"bob.example", "matrix.org"}, "encrypted": true}, &conv)
	if bp := bridgeParty(conv); conv.Security.Level != "middleman" || bp.Level != "middleman" || bp.Host != "matrix.org" {
		t.Fatalf("encrypted room: %s %+v", conv.Security.Level, conv.Security.Parties)
	}
	// Even with no remote server named, the account's own home counts.
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", map[string]any{"servers": []string{"bob.example"}, "encrypted": true}, &conv)
	if conv.Security.Level != "middleman" {
		t.Fatalf("account home alone: %+v", conv.Security)
	}
	since := alice.seq()
	// Not encrypted: red, the bridge party too.
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", map[string]any{"servers": []string{"bob.example"}, "encrypted": false}, &conv)
	if bp := bridgeParty(conv); conv.Security.Level != "compromised" || bp.Level != "compromised" || !strings.Contains(bp.Why, "read every message") {
		t.Fatalf("unencrypted room: %s %+v", conv.Security.Level, conv.Security.Parties)
	}
	updated := false
	for _, ev := range alice.poll(since, 0).Events {
		updated = updated || (ev.Type == "conv.updated" && ev.Conv != nil && *ev.Conv == p.ID)
	}
	if !updated {
		t.Error("no conv.updated when the room's encryption changed")
	}
	// The bridge's own conversation (no room) stays amber.
	var convs []store.Conversation
	alice.must("GET", "/v1/conversations", nil, &convs)
	for _, c := range convs {
		if c.ID != p.ID && len(c.Bridges) > 0 && c.Security.Level != "middleman" {
			t.Errorf("a conversation with the bridge's user: %+v", c.Security)
		}
	}
}

// TestSEC2_AdminCantSoften (M9): an admin's entry can't turn a refused host
// into a warned one, or a decrypting one amber.
func TestSEC2_AdminCantSoften(t *testing.T) {
	e := newEnv(t)
	admin := e.user("alice")
	for _, c := range []struct{ host, cat string }{
		{"foo.googleapis.com", "relay"},
		{"mine.ngrok-free.app", "relay"},
		{"x.matrix.org", "cloud"},
	} {
		if st, _ := admin.call("PUT", "/v1/admin/blocked-hosts/"+c.host, map[string]string{"category": c.cat}, nil); st != 403 {
			t.Errorf("%s as %s: %d, want 403", c.host, c.cat, st)
		}
	}
	// Adding is still fine, stricter too.
	admin.must("PUT", "/v1/admin/blocked-hosts/tracker.example", map[string]string{"category": "telemetry"}, nil)
	admin.must("PUT", "/v1/admin/blocked-hosts/mine.ngrok-free.app", map[string]string{"category": "bigtech"}, nil)
}

// proxyWarnings returns discovery's proxy warnings.
func proxyWarnings(e *env) []string {
	var d struct {
		ThirdParty struct {
			Warnings []struct{ About, Provider, Level string }
		} `json:"third_party"`
	}
	e.call("GET", "/.well-known/hfcp", "", nil, &d)
	var out []string
	for _, w := range d.ThirdParty.Warnings {
		if w.About == "proxy" {
			out = append(out, w.Provider+":"+w.Level)
		}
	}
	return out
}

// TestSEC2_ProxySighting (M8): a forged proxy header can't turn everyone's
// lock red. Unauthenticated requests never count; one device's single
// request doesn't either. Two devices (or one device repeatedly) do, and
// then the lock is red.
func TestSEC2_ProxySighting(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	cf := map[string]string{"Cf-Ray": "8a1b-YYZ"}
	get := func(token string) {
		t.Helper()
		r, _ := http.NewRequest("GET", e.srv.URL+"/v1/me", nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		for k, v := range cf {
			r.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	for i := 0; i < 5; i++ {
		get("") // anyone on the internet
	}
	if w := proxyWarnings(e); len(w) != 0 {
		t.Fatalf("unauthenticated requests made a warning: %v", w)
	}
	get(alice.token)
	if w := proxyWarnings(e); len(w) != 0 {
		t.Fatalf("one request from one device made a warning: %v", w)
	}
	phone := e.login("alice", "alice-phone")
	get(phone.token)
	if w := proxyWarnings(e); len(w) != 1 || w[0] != "cloudflare:compromised" {
		t.Fatalf("two devices through Cloudflare: %v", w)
	}
}

// TestSEC2_BotRowLocked (M11): changing a bot's reads and adding it to a
// group both lock its bots row, so one waits for the other and a bot can't
// end up reads:"all" in a group whose members never saw that.
func TestSEC2_BotRowLocked(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	_, b := e.makeBot(alice, map[string]any{"username": "lists", "display_name": "Lists"})
	g := alice.group("Family", bob)
	ctx := context.Background()
	hold := func() pgx.Tx {
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM bots WHERE user_id=$1 FOR NO KEY UPDATE`, b.User.ID); err != nil {
			t.Fatal(err)
		}
		return tx
	}
	blocked := func(what string, fn func()) {
		t.Helper()
		tx := hold()
		done := make(chan struct{})
		go func() { fn(); close(done) }()
		select {
		case <-done:
			tx.Rollback(ctx)
			t.Fatalf("%s didn't wait for the bot's row", what)
		case <-time.After(400 * time.Millisecond):
		}
		tx.Rollback(ctx)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never finished", what)
		}
	}
	blocked("changing reads", func() {
		e.call("PATCH", "/v1/bots/lists", alice.token, map[string]any{"reads": "all"}, nil)
	})
	blocked("adding the bot to a group", func() {
		e.call("POST", "/v1/conversations/"+g.ID+"/members", alice.token, map[string]any{"addr": "lists"}, nil)
	})
	// And once it is in a group, its reads stay.
	if _, err := alice.call("PATCH", "/v1/bots/lists", map[string]any{"reads": "mentions"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("reads changed while in a group: %+v", err)
	}
}

// TestSEC2_DeletedBotToken (LOW): a bot's token never counts as a person's,
// even while the bot is being deleted (its row is gone from the registry
// before its devices are revoked everywhere).
func TestSEC2_DeletedBotToken(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	bot, b := e.makeBot(alice, map[string]any{"username": "lists", "display_name": "Lists"})
	// Mark it deleted in the database, as DeleteBot does first, but keep
	// its device: a request in flight.
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE bots SET deleted_at=now() WHERE user_id=$1`, b.User.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReloadBots(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.call("POST", "/v1/conversations", map[string]any{"type": "group", "title": "Mine", "members": []string{"alice"}}, nil); err == nil {
		t.Fatal("a deleted bot's token made a group as if it were a person")
	}
	if _, err := bot.call("POST", "/v1/bots", map[string]any{"username": "spawn", "display_name": "Spawn"}, nil); err == nil {
		t.Fatal("a deleted bot's token made a bot")
	}
}

// TestSEC2_BotAnswerToLeftMember (LOW): a bot's private answer or ack
// reaches the person who asked only while they are still in the
// conversation.
func TestSEC2_BotAnswerToLeftMember(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	bot, _ := e.makeBot(alice, map[string]any{"username": "lists", "display_name": "Lists", "public": true})
	g := alice.group("Family", bob)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "lists"}, nil)
	bot.must("PUT", "/v1/bots/lists/commands", []map[string]any{{"name": "list", "description": "Show the list"}}, nil)
	var out struct {
		Interaction string `json:"interaction"`
	}
	bob.must("POST", "/v1/conversations/"+g.ID+"/commands", map[string]any{"txn": "c1", "bot": "lists", "name": "list"}, &out)
	bws := bob.ws(0)
	bob.must("DELETE", "/v1/conversations/"+g.ID+"/members/bob", nil, nil)
	bot.call("POST", "/v1/interactions/"+out.Interaction+"/respond", map[string]any{"type": "ack"}, nil)
	bot.call("POST", "/v1/interactions/"+out.Interaction+"/respond", map[string]any{"type": "message", "private": true,
		"message": map[string]any{"type": "msg.text", "body": map[string]string{"text": "only you"}}}, nil)
	deadline := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(deadline) {
		if f, ok := bws.try(100 * time.Millisecond); ok && f.Op == "ephemeral" &&
			(strings.Contains(string(f.Event), "only you") || strings.Contains(string(f.Event), "interaction.updated")) {
			t.Fatalf("Bob got a bot's answer after leaving: %s", f.Event)
		}
	}
}

// TestSEC2_LoginTiming (LOW): a failed login costs a password check whether
// the username is missing, a bot's or a bridged user's, so timing doesn't
// tell which usernames exist.
func TestSEC2_LoginTiming(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.AuthBurst = 1000 })
	alice := e.user("alice")
	e.makeBot(alice, map[string]any{"username": "lists", "display_name": "Lists"})
	try := func(user string) time.Duration {
		best := time.Hour
		for i := 0; i < 3; i++ {
			start := time.Now()
			e.call("POST", "/v1/auth/login", "", map[string]string{"username": user, "password": "wrong-password"}, nil)
			if d := time.Since(start); d < best {
				best = d
			}
		}
		return best
	}
	missing, person, bot := try("nobody"), try("alice"), try("lists")
	if bot*3 < missing || bot*3 < person {
		t.Fatalf("a bot's username fails faster: bot %v, missing %v, person %v", bot, missing, person)
	}
}

// TestSEC2_ExternalRelayBridge (spec §6.11): a bridge relays only for the
// household. In a portal whose owner declined the invitation there is no
// local owner, so the bridge can't write there or read it, and it answers
// as for a missing conversation.
func TestSEC2_ExternalRelayBridge(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	b := matrixBridge(e, alice)
	b.putUser("matrix/charlie:remote.example", "Charlie", "@charlie:remote.example")
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"matrix": map[string]any{"strangers": "requests", "contacts": false}}}, nil)
	var c store.Conversation
	b.must("POST", "/v1/bridge/conversations", "", map[string]any{"type": "group", "title": "Club", "owner": "alice",
		"remote_id": "!a:remote.example", "members": []string{"alice", "matrix/charlie:remote.example"}, "invited_by": "matrix/charlie:remote.example"}, &c)
	b.sendAs("matrix/charlie:remote.example", c.ID, "$1", "join us")
	alice.must("POST", "/v1/requests/"+c.ID+"/decline", nil, nil)
	after := b.poll(0).Next
	_, err := b.call("POST", "/v1/conversations/"+c.ID+"/messages", "matrix/charlie:remote.example", map[string]any{
		"txn": "matrix:$2", "type": "msg.text", "body": map[string]string{"text": "still here"}}, nil)
	// Refused like any conversation that isn't a live portal of its own
	// (an unknown id answers the same, so nothing is learned).
	errCode(t, err, "bridge.act_as")
	_, err = b.call("GET", "/v1/conversations/"+c.ID+"/messages", "", nil, nil)
	errCode(t, err, "not_found")
	_, err = b.call("PUT", "/v1/bridge/conversations/"+c.ID+"/servers", "", []string{"remote.example"}, nil)
	errCode(t, err, "not_found")
	// Its feed carries nothing more from there.
	e.pool.Exec(context.Background(), `UPDATE conversations SET title='Club 2' WHERE id=$1`, c.ID)
	for _, ev := range b.poll(after).Events {
		if ev.Conv != nil && *ev.Conv == c.ID {
			t.Fatalf("the bridge's feed still carries the portal: %s", ev.Type)
		}
	}
}

// TestSEC2_ExternalRelayBot (spec §6.11, §11): a bot that sends what it
// reads to other hosts acts only in conversations hosted here and owned by
// a local person; a bot that reaches nothing is a household agent.
func TestSEC2_ExternalRelayBot(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	relay, rb := e.makeBot(alice, map[string]any{"username": "relay", "display_name": "Relay", "public": true, "reaches": []string{"api.example"}})
	home, _ := e.makeBot(alice, map[string]any{"username": "home", "display_name": "Home", "public": true})
	g := alice.group("Family", bob)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "relay"}, nil)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "home"}, nil)
	relay.say(g.ID, "hello")
	// No local person owns it any more (as a replica or an orphaned group would be).
	if _, err := e.pool.Exec(context.Background(), `UPDATE members SET role='member' WHERE conv_id=$1 AND user_id<>$2`, g.ID, rb.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := relay.call("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "r2", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("a reaching bot in a group no local person owns: %+v", err)
	}
	home.say(g.ID, "still fine")
}
