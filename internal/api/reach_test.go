// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Reach, contact rules, requests and the protocol picker (spec §6.10):
// acceptance items RE* and RQ* in docs/02-PROTOTYPE-TODAY.md. XMPP cases
// are in internal/xmpp/reach_test.go.

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/store"
	"homewren/migrations"
)

// reachTrio: a.example and b.example paired, d.example an open-tier server
// both know by discovery. root is A's admin.
func reachTrio(t *testing.T) (a, b, d *fedServer, root *client) {
	t.Helper()
	a, b, d = newFedServerMode(t, "a.example", "both"), newFedServerMode(t, "b.example", "both"), newFedServerMode(t, "d.example", "both")
	for _, x := range []*fedServer{a, b, d} {
		for _, y := range []*fedServer{a, b, d} {
			if x != y {
				x.disc[y.domain] = y.tls.URL + "/.well-known/hfcp"
			}
		}
	}
	root = a.user("root")
	pairServers(t, a, b, root, b.user("boss"))
	d.user("dean")
	return a, b, d, root
}

func setReach(t *testing.T, admin *client, addr, reach string) store.AdminUser {
	t.Helper()
	var out store.AdminUser
	admin.must("PATCH", "/v1/admin/users/"+addr, map[string]any{"reach": reach}, &out)
	if out.Reach != reach {
		t.Fatalf("reach of %s: %q", addr, out.Reach)
	}
	return out
}

func requestsOf(c *client) []store.RequestInfo {
	var rs []store.RequestInfo
	c.must("GET", "/v1/requests", nil, &rs)
	return rs
}

func listed(c *client, convID string) bool {
	var r []store.Conversation
	c.must("GET", "/v1/conversations", nil, &r)
	for _, x := range r {
		if x.ID == convID {
			return true
		}
	}
	return false
}

func directTo(c *client, addr string) (store.Conversation, *apiErr) {
	var conv store.Conversation
	_, err := c.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{addr}}, &conv)
	return conv, err
}

func eventTypes(c *client, after int64) []string {
	var out []string
	for _, e := range c.poll(after, 0).Events {
		out = append(out, e.Type)
	}
	return out
}

type lookupOpt struct {
	Network, Addr, Trust, Level, Code, Why string
	Available, Preferred                   bool
}

func lookup(c *client, addr string) []lookupOpt {
	c.e.t.Helper()
	var r struct{ Options []lookupOpt }
	c.must("GET", "/v1/lookup?addr="+addr, nil, &r)
	return r.Options
}

// RE1: lookup lists the ways to reach an address.
func TestRE1Lookup(t *testing.T) {
	a, _, d, root := reachTrio(t)
	b2 := d // keep d alive
	_ = b2
	a.api.SetXMPPProbe(func(ctx context.Context, dom string) error { return nil }) // every domain runs XMPP here
	none := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(none.Close)
	a.disc["n.example"] = none.URL + "/.well-known/hfcp"
	alice := a.user("alice")
	a.user("carol")
	d.user("dave")

	if o := lookup(alice, "carol"); len(o) != 1 || o[0].Network != "hfcp" || o[0].Trust != "local" || !o[0].Available || !o[0].Preferred {
		t.Fatalf("local: %+v", o)
	}
	if _, err := alice.call("GET", "/v1/lookup?addr=nobody", nil, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("unknown local: %+v", err)
	}
	b := lookup(alice, "boss@b.example")
	if len(b) != 2 || b[0].Network != "hfcp" || !b[0].Available || b[0].Trust != "paired" || b[0].Level != "secure" || !b[0].Preferred ||
		b[1].Network != "xmpp" || b[1].Available || b[1].Code != "paired" {
		t.Fatalf("paired domain: %+v", b)
	}
	o := lookup(alice, "dave@d.example")
	if len(o) != 2 || !o[0].Available || o[0].Trust != "open" || !o[0].Preferred || !o[1].Available || o[1].Preferred || o[1].Addr != "xmpp:dave@d.example" {
		t.Fatalf("open domain running both: %+v", o)
	}
	if o := lookup(alice, "nobody@d.example"); o[0].Available || o[0].Code != "not_found" || !o[1].Available || !o[1].Preferred {
		t.Fatalf("unknown on an open domain: %+v", o)
	}
	if o := lookup(alice, "erin@n.example"); o[0].Available || o[0].Code != "not_hfcp" || !o[1].Available || !o[1].Preferred {
		t.Fatalf("no HFCP server: %+v", o)
	}
	setReach(t, root, "alice", "local")
	for _, addr := range []string{"boss@b.example", "dave@d.example"} {
		for _, x := range lookup(alice, addr) {
			if x.Available || (x.Code != store.CodeReachDenied && x.Code != "paired") {
				t.Fatalf("local reach, %s: %+v", addr, x)
			}
		}
	}
	if _, err := alice.call("GET", "/v1/lookup?addr=a@@b", nil, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad address: %+v", err)
	}
}

// RE3: reach limits what a household member can start or join.
func TestRE3OutboundReach(t *testing.T) {
	a, b, d, root := reachTrio(t)
	alice, kid, teen := a.user("alice"), a.user("kid"), a.user("teen")
	b.user("bob")
	d.user("dave")
	setReach(t, root, "kid", "local")
	setReach(t, root, "teen", "verified")
	var me store.Me
	kid.must("GET", "/v1/me", nil, &me)
	if me.Reach != "local" {
		t.Fatalf("me.reach %q", me.Reach)
	}

	if _, err := directTo(kid, "bob@b.example"); err == nil || err.Code != store.CodeReachDenied {
		t.Fatalf("local reach, direct to paired: %+v", err)
	}
	if _, err := directTo(teen, "bob@b.example"); err != nil {
		t.Fatalf("verified reach, direct to paired: %+v", err)
	}
	if _, err := directTo(teen, "dave@d.example"); err == nil || err.Code != store.CodeReachDenied {
		t.Fatalf("verified reach, direct to open tier: %+v", err)
	}
	if _, err := directTo(kid, "alice"); err != nil {
		t.Fatalf("household: %+v", err)
	}
	// A group with kid can't take a remote member, and naming kid says why.
	g := alice.group("Family", kid)
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	_, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "bob@b.example"}, nil)
	if err == nil || err.Code != store.CodeReachDenied || !strings.Contains(err.Msg, "Kid") {
		t.Fatalf("remote member with kid in the group: %+v", err)
	}
	// Nor can kid join a group with remote people.
	h := alice.group("Friends")
	alice.must("PATCH", "/v1/conversations/"+h.ID, map[string]any{"federation": "on"}, nil)
	alice.must("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "bob@b.example"}, nil)
	if _, err := alice.call("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "kid"}, nil); err == nil || err.Code != store.CodeReachDenied {
		t.Fatalf("kid into a group with remote people: %+v", err)
	}
	if _, err := alice.call("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "teen"}, nil); err != nil {
		t.Fatalf("teen into a group with paired people: %+v", err)
	}
	// Bridges are outside any reach but open: kid can't have one, set up
	// by themselves or by an admin.
	if _, err := kid.call("POST", "/v1/me/bridges", map[string]any{"net": "irc", "name": "IRC", "federated": true}, nil); err == nil || err.Code != store.CodeReachDenied {
		t.Fatalf("own bridge below open: %+v", err)
	}
	if _, err := root.call("POST", "/v1/admin/bridges", map[string]any{"owner": "kid", "net": "irc", "name": "IRC", "federated": true}, nil); err == nil || err.Code != store.CodeReachDenied {
		t.Fatalf("bridge for kid: %+v", err)
	}
	if _, err := kid.call("POST", "/v1/conversations", map[string]any{"target": "irc/someone"}, nil); err == nil || err.Code != "bridge.none" {
		t.Fatalf("open-chat without a bridge: %+v", err)
	}
	// Admins only set reach; people can't.
	if _, err := kid.call("PATCH", "/v1/me/contact-rules", map[string]any{"reach": "open"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("self-set reach: %+v", err)
	}
	if _, err := root.call("PATCH", "/v1/admin/users/kid", map[string]any{"reach": "far"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad reach: %+v", err)
	}
}

// RE4: someone out of reach looks like no one, over HFCP.
func TestRE4InboundReach(t *testing.T) {
	a, b, d, root := reachTrio(t)
	a.user("kid")
	a.user("teen")
	bob, dave := b.user("bob"), d.user("dave")
	setReach(t, root, "kid", "local")
	setReach(t, root, "teen", "verified")

	_, gone := directTo(bob, "nobody@a.example")
	_, kidErr := directTo(bob, "kid@a.example")
	if gone == nil || kidErr == nil || gone.Status != kidErr.Status || gone.Code != kidErr.Code ||
		strings.ReplaceAll(gone.Msg, "nobody", "kid") != kidErr.Msg {
		t.Fatalf("kid differs from nobody: %+v vs %+v", kidErr, gone)
	}
	if _, err := directTo(bob, "teen@a.example"); err != nil {
		t.Fatalf("paired person to a verified account: %+v", err)
	}
	if _, err := directTo(dave, "teen@a.example"); err == nil || err.Status != 404 {
		t.Fatalf("open-tier person to a verified account: %+v", err)
	}
}

// RE6: lowering an account's reach makes it leave what is now out of reach.
func TestRE6LoweringReach(t *testing.T) {
	a, b, _, root := reachTrio(t)
	alice, bob := a.user("alice"), b.user("bob")
	carol := a.user("carol")
	dm, err := directTo(alice, "bob@b.example")
	if err != nil {
		t.Fatal(err)
	}
	alice.say(dm.ID, "hi bob")
	home := alice.direct(carol)
	// A group hosted on B with alice in it.
	g := bob.group("Club")
	bob.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	bob.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "alice@a.example"}, nil)
	eventually(t, "alice sees B's group", func() bool { _, ok := convOn(alice, g.ID); return ok })

	mark := bob.poll(0, 0).Next
	out := setReach(t, root, "alice", "local")
	ids := map[string]bool{}
	for _, l := range out.Left {
		ids[l.ID] = true
	}
	if len(out.Left) != 2 || !ids[dm.ID] || !ids[g.ID] {
		t.Fatalf("left: %+v", out.Left)
	}
	if listed(alice, dm.ID) || listed(alice, g.ID) || !listed(alice, home.ID) {
		t.Fatal("alice's list after lowering her reach")
	}
	if _, err := alice.call("POST", "/v1/conversations/"+dm.ID+"/messages", map[string]any{"txn": "x", "type": "msg.text", "body": map[string]string{"text": "still?"}}, nil); err == nil {
		t.Fatal("alice wrote in a conversation she left")
	}
	eventually(t, "B sees alice leave both", func() bool {
		seen := 0
		for _, e := range bob.poll(mark, 0).Events {
			if e.Type == "member.removed" && strings.Contains(string(e.Data), "alice@a.example") {
				seen++
			}
		}
		return seen >= 2
	})
}

// RQ2: a stranger on an open-tier HFCP server: a request until accepted.
func TestRQ2HFCPStranger(t *testing.T) {
	a, _, d, _ := reachTrio(t)
	alice, dave, erin := a.user("alice"), d.user("dave"), d.user("erin")
	start := alice.poll(0, 0).Next

	c, err := directTo(dave, "alice@a.example")
	if err != nil {
		t.Fatal(err)
	}
	dave.say(c.ID, "hello stranger")
	eventually(t, "alice's request", func() bool { rs := requestsOf(alice); return len(rs) == 1 && rs[0].Count == 1 })
	rs := requestsOf(alice)
	if rs[0].Conv.ID != c.ID || rs[0].From.Addr != "dave@d.example" || len(rs[0].Preview) != 1 || rs[0].Preview[0].Text != "hello stranger" {
		t.Fatalf("request: %+v", rs[0])
	}
	if listed(alice, c.ID) {
		t.Fatal("a request is listed")
	}
	types := strings.Join(eventTypes(alice, start), ",")
	if !strings.Contains(types, "request.new") || strings.Contains(types, "msg.") || strings.Contains(types, "conv.created") {
		t.Fatalf("alice's events while held: %s", types)
	}
	if _, err := alice.call("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "x", "type": "msg.text", "body": map[string]string{"text": "x"}}, nil); err == nil {
		t.Fatal("wrote in a held conversation")
	}
	if _, err := alice.call("POST", "/v1/conversations/"+c.ID+"/read", map[string]any{"n": 1}, nil); err == nil {
		t.Fatal("read marker in a held conversation")
	}
	mark := alice.poll(0, 0).Next
	var acc store.Conversation
	alice.must("POST", "/v1/requests/"+c.ID+"/accept", nil, &acc)
	if acc.ID != c.ID || !listed(alice, c.ID) || len(requestsOf(alice)) != 0 {
		t.Fatalf("accepted: %+v", acc)
	}
	types = strings.Join(eventTypes(alice, mark), ",")
	if !strings.Contains(types, "conv.created") || !strings.Contains(types, "request.removed") {
		t.Fatalf("events on accept: %s", types)
	}
	if h := historyTexts(alice, c.ID); len(h) != 1 {
		t.Fatalf("history after accept: %v", h)
	}
	alice.say(c.ID, "hi dave")
	eventually(t, "dave gets the answer", func() bool { return len(historyTexts(dave, c.ID)) == 2 })

	// Declining hides it for good.
	c2, err := directTo(erin, "alice@a.example")
	if err != nil {
		t.Fatal(err)
	}
	erin.say(c2.ID, "me too")
	eventually(t, "erin's request", func() bool { return len(requestsOf(alice)) == 1 })
	if st := alice.must("POST", "/v1/requests/"+c2.ID+"/decline", nil, nil); st != 204 {
		t.Fatalf("decline: %d", st)
	}
	erin.say(c2.ID, "hello?")
	if len(requestsOf(alice)) != 0 || listed(alice, c2.ID) {
		t.Fatal("declined request still shows")
	}
	if _, err := alice.call("POST", "/v1/requests/"+c2.ID+"/accept", nil, nil); err == nil {
		t.Fatal("accepted a declined request")
	}
}

// RQ3: contact rules decide who gets through.
func TestRQ3Rules(t *testing.T) {
	a, b, d, _ := reachTrio(t)
	alice := a.user("alice")
	bob, dave, erin, fred := b.user("bob"), d.user("dave"), d.user("erin"), d.user("fred")

	var rules struct {
		Reach    string
		Networks []struct {
			Network, Strangers string
			Contacts           bool
			Paired             *bool
		}
	}
	alice.must("GET", "/v1/me/contact-rules", nil, &rules)
	if rules.Reach != "open" || len(rules.Networks) < 1 || rules.Networks[0].Network != "hfcp" || rules.Networks[0].Strangers != "requests" {
		t.Fatalf("defaults: %+v", rules)
	}
	// Refusing strangers looks like no one, to a server that hasn't met alice.
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"strangers": "refuse"}}}, nil)
	_, gone := directTo(fred, "nobody@a.example")
	_, refused := directTo(fred, "alice@a.example")
	if gone == nil || refused == nil || gone.Status != refused.Status || gone.Code != refused.Code ||
		strings.ReplaceAll(gone.Msg, "nobody", "alice") != refused.Msg {
		t.Fatalf("refused differs from nobody: %+v vs %+v", refused, gone)
	}
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"strangers": "requests"}}}, nil)
	// An allowlisted address is delivered normally.
	alice.must("PUT", "/v1/me/contact-rules/allow", map[string]string{"network": "hfcp", "match": "dave@d.example"}, nil)
	c, _ := directTo(dave, "alice@a.example")
	dave.say(c.ID, "listed")
	eventually(t, "dave's chat delivered", func() bool { return listed(alice, c.ID) })
	// A paired server's people get through by default; with paired off, they're requests.
	cb, _ := directTo(bob, "alice@a.example")
	eventually(t, "bob's chat delivered", func() bool { return listed(alice, cb.ID) })
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"paired": false}}}, nil)
	g := bob.group("Later")
	bob.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	bob.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "alice@a.example"}, nil)
	// ...except that bob is a contact now (they share a chat).
	eventually(t, "bob's group delivered (contact)", func() bool { return listed(alice, g.ID) })
	// A domain entry.
	alice.must("PUT", "/v1/me/contact-rules/allow", map[string]string{"network": "hfcp", "match": "d.example"}, nil)
	ce, _ := directTo(erin, "alice@a.example")
	eventually(t, "erin's chat delivered (domain)", func() bool { return listed(alice, ce.ID) })
	alice.must("DELETE", "/v1/me/contact-rules/allow", map[string]string{"network": "hfcp", "match": "d.example"}, nil)
	// Once d.example knows alice exists, refusing still delivers nothing.
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"strangers": "refuse"}}}, nil)
	cf, err := directTo(fred, "alice@a.example")
	if err != nil {
		t.Fatal(err)
	}
	fred.say(cf.ID, "let me in")
	erin.say(ce.ID, "contact") // a contact: still delivered
	eventually(t, "erin's message", func() bool { return len(historyTexts(alice, ce.ID)) == 1 })
	if listed(alice, cf.ID) || len(requestsOf(alice)) != 0 {
		t.Fatal("a refused stranger got through")
	}
	// Bad input.
	if _, err := alice.call("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"strangers": "allow"}}}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("strangers allow on hfcp: %+v", err)
	}
	if _, err := alice.call("PUT", "/v1/me/contact-rules/allow", map[string]string{"network": "hfcp", "match": "not an address"}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("bad match: %+v", err)
	}
}

// RQ4: groups. A remote host adding you is a request unless they're allowed;
// a household member adding you never is; a replica admitting someone out of
// a member's reach makes that member leave.
func TestRQ4Groups(t *testing.T) {
	a, b, d, root := reachTrio(t)
	alice, carol, teen := a.user("alice"), a.user("carol"), a.user("teen")
	bob, dave := b.user("bob"), d.user("dave")
	setReach(t, root, "teen", "verified")

	g := dave.group("Open club")
	dave.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	dave.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "alice@a.example"}, nil)
	eventually(t, "a request for alice", func() bool { return len(requestsOf(alice)) == 1 })
	alice.must("POST", "/v1/requests/"+g.ID+"/accept", map[string]any{"allow": "addr"}, nil)
	eventually(t, "alice in the group", func() bool { return listed(alice, g.ID) })
	// alice (household) adds carol: no request.
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "carol"}, nil)
	eventually(t, "carol in the group", func() bool { return listed(carol, g.ID) })
	if len(requestsOf(carol)) != 0 {
		t.Fatal("a household member's add became a request")
	}
	// The accepted allow entry lets dave's next group straight in.
	g2 := dave.group("Second")
	dave.must("PATCH", "/v1/conversations/"+g2.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	dave.must("POST", "/v1/conversations/"+g2.ID+"/members", map[string]any{"addr": "alice@a.example"}, nil)
	eventually(t, "dave's second group delivered", func() bool { return listed(alice, g2.ID) })

	// teen (verified) in bob's group on B; bob admits dave (open tier): teen leaves.
	h := bob.group("Mixed")
	bob.must("PATCH", "/v1/conversations/"+h.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	bob.must("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "teen@a.example"}, nil)
	eventually(t, "teen in bob's group", func() bool { return listed(teen, h.ID) })
	bob.must("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "dave@d.example"}, nil)
	eventually(t, "teen leaves", func() bool { return !listed(teen, h.ID) })
	eventually(t, "B sees teen leave", func() bool {
		c, _ := convOn(bob, h.ID)
		for _, m := range c.Members {
			if m.Addr == "teen@a.example" {
				return false
			}
		}
		return true
	})
}

// RE7: the migration gives XMPP contacts and their events the xmpp: key.
func TestRE7MigrationKeys(t *testing.T) {
	ctx := context.Background()
	name := "hfcp_re7_" + strings.ReplaceAll(t.Name(), "/", "_")
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	admin.Exec(ctx, `DROP DATABASE IF EXISTS `+strings.ToLower(name)+` WITH (FORCE)`)
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+strings.ToLower(name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+strings.ToLower(name)+` WITH (FORCE)`)
	})
	pool, err := pgxpool.New(ctx, dbURL(strings.ToLower(name)))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	before := fstest.MapFS{}
	names, _ := fs.Glob(migrations.FS, "*.sql")
	for _, n := range names {
		if n < "0010" {
			b, _ := fs.ReadFile(migrations.FS, n)
			before[n] = &fstest.MapFile{Data: b}
		}
	}
	if err := store.Migrate(ctx, pool, before); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, localpart, display_name, password_hash, domain, network, trust) VALUES ('u_x', 'bob@x.test', 'Bob', '', 'x.test', 'xmpp', 'open')`,
		`INSERT INTO users (id, localpart, display_name, password_hash, domain, network, trust) VALUES ('u_h', 'bob@h.test', 'Bob', '', 'h.test', 'hfcp', 'open')`,
		`INSERT INTO users (id, localpart, display_name, password_hash) VALUES ('u_a', 'alice', 'Alice', '')`,
		`INSERT INTO events (seq, user_id, type, data) VALUES (1, 'u_a', 'member.added', '{"addr":"bob@x.test","by":"alice"}'),
			(2, 'u_a', 'member.added', '{"addr":"bob@h.test","by":"bob@x.test"}')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := store.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	var x, h, e1, e2 string
	pool.QueryRow(ctx, `SELECT localpart FROM users WHERE id='u_x'`).Scan(&x)
	pool.QueryRow(ctx, `SELECT localpart FROM users WHERE id='u_h'`).Scan(&h)
	pool.QueryRow(ctx, `SELECT data::text FROM events WHERE seq=1`).Scan(&e1)
	pool.QueryRow(ctx, `SELECT data::text FROM events WHERE seq=2`).Scan(&e2)
	if x != "xmpp:bob@x.test" || h != "bob@h.test" {
		t.Fatalf("keys: %q %q", x, h)
	}
	if !strings.Contains(e1, `"addr": "xmpp:bob@x.test"`) || !strings.Contains(e1, `"by": "alice"`) ||
		!strings.Contains(e2, `"addr": "bob@h.test"`) || !strings.Contains(e2, `"by": "xmpp:bob@x.test"`) {
		t.Fatalf("events: %s / %s", e1, e2)
	}
	var reach string
	if err := pool.QueryRow(ctx, `SELECT reach FROM users WHERE id='u_a'`).Scan(&reach); err != nil || reach != "open" {
		t.Fatalf("default reach %q %v", reach, errors.Unwrap(err))
	}
}
