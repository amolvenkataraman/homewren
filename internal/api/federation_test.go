// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

// Acceptance tests A40-A49: federation between two in-process servers (spec
// §12), each with its own database, talking to each other over real TLS.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"homewren/internal/api"
	"homewren/internal/config"
	"homewren/internal/fed"
	"homewren/internal/store"
)

// fedServer is a test server with a domain, federation on, and a TLS
// listener for server-to-server traffic (clients use the plain test listener).
type fedServer struct {
	*env
	domain string
	tls    *httptest.Server
	roots  *x509.CertPool
	stop   context.CancelFunc
	disc   map[string]string // domain -> discovery URL, for the open tier
	acq    time.Duration     // FedOptions.Acquaintance
}

func newFedServer(t *testing.T, domain string) *fedServer {
	t.Helper()
	return newFedServerMode(t, domain, "closed")
}

func newFedServerMode(t *testing.T, domain, mode string, opts ...func(*env)) *fedServer {
	t.Helper()
	e := newEnv(t, func(c *config.Config) { c.Domain = domain })
	for _, o := range opts {
		o(e)
	}
	f := &fedServer{env: e, domain: domain, disc: map[string]string{}}
	f.tls = httptest.NewUnstartedServer(e.api)
	f.tls.StartTLS()
	t.Cleanup(f.tls.Close)
	f.roots = x509.NewCertPool()
	f.roots.AddCert(f.tls.Certificate()) // every httptest TLS server shares this test certificate
	f.start(mode)
	return f
}

// start turns federation on (again) with a fresh api.Server on the same
// database, as a restarted process would.
func (f *fedServer) start(mode string) {
	f.t.Helper()
	again := f.stop != nil
	if again {
		f.stop()
		time.Sleep(100 * time.Millisecond)
		f.api = api.New(f.cfg, f.st, testHub(), f.disk)
		f.srv.Config.Handler = f.api
		f.tls.Config.Handler = f.api
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.stop = cancel
	f.t.Cleanup(cancel)
	if again {
		runMirror(ctx, f.api)
	}
	err := f.api.EnableFederation(ctx, api.FedOptions{Mode: mode, URL: f.tls.URL + "/v1", RootCAs: f.roots,
		PollTimeout: 2 * time.Second, Acquaintance: f.acq, DiscoveryURL: func(d string) string { return f.disc[d] },
		OpenAllowPrivate: true}) // test servers listen on 127.0.0.1
	if err != nil {
		f.t.Fatal(err)
	}
}

// pairServers pairs b with a through an invite made by a's admin.
func pairServers(t *testing.T, a, b *fedServer, adminA, adminB *client) (string, string) {
	t.Helper()
	var inv struct {
		Invite      string
		Fingerprint string
	}
	if st := adminA.must("POST", "/v1/admin/federation/invites", map[string]any{}, &inv); st != 201 {
		t.Fatalf("invite: %d", st)
	}
	var pb struct {
		Domain, SAS, Status, Trust, Fingerprint string
	}
	adminB.must("POST", "/v1/admin/federation/peers", map[string]any{"invite": inv.Invite}, &pb)
	if pb.Domain != a.domain || pb.Trust != "paired" || pb.Fingerprint != inv.Fingerprint {
		t.Fatalf("B's peer record: %+v (invite fingerprint %s)", pb, inv.Fingerprint)
	}
	var pa []struct{ Domain, SAS, Trust string }
	adminA.must("GET", "/v1/admin/federation/peers", nil, &pa)
	if len(pa) != 1 || pa[0].Domain != b.domain {
		t.Fatalf("A's peers: %+v", pa)
	}
	return pa[0].SAS, pb.SAS
}

// fedPair makes two paired servers, a.example and b.example, with an admin
// on each (the first account) and alice on A, bob on B.
func fedPair(t *testing.T) (a, b *fedServer, alice, bob *client) {
	a, b = newFedServer(t, "a.example"), newFedServer(t, "b.example")
	adminA, adminB := a.user("root"), b.user("boss")
	pairServers(t, a, b, adminA, adminB)
	return a, b, a.user("alice"), b.user("bob")
}

func tlsConfig(pool *x509.CertPool) *tls.Config { return &tls.Config{RootCAs: pool} }

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// convOn returns the viewer's copy of a conversation, or ok=false.
func convOn(c *client, id string) (store.Conversation, bool) {
	var conv store.Conversation
	_, err := c.call("GET", "/v1/conversations/"+id, nil, &conv)
	return conv, err == nil
}

// sharedGroup: alice (A) makes a group, opens it, adds bob@b.example; bob
// sees it on B.
func sharedGroup(t *testing.T, alice, bob *client) store.Conversation {
	t.Helper()
	g := alice.group("Family")
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "bob@b.example"}, &g)
	eventually(t, "bob sees the group on B", func() bool { _, ok := convOn(bob, g.ID); return ok })
	return g
}

func historyTexts(c *client, convID string) []string {
	var out []string
	for _, m := range c.history(convID) {
		t := ""
		if m.Body != nil {
			t = m.Body.Text
		}
		out = append(out, fmt.Sprintf("%d:%s", m.N, t))
	}
	return out
}

// A40: pairing gives both admins the same comparison code; invites are
// single use; refused hosts are refused and warned hosts reported.
func TestA40FederationPairing(t *testing.T) {
	a, b := newFedServer(t, "a.example"), newFedServer(t, "b.example")
	adminA, adminB := a.user("root"), b.user("boss")

	var disc map[string]any
	a.call("GET", "/.well-known/hfcp", "", nil, &disc)
	fd, _ := disc["federation"].(map[string]any)
	if fd == nil || !strings.HasPrefix(fd["key"].(string), "ed25519:") || !strings.Contains(fmt.Sprint(disc["profiles"]), "federation") {
		t.Fatalf("discovery: %v", disc)
	}

	var inv struct{ Invite string }
	adminA.must("POST", "/v1/admin/federation/invites", map[string]any{}, &inv)
	var pb struct{ Domain, SAS, Status, Trust, Key string }
	adminB.must("POST", "/v1/admin/federation/peers", map[string]any{"invite": inv.Invite}, &pb)
	var pa []struct{ Domain, SAS, Status, Trust, Key string }
	adminA.must("GET", "/v1/admin/federation/peers", nil, &pa)
	if len(pa) != 1 || pa[0].SAS != pb.SAS || len(pb.SAS) != 7 || pa[0].Status != "paired" || pa[0].Trust != "paired" {
		t.Fatalf("SAS codes differ or bad peers: A %+v, B %+v", pa, pb)
	}
	if pb.Key != fd["key"] {
		t.Fatalf("B pinned %s, A publishes %s", pb.Key, fd["key"])
	}

	// The invite is single use.
	c := newFedServer(t, "c.example")
	adminC := c.user("chief")
	if _, err := adminC.call("POST", "/v1/admin/federation/peers", map[string]any{"invite": inv.Invite}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("reused invite: %+v", err)
	}
	// Only admins pair.
	carol := c.user("carol")
	if _, err := carol.call("POST", "/v1/admin/federation/invites", map[string]any{}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-admin invite: %+v", err)
	}

	// A peer on a refused host is refused before any connection.
	var bad fed.Invite
	raw, _ := json.Marshal(map[string]string{"url": "https://fcm.googleapis.com/v1", "domain": "evil.example",
		"key": fd["key"].(string), "secret": strings.Repeat("A", 43)})
	_ = json.Unmarshal(raw, &bad)
	if _, err := adminC.call("POST", "/v1/admin/federation/peers", map[string]any{"invite": bad.Encode()}, nil); err == nil || err.Code != "transport.third_party" {
		t.Fatalf("refused host: %+v", err)
	}

	// A peer reached through a warned host (a tunnel) is allowed and shown.
	if err := c.st.SaveFedPeer(context.Background(), store.FedPeer{Domain: "d.example", URL: "https://house.loca.lt/v1", Key: make([]byte, 32), SAS: "000 000"}); err != nil {
		t.Fatal(err)
	}
	var dc map[string]any
	c.call("GET", "/.well-known/hfcp", "", nil, &dc)
	ws := fmt.Sprint(dc["third_party"])
	if !strings.Contains(ws, "about:peer") || !strings.Contains(ws, "loca.lt") {
		t.Fatalf("warned peer not reported: %s", ws)
	}

	// Disable and remove.
	adminA.must("PATCH", "/v1/admin/federation/peers/b.example", map[string]any{"status": "disabled"}, nil)
	adminA.must("GET", "/v1/admin/federation/peers", nil, &pa)
	if pa[0].Status != "disabled" {
		t.Fatalf("status: %+v", pa)
	}
	if st := adminA.must("DELETE", "/v1/admin/federation/peers/b.example", nil, nil); st != 204 {
		t.Fatalf("delete: %d", st)
	}
}

// signedGet makes a server-to-server request signed by id as from.
func signedGet(t *testing.T, to *fedServer, id *fed.Identity, from, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", to.tls.URL+"/v1"+path, nil)
	id.SignRequest(req, nil, from, to.domain)
	res, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig(to.roots)}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var eb struct{ Error struct{ Code string } }
	b, _ := io.ReadAll(res.Body)
	json.Unmarshal(b, &eb)
	return res.StatusCode, eb.Error.Code
}

// A41: unpaired servers, bad signatures and plaintext are refused; people
// on unpaired servers can't be added; groups must be open first.
func TestA41FederationUnpaired(t *testing.T) {
	a, b, alice, _ := fedPair(t)
	seed, _ := fed.NewSeed()
	stranger, _ := fed.IdentityFromSeed(seed)
	if st, code := signedGet(t, a, stranger, "c.example", "/fed/events?after=0"); st != 403 || code != "federation.unpaired" {
		t.Fatalf("unpaired server: %d %s", st, code)
	}
	// b.example's name with the wrong key.
	if st, code := signedGet(t, a, stranger, "b.example", "/fed/events?after=0"); st != 403 || code != "federation.unpaired" {
		t.Fatalf("forged signature: %d %s", st, code)
	}
	// Unsigned.
	res, _ := a.raw("GET", "/v1/fed/events?after=0", "", nil, "")
	if res.StatusCode != 403 {
		t.Fatalf("plaintext server-to-server: %d", res.StatusCode)
	}
	// The real peer works.
	bid := b.st // keep b alive
	_ = bid

	g := alice.group("Off")
	if _, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "bob@b.example"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("remote member in an off group: %+v", err)
	}
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	if _, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "carol@c.example"}, nil); err == nil || err.Code != "federation.unpaired" {
		t.Fatalf("member on an unpaired server: %+v", err)
	}
	if _, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "nobody@b.example"}, nil); err == nil || err.Status != 404 {
		t.Fatalf("unknown remote user: %+v", err)
	}
	if _, err := alice.call("POST", "/v1/conversations", map[string]any{"type": "group", "members": []string{"bob@b.example"}}, nil); err == nil || err.Code != "bad_request" {
		t.Fatalf("group created with a remote member: %+v", err)
	}

	// The open tier: servers that allow it federate without pairing,
	// authenticated by the key their domain publishes. Conversations admit
	// them only when an owner allows any server, and show them as unverified.
	c, d := newFedServerMode(t, "c.example", "both"), newFedServerMode(t, "d.example", "both")
	c.disc["d.example"] = d.tls.URL + "/.well-known/hfcp"
	d.disc["c.example"] = c.tls.URL + "/.well-known/hfcp"
	adminC, adminD := c.user("chief"), d.user("dean")
	carol, dave := c.user("carol"), d.user("dave")
	h := carol.group("Hobby")
	carol.must("PATCH", "/v1/conversations/"+h.ID, map[string]any{"federation": "on"}, nil)
	if _, err := carol.call("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "dave@d.example"}, nil); err == nil || err.Code != "federation.peer_not_allowed" {
		t.Fatalf("open-tier member in a paired-only conversation: %+v", err)
	}
	carol.must("PATCH", "/v1/conversations/"+h.ID, map[string]any{"federation_peers": "any"}, nil)
	carol.must("POST", "/v1/conversations/"+h.ID+"/members", map[string]any{"addr": "dave@d.example"}, &h)
	if h.Security.Level != "platform" || !strings.Contains(h.Security.Parties[0].Why, "Unverified") {
		t.Fatalf("open-tier security: %+v", h.Security)
	}
	// carol is a stranger to dave: the group is a request until he accepts (spec §6.10).
	eventually(t, "dave's request on D", func() bool {
		var rs []store.RequestInfo
		dave.must("GET", "/v1/requests", nil, &rs)
		return len(rs) == 1 && rs[0].Conv.ID == h.ID
	})
	dave.must("POST", "/v1/requests/"+h.ID+"/accept", nil, nil)
	eventually(t, "dave sees it on D", func() bool { _, ok := convOn(dave, h.ID); return ok })
	dave.say(h.ID, "hello over the open tier")
	if got := fmt.Sprint(historyTexts(carol, h.ID)); got != "[1:hello over the open tier]" {
		t.Fatalf("C's history: %s", got)
	}
	var peers []struct{ Domain, Trust string }
	adminC.must("GET", "/v1/admin/federation/peers", nil, &peers)
	if len(peers) != 1 || peers[0].Trust != "open" {
		t.Fatalf("C's peers: %+v", peers)
	}
	// Pairing later upgrades the open peer, and the lock turns green. Apps
	// learn it from a conv.updated event, without reloading.
	mark := carol.poll(0, 0).Next
	pairServers(t, c, d, adminC, adminD)
	h, _ = convOn(carol, h.ID)
	if h.Security.Level != "secure" {
		t.Fatalf("after pairing: %+v", h.Security)
	}
	upd := false
	for _, e := range carol.poll(mark, 0).Events {
		if e.Type == "conv.updated" && e.Conv != nil && *e.Conv == h.ID && strings.Contains(string(e.Data), `"secure"`) {
			upd = true
		}
	}
	if !upd {
		t.Fatal("no conv.updated with the green lock after pairing")
	}
	// A server in closed mode refuses an unpaired one.
	if st, code := signedGet(t, a, stranger, "d.example", "/fed/events?after=0"); st != 403 || code != "federation.unpaired" {
		t.Fatalf("closed mode, open request: %d %s", st, code)
	}
}

// A42: a group opened to federation takes a remote member, who gets a
// replica on their own server with qualified addresses.
func TestA42FederationGroup(t *testing.T) {
	_, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	if len(g.Members) != 2 || g.Members[1].Addr != "bob@b.example" || g.Members[0].Addr != "alice@a.example" {
		t.Fatalf("A's members: %+v", g.Members)
	}
	if g.Tier != "hfcp" || g.FederationPeers != "paired" || g.Security.Level != "secure" || len(g.Security.Parties) != 1 ||
		g.Security.Parties[0].Name != "b.example" || g.Security.Parties[0].Kind != "server" || g.Security.Parties[0].Level != "secure" {
		t.Fatalf("A's tier/security: %+v", g)
	}
	if local := alice.group("Local"); local.Security.Level != "local" || local.Tier != "hfcp" || len(local.Security.Parties) != 0 ||
		!strings.Contains(strings.Join(local.Features, ","), "ephemeral") {
		t.Fatalf("local conversation: %+v", local)
	}
	for _, f := range g.Features {
		if f == "calls" || f == "ephemeral" {
			t.Fatalf("features with a remote member: %v", g.Features)
		}
	}
	rb, _ := convOn(bob, g.ID)
	if rb.Host == nil || *rb.Host != "a.example" || rb.Federation != "on" || rb.Title == nil || *rb.Title != "Family" {
		t.Fatalf("B's replica: %+v", rb)
	}
	addrs := []string{}
	for _, m := range rb.Members {
		addrs = append(addrs, m.Addr)
	}
	if strings.Join(addrs, ",") != "alice@a.example,bob@b.example" || rb.Security.Level != "secure" || rb.Security.Parties[0].Name != "a.example" {
		t.Fatalf("B's members: %v %+v", addrs, rb.Security)
	}
	// Features: what both servers carry (peers advertise theirs at /fed/info).
	// In any order, and a line each: features come and go on their own.
	carried := []string{
		"edit",
		"pins",
		"delete",
		"polls",
		"reactions",
		"lists",
		"replies",
		"read",
		"files",
		"later",
		"search",
	}
	if got := slices.Sorted(slices.Values(rb.Features)); !slices.Equal(got, slices.Sorted(slices.Values(carried))) {
		t.Fatalf("B's features: %v", rb.Features)
	}
	// An older peer that carries less narrows the conversation to what both do.
	if err := b.st.SetFedPeerInfo(context.Background(), "a.example", "0.0", []string{"edit", "read", "teleport"}); err != nil {
		t.Fatal(err)
	}
	if rb, _ = convOn(bob, g.ID); strings.Join(rb.Features, ",") != "edit,read,search,later" || rb.Tier != "hfcp" {
		t.Fatalf("features with an older peer: %v", rb.Features)
	}
	b.st.SetFedPeerInfo(context.Background(), "a.example", "0.1", []string{"edit", "delete", "reactions", "replies", "read", "files"})
	// bob's own conversation list and sync carry it.
	var list []store.Conversation
	bob.must("GET", "/v1/conversations", nil, &list)
	if len(list) != 1 || list[0].ID != g.ID {
		t.Fatalf("bob's list: %+v", list)
	}
	// The title change made on A reaches B as conv.updated.
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"title": "Family 2"}, nil)
	eventually(t, "rename reaches B", func() bool { c, _ := convOn(bob, g.ID); return c.Title != nil && *c.Title == "Family 2" })
	// bob renames from B: forwarded to the host.
	bob.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"title": "Fam"}, nil)
	if c, _ := convOn(alice, g.ID); *c.Title != "Fam" {
		t.Fatalf("rename from B: %v", *c.Title)
	}
	// federation_peers: owners only, and remote people can't change it.
	if _, err := bob.call("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation_peers": "any"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("non-owner federation_peers: %+v", err)
	}
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation_peers": "any"}, &g)
	if g.FederationPeers != "any" {
		t.Fatalf("federation_peers: %+v", g)
	}
}

// A43: messages both ways, numbered by the host; clients on each side get
// ordinary events from their own server.
func TestA43FederationMessages(t *testing.T) {
	_, _, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	start := bob.poll(0, 0).Next

	m1 := alice.say(g.ID, "hello from A")
	eventually(t, "bob gets m1", func() bool { return len(bob.history(g.ID)) == 1 })
	var m2 store.Message
	st := bob.must("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "b1", "type": "msg.text", "body": map[string]string{"text": "hi from B"}}, &m2)
	if st != 201 || m2.N != 2 || m2.Txn != "b1" || m2.From.Addr != "bob@b.example" || m2.From.Device != bob.device {
		t.Fatalf("bob's send: %d %+v", st, m2)
	}
	m3 := alice.say(g.ID, "third")
	if m1.N != 1 || m3.N != 3 {
		t.Fatalf("host numbering: %d %d", m1.N, m3.N)
	}
	eventually(t, "B has all three", func() bool { return len(bob.history(g.ID)) == 3 })
	want := "[1:hello from A 2:hi from B 3:third]"
	if got := fmt.Sprint(historyTexts(bob, g.ID)); got != want {
		t.Fatalf("B history %s", got)
	}
	if got := fmt.Sprint(historyTexts(alice, g.ID)); got != want {
		t.Fatalf("A history %s", got)
	}
	// The same ids on both servers; bob's events come from B with B's seq.
	hb := bob.history(g.ID)
	if hb[0].ID != m1.ID || hb[1].ID != m2.ID || hb[2].ID != m3.ID || hb[0].From.Addr != "alice@a.example" {
		t.Fatalf("ids: %+v", hb)
	}
	ev := bob.poll(start, 0)
	news := 0
	for _, e := range ev.Events {
		if e.Type == "msg.new" {
			news++
		}
	}
	if news != 3 {
		t.Fatalf("bob's msg.new events: %v", types(ev.Events))
	}
	// Unread on B counts alice's messages.
	var list []store.Conversation
	bob.must("GET", "/v1/conversations", nil, &list)
	if *list[0].Unread != 1 { // read_n moved to 2 when bob sent
		t.Fatalf("bob's unread: %d", *list[0].Unread)
	}
	// Search works on the replica.
	if r := bob.search("hello"); len(r) != 1 || r[0].ID != m1.ID {
		t.Fatalf("search on B: %+v", r)
	}
	// Ephemeral messages stay on this server and can't be relayed.
	var eph store.Message
	bob.must("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "e1", "type": "msg.text", "persist": false, "body": map[string]string{"text": "typing-ish"}}, &eph)
	if eph.N != 0 {
		t.Fatalf("ephemeral: %+v", eph)
	}
	// These servers have calls off.
	if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/call", map[string]any{"kind": "audio"}, nil); err == nil || err.Code != "not_found" {
		t.Fatalf("call in a replica: %+v", err)
	}
}

// A44: edits, deletes, reactions and read markers cross both ways, and a
// delete leaves nothing behind on either server.
func TestA44FederationEditDeleteReactRead(t *testing.T) {
	a, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	ma := alice.say(g.ID, "secret from alice")
	var mb store.Message
	bob.must("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "b1", "type": "msg.text", "body": map[string]string{"text": "bob typo"}}, &mb)
	eventually(t, "both on B", func() bool { return len(bob.history(g.ID)) == 2 })

	// bob edits his own message from B.
	var ed store.Message
	bob.must("PATCH", "/v1/messages/"+mb.ID, map[string]any{"body": map[string]string{"text": "bob fixed"}}, &ed)
	if !ed.Edited || ed.Body.Text != "bob fixed" {
		t.Fatalf("edit answer: %+v", ed)
	}
	var onA store.Message
	alice.must("GET", "/v1/messages/"+mb.ID, nil, &onA)
	if onA.Body.Text != "bob fixed" || !onA.Edited {
		t.Fatalf("edit on A: %+v", onA)
	}
	// bob can't edit alice's message (the host decides).
	if _, err := bob.call("PATCH", "/v1/messages/"+ma.ID, map[string]any{"body": map[string]string{"text": "x"}}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("editing someone else's: %+v", err)
	}

	// Reactions both ways.
	bob.must("PUT", "/v1/messages/"+ma.ID+"/reactions/%F0%9F%91%8D", nil, nil)
	alice.must("PUT", "/v1/messages/"+mb.ID+"/reactions/%E2%9D%A4", nil, nil)
	alice.must("GET", "/v1/messages/"+ma.ID, nil, &onA)
	if fmt.Sprint(onA.Reactions) != "map[👍:[bob@b.example]]" {
		t.Fatalf("reaction on A: %v", onA.Reactions)
	}
	eventually(t, "alice's reaction on B", func() bool {
		var m store.Message
		bob.must("GET", "/v1/messages/"+mb.ID, nil, &m)
		return fmt.Sprint(m.Reactions) == "map[❤:[alice@a.example]]"
	})
	bob.must("DELETE", "/v1/messages/"+ma.ID+"/reactions/%F0%9F%91%8D", nil, nil)
	onA = store.Message{}
	alice.must("GET", "/v1/messages/"+ma.ID, nil, &onA)
	if len(onA.Reactions) != 0 {
		t.Fatalf("reaction removed: %v", onA.Reactions)
	}

	// Read markers both ways.
	bob.must("POST", "/v1/conversations/"+g.ID+"/read", map[string]any{"n": 2}, nil)
	ca, _ := convOn(alice, g.ID)
	if ca.Members[1].ReadN != 2 {
		t.Fatalf("bob's read marker on A: %+v", ca.Members)
	}
	alice.must("POST", "/v1/conversations/"+g.ID+"/read", map[string]any{"n": 2}, nil)
	eventually(t, "alice's marker on B", func() bool { c, _ := convOn(bob, g.ID); return c.Members[0].ReadN == 2 })

	// alice deletes her message: gone on both servers, revisions and all.
	alice.must("PATCH", "/v1/messages/"+ma.ID, map[string]any{"body": map[string]string{"text": "secret edited"}}, nil)
	alice.must("DELETE", "/v1/messages/"+ma.ID, nil, nil)
	// bob deletes his edited one from B.
	var tomb store.Message
	bob.must("DELETE", "/v1/messages/"+mb.ID, nil, &tomb)
	if !tomb.Deleted || tomb.Body != nil {
		t.Fatalf("tombstone: %+v", tomb)
	}
	eventually(t, "deletes reach B", func() bool {
		h := bob.history(g.ID)
		return len(h) == 2 && h[0].Deleted && h[1].Deleted
	})
	for _, s := range []*fedServer{a, b} {
		var bodies, revs, reacts int
		s.pool.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE body IS NOT NULL OR fallback IS NOT NULL`).Scan(&bodies)
		s.pool.QueryRow(context.Background(), `SELECT count(*) FROM revisions`).Scan(&revs)
		s.pool.QueryRow(context.Background(), `SELECT count(*) FROM reactions`).Scan(&reacts)
		if bodies+revs+reacts != 0 {
			t.Fatalf("%s keeps deleted content: %d bodies, %d revisions, %d reactions", s.domain, bodies, revs, reacts)
		}
	}
	// No old text in bob's event log either.
	ev := bob.poll(0, 0)
	raw, _ := json.Marshal(ev)
	if bytes.Contains(raw, []byte("secret")) || bytes.Contains(raw, []byte("typo")) {
		t.Fatalf("deleted text in B's events: %s", raw)
	}
}

// A45: files: B fetches files of A-hosted messages and serves them itself;
// files bob sends from B are uploaded to the host.
func TestA45FederationFiles(t *testing.T) {
	_, _, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	png := pngBytes(t, 2, 2)
	var up store.FileRef
	res, body := alice.e.raw("POST", "/v1/media", alice.token, bytes.NewReader(png), "image/png")
	json.Unmarshal(body, &up)
	if res.StatusCode != 200 {
		t.Fatalf("upload: %d %s", res.StatusCode, body)
	}
	var m store.Message
	alice.must("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "f1", "type": "msg.file", "files": []map[string]string{{"id": up.ID, "name": "dot.png"}}}, &m)
	var onB store.Message
	eventually(t, "file message on B", func() bool {
		_, err := bob.call("GET", "/v1/messages/"+m.ID, nil, &onB)
		return err == nil
	})
	if len(onB.Files) != 1 || onB.Files[0].ID != up.ID || onB.Files[0].Mime != "image/png" || !strings.HasPrefix(onB.Files[0].URL, bob.e.srv.URL) {
		t.Fatalf("file on B: %+v", onB.Files)
	}
	r, got := bob.e.raw("GET", "/v1/media/"+up.ID, bob.token, nil, "")
	if r.StatusCode != 200 || !bytes.Equal(got, png) {
		t.Fatalf("bob downloads from B: %d", r.StatusCode)
	}

	// bob sends a file of his own from B.
	other := pngBytes(t, 3, 3) // different bytes, different id
	res, body = bob.e.raw("POST", "/v1/media", bob.token, bytes.NewReader(other), "image/png")
	var up2 store.FileRef
	json.Unmarshal(body, &up2)
	var m2 store.Message
	bob.must("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "f2", "type": "msg.file", "files": []map[string]string{{"id": up2.ID}}}, &m2)
	r, got = alice.e.raw("GET", "/v1/media/"+up2.ID, alice.token, nil, "")
	if r.StatusCode != 200 || !bytes.Equal(got, other) {
		t.Fatalf("alice downloads bob's file from A: %d", r.StatusCode)
	}
	// A file nobody shared with B's users isn't served to B.
	priv := pngBytes(t, 4, 4)
	_, body = alice.e.raw("POST", "/v1/media", alice.token, bytes.NewReader(priv), "image/png")
	var up3 store.FileRef
	json.Unmarshal(body, &up3)
	if _, ok, _ := bob.e.st.FileInfo(context.Background(), up3.ID); ok {
		t.Fatal("B has a file it was never sent")
	}
}

// A46: locking removes remote members, who then can't come back or write.
func TestA46FederationLock(t *testing.T) {
	_, _, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	alice.say(g.ID, "before the lock")
	eventually(t, "message on B", func() bool { return len(bob.history(g.ID)) == 1 })
	after := bob.poll(0, 0).Next
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "locked"}, &g)
	if len(g.Members) != 1 || g.Federation != "locked" || g.Members[0].Addr != "alice@a.example" {
		t.Fatalf("locked conversation: %+v", g)
	}
	eventually(t, "bob removed on B", func() bool { _, ok := convOn(bob, g.ID); return !ok })
	ev := bob.poll(after, 0)
	if fmt.Sprint(types(ev.Events)) != "[member.removed]" {
		t.Fatalf("bob's events: %v", types(ev.Events))
	}
	if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/messages", map[string]any{"txn": "x", "type": "msg.text", "body": map[string]string{"text": "let me in"}}, nil); err == nil || err.Status != 404 {
		t.Fatalf("removed member writes: %+v", err)
	}
	if _, err := alice.call("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "bob@b.example"}, nil); err == nil || err.Code != "forbidden" {
		t.Fatalf("re-adding in a locked conversation: %+v", err)
	}
	// History bob could see stays readable to him.
	if h := bob.history(g.ID); len(h) != 1 {
		t.Fatalf("bob's past history: %+v", h)
	}
	// Reopening allows it again.
	alice.must("PATCH", "/v1/conversations/"+g.ID, map[string]any{"federation": "on"}, nil)
	alice.must("POST", "/v1/conversations/"+g.ID+"/members", map[string]any{"addr": "bob@b.example"}, nil)
	eventually(t, "bob back on B", func() bool { _, ok := convOn(bob, g.ID); return ok })
}

// A47: a direct conversation with someone on another server starts open,
// hosted by the initiator's server.
func TestA47FederationDirect(t *testing.T) {
	_, _, alice, bob := fedPair(t)
	var d store.Conversation
	if st := bob.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"alice@a.example"}}, &d); st != 201 {
		t.Fatalf("create: %d", st)
	}
	if d.Host != nil || d.Federation != "on" || d.Type != "direct" || len(d.Members) != 2 || d.Members[0].Addr != "alice@a.example" || d.Members[1].Addr != "bob@b.example" {
		t.Fatalf("B's direct conversation: %+v", d)
	}
	var again store.Conversation
	if st := bob.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"alice@a.example"}}, &again); st != 200 || again.ID != d.ID {
		t.Fatalf("again: %d %s", st, again.ID)
	}
	eventually(t, "alice sees it on A", func() bool { _, ok := convOn(alice, d.ID); return ok })
	ra, _ := convOn(alice, d.ID)
	if ra.Host == nil || *ra.Host != "b.example" {
		t.Fatalf("A's replica: %+v", ra)
	}
	bob.say(d.ID, "hi alice")
	eventually(t, "alice gets it", func() bool { return len(alice.history(d.ID)) == 1 })
	var m store.Message
	alice.must("POST", "/v1/conversations/"+d.ID+"/messages", map[string]any{"txn": "a1", "type": "msg.text", "body": map[string]string{"text": "hi bob"}}, &m)
	if m.N != 2 || m.Txn != "a1" {
		t.Fatalf("alice's reply numbered by B: %+v", m)
	}
	if got := fmt.Sprint(historyTexts(bob, d.ID)); got != "[1:hi alice 2:hi bob]" {
		t.Fatalf("B's history: %s", got)
	}
	// alice asking for a direct conversation with bob finds the same one.
	var fromA store.Conversation
	alice.must("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"bob@b.example"}}, &fromA)
	if fromA.ID != d.ID {
		t.Fatalf("alice's direct: %s, want %s", fromA.ID, d.ID)
	}
}

// A48: forwarded writes are idempotent: a client retry, and a retry after
// the replica lost the host's answer, give the original message.
func TestA48FederationIdempotent(t *testing.T) {
	a, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	send := map[string]any{"txn": "same", "type": "msg.text", "body": map[string]string{"text": "once"}}
	var m1, m2, m3 store.Message
	if st := bob.must("POST", "/v1/conversations/"+g.ID+"/messages", send, &m1); st != 201 {
		t.Fatalf("first: %d", st)
	}
	if st := bob.must("POST", "/v1/conversations/"+g.ID+"/messages", send, &m2); st != 200 || m2.ID != m1.ID || m2.N != m1.N {
		t.Fatalf("retry: %d %+v", st, m2)
	}
	// Simulate B crashing after A accepted the message, before B stored it:
	// the retry goes to A again and gets the original back.
	ctx := context.Background()
	if _, err := b.pool.Exec(ctx, `DELETE FROM messages WHERE id=$1`, m1.ID); err != nil {
		t.Fatal(err)
	}
	bob.must("POST", "/v1/conversations/"+g.ID+"/messages", send, &m3)
	if m3.ID != m1.ID || m3.N != m1.N || m3.Txn != "same" {
		t.Fatalf("retry after loss: %+v", m3)
	}
	var n int
	a.pool.QueryRow(ctx, `SELECT count(*) FROM messages WHERE conv_id=$1`, g.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("A has %d messages", n)
	}
	// A different message under the same txn is a conflict, as locally.
	send["body"] = map[string]string{"text": "different"}
	if _, err := bob.call("POST", "/v1/conversations/"+g.ID+"/messages", send, nil); err == nil || err.Code != "conflict.txn" {
		t.Fatalf("txn reuse: %+v", err)
	}
	// Repeated deletes are harmless.
	bob.must("DELETE", "/v1/messages/"+m1.ID, nil, nil)
	bob.must("DELETE", "/v1/messages/"+m1.ID, nil, nil)
}

// A49: a restarted server resumes pulling from its saved cursor: nothing
// missed, nothing applied twice.
func TestA49FederationResume(t *testing.T) {
	_, b, alice, bob := fedPair(t)
	g := sharedGroup(t, alice, bob)
	alice.say(g.ID, "one")
	eventually(t, "one on B", func() bool { return len(bob.history(g.ID)) == 1 })
	ctx := context.Background()
	b.stop()
	time.Sleep(300 * time.Millisecond)
	cur, _ := b.st.FedCursor(ctx, "a.example")
	alice.say(g.ID, "two")
	alice.say(g.ID, "three")
	alice.say(g.ID, "four")
	time.Sleep(300 * time.Millisecond)
	if n := len(bob.history(g.ID)); n != 1 {
		t.Fatalf("B pulled while stopped: %d", n)
	}
	before := bob.poll(0, 0).Next
	b.start("closed")
	eventually(t, "B catches up", func() bool { return len(bob.history(g.ID)) == 4 })
	if got := fmt.Sprint(historyTexts(bob, g.ID)); got != "[1:one 2:two 3:three 4:four]" {
		t.Fatalf("B history %s", got)
	}
	time.Sleep(300 * time.Millisecond)
	ev := bob.poll(before, 0)
	if fmt.Sprint(types(ev.Events)) != "[msg.new msg.new msg.new]" {
		t.Fatalf("events after restart: %v", types(ev.Events))
	}
	var rows int
	b.pool.QueryRow(ctx, `SELECT count(*) FROM messages WHERE conv_id=$1`, g.ID).Scan(&rows)
	if rows != 4 {
		t.Fatalf("B has %d rows", rows)
	}
	if after, _ := b.st.FedCursor(ctx, "a.example"); after <= cur {
		t.Fatalf("cursor didn't move: %d -> %d", cur, after)
	}
}
