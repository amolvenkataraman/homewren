// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Security review fixes, part 1 (docs/09-DECISIONS.md): federation, reach
// and requests, and external links serving only the household (spec
// §6.11). Each test reproduces a finding of the review; the SEC1 items in
// docs/02-PROTOTYPE-TODAY.md list them. XMPP cases are in
// internal/xmpp/security_test.go.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"homewren/internal/fed"
	"homewren/internal/ids"
	"homewren/internal/store"
)

// sameAsMissing fails unless err is exactly the answer for a missing user
// (the same status, code and message, but for the name).
func sameAsMissing(t *testing.T, what string, err, missing *apiErr, name, missingName string) {
	t.Helper()
	if err == nil || missing == nil || err.Status != missing.Status || err.Code != missing.Code ||
		strings.ReplaceAll(missing.Msg, missingName, name) != err.Msg {
		t.Fatalf("%s differs from a missing user: %+v vs %+v", what, err, missing)
	}
}

func userOf(t *testing.T, e *env, lp string) store.User {
	t.Helper()
	var u store.User
	if err := e.pool.QueryRow(context.Background(), `SELECT id, localpart, display_name FROM users WHERE localpart=$1`, lp).
		Scan(&u.ID, &u.Addr, &u.DisplayName); err != nil {
		t.Fatalf("user %s: %v", lp, err)
	}
	return u
}

func storedCount(e *env, convID string) int {
	var n int
	e.pool.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE conv_id=$1`, convID).Scan(&n)
	return n
}

func feedMsg(t *testing.T, st *store.Store, peer, convID string, seq, n int64, from, text string) error {
	t.Helper()
	m := store.Message{ID: ids.New(ids.Message), Conv: convID, N: n, From: store.From{Addr: from}, Type: "msg.text",
		Body: &store.Body{Text: text}, TS: store.TS{Recv: time.Now()}}
	data, _ := json.Marshal(m)
	_, err := st.ApplyFedEvent(context.Background(), peer, store.Event{Seq: seq, Type: "msg.new", Conv: &convID, Data: data})
	return err
}

// SEC1 C1: a stranger server can't make a replica out of two of our people
// (or of our person and someone it doesn't host), so it can't take over
// their direct chat, and its feed can't put words in anyone's mouth.
func TestSEC1C1ReplicaHijack(t *testing.T) {
	a, _, d, _ := reachTrio(t)
	alice, carol := a.user("alice"), a.user("carol")
	d.user("dave")
	ctx := context.Background()
	snap := func(typ string, addrs ...string) *store.Conversation {
		c := &store.Conversation{ID: ids.New(ids.Conversation), Type: typ, Federation: "on", History: "joined", CreatedAt: time.Now()}
		for _, x := range addrs {
			c.Members = append(c.Members, store.Member{Addr: x, Role: "owner"})
		}
		return c
	}
	for _, c := range []*store.Conversation{
		snap("direct", "alice@a.example", "carol@a.example"),               // two of ours
		snap("direct", "alice@a.example", "bob@b.example"),                 // ours and a paired server's
		snap("group", "alice@a.example", "bob@b.example"),                  // nobody from the host
		snap("direct", "alice@a.example", "dave@d.example", "x@d.example"), // not a pair
	} {
		if _, err := a.st.CreateReplica(ctx, "d.example", c, ""); err == nil {
			t.Fatalf("replica %s %v accepted", c.Type, c.Members)
		}
		if _, ok := convOn(alice, c.ID); ok {
			t.Fatalf("alice sees the forged %s", c.Type)
		}
	}
	// A replica that holds the pair's direct key (made before this fix) is
	// never reused for the household's own chat.
	pair := []string{alice.user.ID, carol.user.ID}
	sort.Strings(pair)
	bad := ids.New(ids.Conversation)
	if _, err := a.pool.Exec(ctx, `INSERT INTO conversations (id, type, host, federation, direct_key) VALUES ($1, 'direct', 'd.example', 'on', $2)`,
		bad, pair[0]+"|"+pair[1]); err != nil {
		t.Fatal(err)
	}
	if c := alice.direct(carol); c.ID == bad || c.Host != nil {
		t.Fatalf("alice's chat with carol is the stranger's replica: %+v", c)
	}
	// A real direct replica (dave and alice): only dave's messages count.
	real := snap("direct", "alice@a.example", "dave@d.example")
	if _, err := a.st.CreateReplica(ctx, "d.example", real, ""); err != nil {
		t.Fatal(err)
	}
	for i, from := range []string{"carol@a.example", "alice@a.example", "bob@b.example"} {
		feedMsg(t, a.st, "d.example", real.ID, int64(100+i), int64(i+1), from, "forged")
	}
	if n := storedCount(a.env, real.ID); n != 0 {
		t.Fatalf("%d forged messages stored", n)
	}
	if err := feedMsg(t, a.st, "d.example", real.ID, 200, 4, "dave@d.example", "hello"); err != nil || storedCount(a.env, real.ID) != 1 {
		t.Fatalf("dave's own message: %v", err)
	}
}

// SEC1 H1: bridged people and bots (a bridge's own user too) can't be
// reached from other servers: they answer like nobody, and a replica never
// takes them in.
func TestSEC1H1BridgedUnreachable(t *testing.T) {
	a, _, d, root := reachTrio(t)
	a.user("alice")
	br := discordBridge(a.env, root)
	br.putUser("discord/friend", "Friend", "r1")
	dave := d.user("dave")
	_, missing := directTo(dave, "nobody@a.example")
	for _, who := range []string{"discord/friend", "*discord/alice"} {
		_, err := directTo(dave, who+"@a.example")
		sameAsMissing(t, who, err, missing, who, "nobody")
	}
	c := &store.Conversation{ID: ids.New(ids.Conversation), Type: "group", Federation: "on", History: "joined", CreatedAt: time.Now(),
		Members: []store.Member{{Addr: "dave@d.example", Role: "owner"}, {Addr: "alice@a.example", Role: "member"}, {Addr: "discord/friend@a.example", Role: "member"}}}
	if _, err := a.st.CreateReplica(context.Background(), "d.example", c, ""); err != nil {
		t.Fatal(err)
	}
	var n int
	a.pool.QueryRow(context.Background(), `SELECT count(*) FROM members mb JOIN users u ON u.id = mb.user_id WHERE mb.conv_id=$1 AND u.kind <> 'person'`, c.ID).Scan(&n)
	if n != 0 {
		t.Fatal("a replica took in a bridged person")
	}
}

// SEC1 H2: a held request can't be accepted once it is out of the person's
// reach; lowering reach ends it like the rest.
func TestSEC1H2AcceptAfterReachLowered(t *testing.T) {
	a, _, d, root := reachTrio(t)
	alice, dave := a.user("alice"), d.user("dave")
	c, err := directTo(dave, "alice@a.example")
	if err != nil {
		t.Fatal(err)
	}
	dave.say(c.ID, "hi")
	eventually(t, "alice's request", func() bool { return len(requestsOf(alice)) == 1 })
	setReach(t, root, "alice", "verified")
	if _, err := alice.call("POST", "/v1/requests/"+c.ID+"/accept", nil, nil); err == nil {
		t.Fatal("accepted a request from outside alice's reach")
	}
	if listed(alice, c.ID) || len(requestsOf(alice)) != 0 {
		t.Fatal("the out-of-reach request is still there")
	}
}

// SEC1 H3: a replica seen for the first time applies every member's reach
// against everyone already in it.
func TestSEC1H3ReplicaReachOnCreate(t *testing.T) {
	a, b, d, root := reachTrio(t)
	teen, bob := a.user("teen"), b.user("bob")
	d.user("dave")
	setReach(t, root, "teen", "verified")
	g := bob.group("Mixed")
	bob.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	bob.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "dave@d.example"}, nil)
	bob.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "teen@a.example"}, nil)
	eventually(t, "B sees teen leave", func() bool {
		c, _ := convOn(bob, g.ID)
		for _, m := range c.Members {
			if m.Addr == "teen@a.example" {
				return false
			}
		}
		return true
	})
	if listed(teen, g.ID) || len(requestsOf(teen)) != 0 {
		t.Fatal("teen is in a group with someone outside her reach")
	}
}

// heldInGroup: alice's group on A, open to any server, with dave (D) in
// it; dave adds erin@a.example, a stranger to her, so erin is held.
func heldInGroup(t *testing.T) (a, d *fedServer, root, alice, erin, dave *client, g store.Conversation) {
	t.Helper()
	a, _, d, root = reachTrio(t)
	alice, erin, dave = a.user("alice"), a.user("erin"), d.user("dave")
	g = alice.group("Club")
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on", "federation_peers": "any"}, nil)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "dave@d.example"}, nil)
	eventually(t, "dave's request", func() bool { return len(requestsOf(dave)) == 1 })
	dave.must("POST", "/v1/requests/"+g.ID+"/accept", nil, nil)
	eventually(t, "dave in the group", func() bool { return listed(dave, g.ID) })
	dave.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "erin@a.example"}, nil)
	eventually(t, "erin's request", func() bool { return len(requestsOf(erin)) == 1 })
	return
}

func hasMember(c store.Conversation, addr string) bool {
	for _, m := range c.Members {
		if m.Addr == addr {
			return true
		}
	}
	return false
}

// SEC1 H4: to someone on another server, a refused, out-of-reach or
// disabled account is exactly like a missing one, and a held request shows
// nothing to anyone until it is accepted.
func TestSEC1H4RemoteAddLooksLikeNobody(t *testing.T) {
	a, _, root, alice, erin, dave, g := heldInGroup(t)
	a.user("kid")
	shy := a.user("shy")
	a.user("gone")
	setReach(t, root, "kid", "local")
	shy.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"strangers": "refuse"}}}, nil)
	root.must("PATCH", "/v1/admin/users/gone", map[string]any{"disabled": true}, nil)
	add := func(addr string) *apiErr {
		_, err := dave.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": addr}, nil)
		return err
	}
	missing := add("nobody@a.example")
	for _, who := range []string{"kid", "shy", "gone"} {
		sameAsMissing(t, who, add(who+"@a.example"), missing, who, "nobody")
	}
	if c, _ := convOn(alice, g.ID); hasMember(c, "shy@a.example") || hasMember(c, "erin@a.example") || hasMember(c, "kid@a.example") {
		t.Fatalf("alice sees refused or held people: %+v", c.Members)
	}
	if c, _ := convOn(dave, g.ID); hasMember(c, "erin@a.example") {
		t.Fatalf("dave sees erin while she is held: %+v", c.Members)
	}
	// The household still hears why (reach.denied).
	if _, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "kid"}, nil); err == nil || err.Code != store.CodeReachDenied {
		t.Fatalf("household add of kid: %+v", err)
	}
	erin.must("POST", "/v1/requests/"+g.ID+"/accept", nil, nil)
	if c, _ := convOn(alice, g.ID); !hasMember(c, "erin@a.example") {
		t.Fatalf("alice doesn't see erin after she accepted: %+v", c.Members)
	}
	eventually(t, "dave sees erin", func() bool { c, _ := convOn(dave, g.ID); return hasMember(c, "erin@a.example") })
}

// SEC1 M2: typing and ephemeral messages never reach a held member, nor
// come from one; calls don't ring them.
func TestSEC1M2HeldGetNoTypingOrCalls(t *testing.T) {
	a, _, _, alice, erin, _, g := heldInGroup(t)
	ctx := context.Background()
	if _, _, err := a.st.Typing(ctx, erin.user, g.ID); err == nil {
		t.Fatal("a held member can type")
	}
	_, others, err := a.st.Typing(ctx, alice.user, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := false
	in := &store.SendInput{Txn: "e1", Type: "msg.text", Body: &store.Body{Text: "psst"}, Persist: &f}
	_, members, err := a.st.Ephemeral(ctx, alice.user, alice.device, g.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range append(others, members...) {
		if id == erin.user.ID {
			t.Fatal("typing or an ephemeral message reaches a held member")
		}
	}
	if _, _, err := a.st.Ephemeral(ctx, erin.user, erin.device, g.ID, in); err == nil {
		t.Fatal("a held member sent an ephemeral message")
	}
	// Calls: alice removes dave, so only held erin is left with her.
	alice.must("DELETE", "/v1/conversations/"+g.ID+"/members/dave@d.example", nil, nil)
	if _, err := a.st.StartCall(ctx, alice.user, alice.device, g.ID, "audio", ""); err == nil {
		t.Fatal("a call rings a held member")
	}
}

// SEC1 M4: a request holds at most 20 messages over HFCP federation too.
func TestSEC1M4RequestCapOverFederation(t *testing.T) {
	a, _, d, _ := reachTrio(t)
	alice, dave := a.user("alice"), d.user("dave")
	c, err := directTo(dave, "alice@a.example")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < store.MaxHeldMessages+5; i++ {
		dave.say(c.ID, fmt.Sprintf("flood %d", i))
	}
	eventually(t, "alice's request", func() bool { rs := requestsOf(alice); return len(rs) == 1 && rs[0].Count >= store.MaxHeldMessages })
	time.Sleep(700 * time.Millisecond)
	if n := storedCount(a.env, c.ID); n != store.MaxHeldMessages {
		t.Fatalf("A holds %d messages of a request", n)
	}
}

// SEC1 low: GET /fed/users takes no xmpp: as, and answers no faster for a
// missing user; a bridge can't look up the household.
func TestSEC1LowFedUsersAndLookup(t *testing.T) {
	a, _, d, root := reachTrio(t)
	a.user("alice")
	seed, err := d.st.Secret(context.Background(), "fed_key", fed.NewSeed)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := fed.IdentityFromSeed(seed)
	if st, code := signedGet(t, a, id, "d.example", "/fed/users/alice?as=xmpp:dave@d.example"); st != 400 || code != "bad_request" {
		t.Fatalf("as with a scheme: %d %s", st, code)
	}
	start := time.Now()
	if st, _ := signedGet(t, a, id, "d.example", "/fed/users/nobody?as=dave@d.example"); st != 404 {
		t.Fatalf("missing user: %d", st)
	}
	if took := time.Since(start); took < 20*time.Millisecond {
		t.Fatalf("a missing user answered in %v", took)
	}
	br := discordBridge(a.env, root)
	br.putUser("discord/friend", "Friend", "r1")
	if _, err := br.call("GET", "/v1/lookup?addr=alice", "", nil, nil); err == nil {
		t.Fatal("a bridge looked up a household member")
	}
	if _, err := br.call("GET", "/v1/lookup?addr=alice", "discord/friend", nil, nil); err == nil {
		t.Fatal("a bridge acting as a bridged person looked up a household member")
	}
}

// SEC1 §6.11: external links serve the household. No direct chat between
// two external parties, and a group with people from outside keeps an
// owner from this server.
func TestSEC1_ExternalRelay(t *testing.T) {
	a, b, _, root := reachTrio(t)
	alice, carol := a.user("alice"), a.user("carol")
	b.user("bob")
	ctx := context.Background()
	br := discordBridge(a.env, root)
	br.putUser("discord/friend", "Friend", "r1")
	friend := userOf(t, a.env, "discord/friend")
	dave, err := a.st.UpsertRemoteUser(ctx, store.RemoteUser{Addr: "dave@d.example", Network: store.NetworkHFCP, Trust: store.TrustOpen})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.UpsertRemoteUser(ctx, store.RemoteUser{Addr: "bob@b.example", Network: store.NetworkHFCP, Trust: store.TrustPaired}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.UpsertRemoteUser(ctx, store.RemoteUser{Addr: "erin@x.example", Network: store.NetworkXMPP, Trust: store.TrustOpen}); err != nil {
		t.Fatal(err)
	}
	// A bridged person with someone on another server, two remote people.
	if _, _, _, err := a.st.CreateConversation(ctx, friend, "direct", []string{"bob@b.example"}, nil); err == nil {
		t.Fatal("a direct chat between a bridged person and a remote one")
	}
	if _, _, _, err := a.st.CreateConversation(ctx, dave, "direct", []string{"xmpp:erin@x.example"}, nil); err == nil {
		t.Fatal("a direct chat between two remote people")
	}
	// A household person with either: fine.
	if _, _, _, err := a.st.CreateConversation(ctx, alice.user, "direct", []string{"discord/friend"}, nil); err != nil {
		t.Fatal(err)
	}
	// A bridged person can't own a group (it would relay for nobody here).
	if _, _, _, err := a.st.CreateConversation(ctx, friend, "group", []string{"alice"}, nil); err == nil {
		t.Fatal("a bridged person owns a group")
	}
	// The last household owner can't leave people from outside on their own.
	h := alice.group("Mixed", carol)
	alice.must("PATCH", "/v1/conversations/"+h.ID, map[string]any{"federation": "on"}, nil)
	alice.must("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "bob@b.example"}, nil)
	if _, err := alice.call("DELETE", "/v1/conversations/"+h.ID+"/members/alice", nil, nil); err == nil || err.Status != 403 {
		t.Fatalf("the last household owner left a federated group: %+v", err)
	}
	alice.must("PATCH", "/v1/conversations/"+h.ID, map[string]any{"federation": "locked"}, nil)
	alice.must("DELETE", "/v1/conversations/"+h.ID+"/members/alice", nil, nil)
}
