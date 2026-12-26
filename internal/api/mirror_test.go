// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homewren/internal/api"
	"homewren/internal/config"
	"homewren/internal/mirror"
	"homewren/internal/store"
)

// Status outside this server (spec §6.12, §10.3, §12.10).

// recorder stands in for the way out: everything that would leave.
type recorder struct {
	mu   sync.Mutex
	got  []string // "alice online bob@b.example"
	fail bool
}

func (r *recorder) send(_ context.Context, domain string, sts []mirror.Status) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return errors.New("unreachable")
	}
	for _, s := range sts {
		r.got = append(r.got, s.As+" "+s.State+" "+s.To)
	}
	return nil
}

func (r *recorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.got, ", ")
}

// is waits for exactly want, then makes sure nothing follows.
func (r *recorder) is(t *testing.T, want ...string) {
	t.Helper()
	w := strings.Join(want, ", ")
	for end := time.Now().Add(5 * time.Second); r.all() != w && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)
	if g := r.all(); g != w {
		t.Fatalf("sent %q\nwant %q", g, w)
	}
}

func (c *client) online(t *testing.T) *pws {
	t.Helper()
	w := c.pws(0)
	w.send(map[string]any{"op": "presence", "active": true})
	w.presence("presence.snapshot", nil)
	return w
}

// waitPeerFeatures: a has learned that domain takes statuses.
func waitPeerFeatures(t *testing.T, a *fedServer, domain string) {
	t.Helper()
	eventually(t, "features of "+domain, func() bool {
		p, _, _ := a.st.FedPeer(context.Background(), domain)
		return strings.Contains(strings.Join(p.Features, ","), "presence")
	})
}

// mirrorPair: alice on A has a direct chat with bob on B, and what A would
// tell B is recorded.
func mirrorPair(t *testing.T) (a, b *fedServer, alice, bob *client, conv store.Conversation, rec *recorder) {
	a, b, alice, bob = fedPair(t)
	alice.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"paired": true}}}, nil)
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"bob@b.example"}}, &conv)
	waitPeerFeatures(t, a, "b.example")
	rec = &recorder{}
	a.api.Mirror().SetSender(store.ShareHFCP, rec.send)
	return
}

// MS1. Online, idle, dnd and offline go to a paired server; invisible is
// offline there, and nothing tells the two apart.
func TestMS1StatesAndInvisible(t *testing.T) {
	_, _, alice, _, _, rec := mirrorPair(t)
	w := alice.online(t)
	rec.is(t, "alice online bob@b.example")
	w.send(map[string]any{"op": "presence", "active": false})
	rec.is(t, "alice online bob@b.example", "alice idle bob@b.example")
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, nil)
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "invisible"}, nil)
	eventually(t, "offline", func() bool { return strings.HasSuffix(rec.all(), "alice offline bob@b.example") })
	n := len(rec.got)
	// Whatever an invisible person does shows nothing.
	w.send(map[string]any{"op": "presence", "active": true})
	w.send(map[string]any{"op": "presence", "active": false})
	w2 := alice.online(t)
	time.Sleep(300 * time.Millisecond)
	w2.close()
	w.close()
	time.Sleep(600 * time.Millisecond)
	if len(rec.got) != n {
		t.Fatalf("an invisible person's activity went out: %s", rec.all())
	}
	// Coming online while invisible: nothing at all.
	alice.online(t)
	time.Sleep(400 * time.Millisecond)
	if len(rec.got) != n {
		t.Fatalf("invisible leaked: %s", rec.all())
	}
	for _, g := range rec.got {
		if strings.Contains(g, "invisible") {
			t.Fatal("the word itself went out")
		}
	}
}

// MS2. The lock worsens (a Cloudflare proxy seen in front of the peer):
// offline once, then nothing; it recovers: the state again.
func TestMS2LockWorsens(t *testing.T) {
	_, b, alice, _, _, rec := mirrorPair(t)
	// B's own answers say what is in front of it: each poll of its feed looks.
	var proxied atomic.Bool
	direct := b.tls.Config.Handler
	b.tls.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if proxied.Load() {
			w.Header().Set("CF-Ray", "8f0a1b2c3d4e5f60-YYZ")
		}
		direct.ServeHTTP(w, r)
	})
	w := alice.online(t)
	rec.is(t, "alice online bob@b.example")
	proxied.Store(true)
	rec.is(t, "alice online bob@b.example", "alice offline bob@b.example")
	w.send(map[string]any{"op": "presence", "active": false})
	w.send(map[string]any{"op": "presence", "active": true})
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, nil)
	rec.is(t, "alice online bob@b.example", "alice offline bob@b.example")
	var sh store.Sharing
	alice.must("GET", "/v1/me/status-sharing", nil, &sh)
	if len(sh.Connections) != 1 || sh.Connections[0].Shared || sh.Connections[0].Level != "compromised" || sh.Connections[0].Why == "" {
		t.Fatalf("%+v", sh)
	}
	proxied.Store(false)
	rec.is(t, "alice online bob@b.example", "alice offline bob@b.example", "alice dnd bob@b.example")
}

// MS3. A red connection from the start never gets anything; nor does a
// chat with a red path that also has a good server in it.
func TestMS3NeverOverRed(t *testing.T) {
	a, _, alice, bob := fedPair(t)
	rec := &recorder{}
	a.api.Mirror().SetSender(store.ShareHFCP, rec.send)
	waitPeerFeatures(t, a, "b.example")
	br := discordBridge(a.env, a.login("root", "bridges"))
	br.putUser("discord/dave", "Dave", "4242")
	alice.online(t)
	// The only chat with Bob is a group that Discord also reaches.
	g := sharedGroup(t, alice, bob)
	if _, err := a.pool.Exec(context.Background(), `UPDATE conversations SET bridge_id=$2 WHERE id=$1`, g.ID, br.bridge.ID); err != nil {
		t.Fatal(err)
	}
	// (The group's own events may have been worked out before the update.)
	time.Sleep(700 * time.Millisecond)
	rec.mu.Lock()
	rec.got = nil
	rec.mu.Unlock()
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, nil)
	rec.is(t)
}

// MS4. The person's switch, and the contact's place in it: no accepted
// chat, no status.
func TestMS4SwitchAndStrangers(t *testing.T) {
	a, b, alice, _, _, rec := mirrorPair(t)
	alice.online(t)
	rec.is(t, "alice online bob@b.example")
	var sh store.Sharing
	alice.must("PUT", "/v1/me/status-sharing", map[string]any{"enabled": false}, &sh)
	if sh.Enabled || len(sh.Connections) != 1 || sh.Connections[0].Shared {
		t.Fatalf("%+v", sh)
	}
	rec.is(t, "alice online bob@b.example", "alice offline bob@b.example")
	alice.must("PUT", "/v1/me/status-sharing", map[string]any{"enabled": true}, &sh)
	if !sh.Enabled || !sh.Connections[0].Shared || sh.Connections[0].Kind != "hfcp" || sh.Connections[0].Level != "secure" {
		t.Fatalf("%+v", sh)
	}
	rec.is(t, "alice online bob@b.example", "alice offline bob@b.example", "alice online bob@b.example")

	// Charlie on B writes to Dave on A, who holds strangers as requests:
	// Dave's status doesn't reach Charlie until Dave accepts.
	dave := a.user("dave")
	dave.must("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"hfcp": map[string]any{"paired": false, "strangers": "requests"}}}, nil)
	charlie := b.user("charlie")
	var dc store.Conversation
	charlie.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"dave@a.example"}}, &dc)
	charlie.say(dc.ID, "hello")
	var reqs []struct {
		Conv struct{ ID string } `json:"conv"`
	}
	eventually(t, "the request", func() bool { dave.must("GET", "/v1/requests", nil, &reqs); return len(reqs) == 1 })
	dave.online(t)
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(rec.all(), "dave") {
		t.Fatalf("a stranger saw a status: %s", rec.all())
	}
	dave.must("POST", "/v1/requests/"+reqs[0].Conv.ID+"/accept", nil, nil)
	eventually(t, "dave's status", func() bool { return strings.HasSuffix(rec.all(), "dave online charlie@b.example") })

	// Bridges and bots have no switch.
	br := discordBridge(a.env, a.login("root", "bridges"))
	if st, _ := br.call("GET", "/v1/me/status-sharing", "", nil, nil); st != 403 {
		t.Fatalf("a bridge's own switch: %d", st)
	}
}

// MS5. A send that fails is tried again with the latest state, and
// stopping the server says offline.
func TestMS5RetryAndStop(t *testing.T) {
	a, _, alice, _, _, rec := mirrorPair(t)
	rec.mu.Lock()
	rec.fail = true
	rec.mu.Unlock()
	alice.online(t)
	time.Sleep(200 * time.Millisecond)
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, nil)
	time.Sleep(200 * time.Millisecond)
	rec.mu.Lock()
	rec.fail = false
	rec.mu.Unlock()
	rec.is(t, "alice dnd bob@b.example")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.api.Mirror().Stop(ctx)
	rec.is(t, "alice dnd bob@b.example", "alice offline bob@b.example")
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "auto"}, nil)
	rec.is(t, "alice dnd bob@b.example", "alice offline bob@b.example")
}

// MS6. End to end between two servers: Bob sees Alice, only people in a
// chat with her do, and it goes when she does.
func TestMS6BetweenServers(t *testing.T) {
	a, b, alice, bob := fedPair(t)
	eve := b.user("eve")
	var conv store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"bob@b.example"}}, &conv)
	waitPeerFeatures(t, a, "b.example")
	eventually(t, "the chat on B", func() bool { _, ok := convOn(bob, conv.ID); return ok })
	bw, ew := bob.online(t), eve.online(t)
	aw := alice.online(t)
	raw := bw.presence("presence", func(b json.RawMessage) bool { return strings.Contains(string(b), "alice@a.example") })
	if string(raw) != `{"addr":"alice@a.example","state":"online"}` {
		t.Fatalf("too much came across: %s", raw)
	}
	var snap presSnap
	bob.must("GET", "/v1/presence", nil, &snap)
	if snap.state("alice@a.example") != "online" {
		t.Fatalf("%+v", snap)
	}
	eve.must("GET", "/v1/presence", nil, &snap)
	if snap.state("alice@a.example") != "offline" {
		t.Fatal("someone without a chat sees her")
	}
	ew.quietFor("alice@a.example", 200*time.Millisecond)
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "invisible"}, nil)
	bw.of("alice@a.example", "offline")
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "auto"}, nil)
	bw.of("alice@a.example", "online")
	// Pausing the peer on B ends what B shows.
	b.login("boss", "x").must("PATCH", "/v1/admin/federation/peers/a.example", map[string]any{"status": "disabled"}, nil)
	bw.of("alice@a.example", "offline")
	aw.close()

	// A server speaks only for its own people.
	if err := api.FedPresenceProbe(a.api, "b.example", `{"people":[{"as":"bob@b.example","state":"online","to":["eve"]}]}`); err == nil {
		t.Fatal("accepted another server's person")
	}
}

// MS7. A bridge learns its owner's status only if its lock allows it.
func TestMS7BridgeOwner(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.Domain = "home.example" })
	alice := e.user("alice")
	bob := e.user("bob")
	state := func(b *fakeBridge, q string) string {
		t.Helper()
		var out map[string]string
		b.must("GET", "/v1/bridge/owner/presence"+q, "", nil, &out)
		if len(out) != 1 {
			t.Fatalf("more than a state: %v", out)
		}
		return out["state"]
	}
	mx := e.registerBridge(alice, map[string]any{"net": "matrix", "name": "Matrix", "federated": true, "reaches": []string{"localhost"}})
	dc := discordBridge(e, alice)
	alice.online(t)
	eventually(t, "online", func() bool { return state(mx, "") == "online" })
	if s := state(dc, ""); s != "offline" {
		t.Fatalf("Discord learned %q", s)
	}
	// The long poll answers when it changes.
	got := make(chan string, 1)
	go func() { got <- state(mx, "?known=online&timeout=20") }()
	time.Sleep(200 * time.Millisecond)
	bob.say(bob.direct(alice).ID, "unrelated")
	select {
	case s := <-got:
		t.Fatalf("answered %q without a change", s)
	case <-time.After(200 * time.Millisecond):
	}
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, nil)
	select {
	case s := <-got:
		if s != "dnd" {
			t.Fatalf("got %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the long poll missed the change")
	}
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "invisible"}, nil)
	eventually(t, "invisible is offline", func() bool { return state(mx, "") == "offline" })
	alice.must("PUT", "/v1/me/status", map[string]any{"status": "auto"}, nil)
	eventually(t, "online again", func() bool { return state(mx, "") == "online" })

	// A room whose servers aren't known yet, then a good one, then one with
	// a big-tech-grade server in it: the whole connection stops.
	mx.putUser("matrix/dave", "Dave", "@dave:friends.example")
	p := mx.portal("group", "Room", "alice", "!room:friends.example", "matrix/dave")
	eventually(t, "unknown servers", func() bool { return state(mx, "") == "offline" })
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", map[string]any{"servers": []string{"friends.example"}}, nil)
	eventually(t, "a good room", func() bool { return state(mx, "") == "online" })
	mx.must("PUT", "/v1/bridge/conversations/"+p.ID+"/servers", "", map[string]any{"servers": []string{"friends.example", "matrix.org"}, "encrypted": true}, nil)
	eventually(t, "an amber room", func() bool { return state(mx, "") == "offline" })
	var sh store.Sharing
	alice.must("GET", "/v1/me/status-sharing", nil, &sh)
	if len(sh.Connections) != 2 {
		t.Fatalf("%+v", sh)
	}
	for _, c := range sh.Connections {
		if c.Shared || c.Kind != "bridge" || c.Why == "" {
			t.Fatalf("%+v", c)
		}
	}
	// People can't use it.
	if st, _ := alice.call("GET", "/v1/bridge/owner/presence", nil, nil); st != 403 {
		t.Fatalf("a person: %d", st)
	}
}
