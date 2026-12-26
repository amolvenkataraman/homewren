// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

// Components (XEP-0114) are bridges (spec §14.13): TestXC1…TestXC12 run a
// fake gateway (a Slidge stand-in speaking the component protocol) against
// an in-process server.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"homewren/internal/config"
	"homewren/internal/store"
	"homewren/internal/xmpp"
)

const tgDomain = "telegram." + domain

func withComponents(c *xmpp.Config) { c.ComponentAddr = "127.0.0.1:0" }

// try is call without failing on an error status.
func (e *env) try(method, path, token string, in any) (int, []byte) {
	e.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

type compReg struct {
	Bridge struct {
		ID        string `json:"id"`
		User      string `json:"user"`
		Transport string `json:"transport"`
		Component *struct {
			Domain    string `json:"domain"`
			Connected bool   `json:"connected"`
		} `json:"component"`
	} `json:"bridge"`
	Secret string `json:"secret"`
	Token  string `json:"token"`
}

// registerComp registers a component bridge as admin.
// registerComp sets up a component bridge for owner (an admin's
// POST /admin/bridges, so approved).
func registerComp(t *testing.T, admin *hfcp, net_, owner, name, dom string, reaches ...string) compReg {
	t.Helper()
	var out compReg
	if code := admin.call("POST", "/v1/admin/bridges", map[string]any{"net": net_, "owner": owner, "name": name, "federated": false,
		"reaches": reaches, "transport": "xmpp-component", "domain": dom}, &out); code != 201 {
		t.Fatalf("register: %d", code)
	}
	return out
}

// fakeComp is a gateway connected to the component port.
type fakeComp struct {
	t   *testing.T
	nc  net.Conn
	rd  *xmpp.Reader
	ch  chan *xmpp.Element
	dom string
}

// dialComp opens a component stream and sends the handshake; it returns
// the component and the server's answer (handshake or stream error).
func dialComp(t *testing.T, e *env, dom, secret string) (*fakeComp, *xmpp.Element) {
	t.Helper()
	nc, err := net.Dial("tcp", e.compAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	c := &fakeComp{t: t, nc: nc, rd: xmpp.NewReader(nc), dom: dom}
	c.send(`<?xml version='1.0'?><stream:stream xmlns='jabber:component:accept' xmlns:stream='http://etherx.jabber.org/streams' to='` + dom + `'>`)
	nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	hdr, err := c.rd.Next()
	if err != nil || hdr.Name() != "stream" {
		t.Fatalf("stream header: %v %v", hdr, err)
	}
	id := hdr.Get("id")
	if id == "" {
		t.Fatal("no stream id")
	}
	next, err := c.rd.Next()
	if err == nil && next.Name() == "error" {
		return c, next // host-unknown before the handshake
	}
	if err != nil {
		t.Fatalf("after header: %v", err)
	}
	t.Fatalf("unexpected %s", next)
	return nil, nil
}

func connectComp(t *testing.T, e *env, dom, secret string) (*fakeComp, *xmpp.Element) {
	t.Helper()
	nc, err := net.Dial("tcp", e.compAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	c := &fakeComp{t: t, nc: nc, rd: xmpp.NewReader(nc), dom: dom}
	c.send(`<?xml version='1.0'?><stream:stream xmlns='jabber:component:accept' xmlns:stream='http://etherx.jabber.org/streams' to='` + dom + `'>`)
	nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	hdr, err := c.rd.Next()
	if err != nil || hdr.Name() != "stream" {
		t.Fatalf("stream header: %v %v", hdr, err)
	}
	c.send(`<handshake>` + store.HandshakeDigest(hdr.Get("id"), secret) + `</handshake>`)
	ans, err := c.rd.Next()
	if err != nil {
		t.Fatalf("handshake answer: %v", err)
	}
	return c, ans
}

// login connects with the right secret and starts reading.
func compLogin(t *testing.T, e *env, dom, secret string) *fakeComp {
	t.Helper()
	c, ans := connectComp(t, e, dom, secret)
	if ans.Name() != "handshake" {
		t.Fatalf("handshake refused: %s", ans)
	}
	c.ch = make(chan *xmpp.Element, 1000)
	go func() {
		defer close(c.ch)
		for {
			c.nc.SetReadDeadline(time.Time{})
			el, err := c.rd.Next()
			if err != nil {
				return
			}
			c.ch <- el
		}
	}()
	return c
}

func (c *fakeComp) send(s string) {
	c.t.Helper()
	c.nc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.nc.Write([]byte(s)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *fakeComp) sendf(f string, a ...any) { c.t.Helper(); c.send(fmt.Sprintf(f, a...)) }

func (c *fakeComp) expect(what string, ok func(*xmpp.Element) bool) *xmpp.Element {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case el, open := <-c.ch:
			if !open {
				c.t.Fatalf("waiting for %s: connection closed", what)
			}
			if ok(el) {
				return el
			}
		case <-deadline:
			c.t.Fatalf("no %s", what)
		}
	}
}

func (c *fakeComp) quiet(d time.Duration, ok func(*xmpp.Element) bool) {
	c.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case el, open := <-c.ch:
			if !open {
				return
			}
			if ok(el) {
				c.t.Fatalf("unexpected %s", el)
			}
		case <-deadline:
			return
		}
	}
}

func bodyIs(text string) func(*xmpp.Element) bool {
	return func(el *xmpp.Element) bool { return el.Name() == "message" && el.ChildText("", "body") == text }
}

// portalWith finds h's conversation whose members include a bridged user.
func portalWith(t *testing.T, h *hfcp, typ string) store.Conversation {
	t.Helper()
	var found store.Conversation
	waitFor(t, "the portal", func() bool {
		var cs []store.Conversation
		h.call("GET", "/v1/conversations", nil, &cs)
		for _, c := range cs {
			if c.Type == typ && len(c.Bridges) > 0 {
				found = c
				return true
			}
		}
		return false
	})
	return found
}

func lastMsg(t *testing.T, h *hfcp, convID, text string) store.Message {
	t.Helper()
	var m store.Message
	waitFor(t, "message "+text, func() bool {
		for _, x := range h.history(convID) {
			if x.Body != nil && x.Body.Text == text {
				m = x
				return true
			}
		}
		return false
	})
	return m
}

// TestXC1Handshake: only a registered component with the right secret
// gets in (XEP-0114), and the admin sees it connected.
func TestXC1Handshake(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	reg := registerComp(t, alice, "telegram", "alice", "Telegram", tgDomain, "telegram.org")

	// An unknown domain: host-unknown.
	c, ans := dialComp(t, e, "nothing."+domain, "x")
	if ans.Name() != "error" || ans.Child("", "host-unknown") == nil {
		t.Fatalf("unknown domain: %s", ans)
	}
	c.nc.Close()

	// A wrong secret: not-authorized.
	_, ans = connectComp(t, e, tgDomain, "hfcp_component_wrong")
	if ans.Name() != "error" || ans.Child("", "not-authorized") == nil {
		t.Fatalf("bad secret: %s", ans)
	}

	// The right one: <handshake/>, then the privilege advertisement (XEP-0356).
	fc := compLogin(t, e, tgDomain, reg.Secret)
	priv := fc.expect("privileges", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:privilege:2", "privilege") != nil })
	if perm := priv.Child("urn:xmpp:privilege:2", "privilege").Child("", "perm"); perm == nil || perm.Get("access") != "message" || perm.Get("type") != "outgoing" {
		t.Fatalf("privileges: %s", priv)
	}
	var list []compReg
	var bs []json.RawMessage
	alice.call("GET", "/v1/admin/bridges", nil, &bs)
	for _, b := range bs {
		var r compReg
		json.Unmarshal([]byte(`{"bridge":`+string(b)+`}`), &r)
		list = append(list, r)
	}
	if len(list) != 1 || list[0].Bridge.Transport != "xmpp-component" || list[0].Bridge.Component == nil ||
		list[0].Bridge.Component.Domain != tgDomain || !list[0].Bridge.Component.Connected {
		t.Fatalf("admin view: %s", bs)
	}
}

// A gateway that comes back just as its old connection ends still counts as
// connected: the old one's end must not have the last word.
func TestXC1ReconnectStaysConnected(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	reg := registerComp(t, alice, "telegram", "alice", "Telegram", tgDomain, "telegram.org")
	last, ans := connectComp(t, e, tgDomain, reg.Secret)
	for i := range 60 {
		if ans.Name() != "handshake" {
			t.Fatalf("connection %d: %s", i, ans)
		}
		go last.nc.Close()
		last, ans = connectComp(t, e, tgDomain, reg.Secret)
	}
	time.Sleep(200 * time.Millisecond)
	var bs []compReg
	var raw []json.RawMessage
	alice.call("GET", "/v1/admin/bridges", nil, &raw)
	for _, b := range raw {
		var r compReg
		json.Unmarshal([]byte(`{"bridge":`+string(b)+`}`), &r)
		bs = append(bs, r)
	}
	if len(bs) != 1 || bs[0].Bridge.Component == nil || !bs[0].Bridge.Component.Connected {
		t.Fatalf("connected, but the admin sees: %s", raw)
	}
}

// TestXC2Registration: a component is registered through POST
// /admin/bridges with its transport and domain; the secret is shown once,
// there is no token, and a bad or taken domain is refused.
func TestXC2Registration(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "alice", "Telegram", tgDomain, "telegram.org")
	if reg.Secret == "" || reg.Token != "" || reg.Bridge.User != "*telegram/alice" || reg.Bridge.Transport != "xmpp-component" {
		t.Fatalf("registration: %+v", reg)
	}
	var hash []byte
	e.st.Pool.QueryRow(context.Background(), `SELECT secret_hash FROM bridge_components WHERE bridge_id=$1`, reg.Bridge.ID).Scan(&hash)
	if len(hash) != 32 || bytes.Contains(hash, []byte(reg.Secret)) {
		t.Fatal("the database should hold only a hash of the secret")
	}
	for _, bad := range []map[string]any{
		{"net": "x", "owner": "alice", "name": "X", "federated": false, "transport": "xmpp-component", "domain": "telegram.example.org"},
		{"net": "x", "owner": "alice", "name": "X", "federated": false, "transport": "xmpp-component", "domain": domain},
		{"net": "x", "owner": "alice", "name": "X", "federated": false, "transport": "xmpp-component", "domain": "groups." + domain},
		{"net": "x", "owner": "alice", "name": "X", "federated": false, "transport": "xmpp-component"},
		{"net": "x", "owner": "alice", "name": "X", "federated": false, "transport": "carrier-pigeon"},
	} {
		if code, b := e.try("POST", "/v1/admin/bridges", alice.token, bad); code != 400 {
			t.Fatalf("%v: %d %s", bad, code, b)
		}
	}
	if code, _ := e.try("POST", "/v1/admin/bridges", alice.token, map[string]any{"net": "x", "owner": "alice", "name": "X",
		"federated": false, "transport": "xmpp-component", "domain": tgDomain}); code != 409 {
		t.Fatalf("taken domain: %d", code)
	}
	if code, _ := e.try("POST", "/v1/admin/bridges", bob.token, map[string]any{"net": "y", "owner": "bob", "name": "Y",
		"federated": false, "transport": "xmpp-component", "domain": "y." + domain}); code != 403 {
		t.Fatalf("non-admin: %d", code)
	}
	// A new secret replaces the old one and drops the connection.
	fc := compLogin(t, e, tgDomain, reg.Secret)
	var rot compReg
	alice.call("POST", "/v1/admin/bridges/"+reg.Bridge.ID+"/token", nil, &rot)
	if rot.Secret == "" || rot.Secret == reg.Secret || rot.Token != "" {
		t.Fatalf("rotate: %+v", rot)
	}
	fc.expect("the stream error", func(el *xmpp.Element) bool { return el.Name() == "error" && el.Child("", "not-authorized") != nil })
	if _, ans := connectComp(t, e, tgDomain, reg.Secret); ans.Name() != "error" {
		t.Fatalf("the old secret still works: %s", ans)
	}
	compLogin(t, e, tgDomain, rot.Secret)
	// Gateways are listed in the server's service discovery.
	x := e.login("bob", "phone")
	items := x.iq("get", domain, `<query xmlns='http://jabber.org/protocol/disco#items'/>`)
	if !strings.Contains(items.String(), tgDomain) {
		t.Fatalf("disco items: %s", items)
	}
}

// TestXC3Direct: a contact's message becomes a bridged user's message in a
// direct portal, and the person's replies (from an HFCP app or their XMPP
// app) reach the gateway from their own JID.
func TestXC3Direct(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	x := e.login("bob", "phone")

	fc.send(`<message from='+15550100@` + tgDomain + `/tg' to='bob@` + domain + `' type='chat' id='tg1'><body>Hi Bob</body><nick xmlns='http://jabber.org/protocol/nick'>Charlie</nick></message>`)
	c := portalWith(t, bob, "direct")
	m := lastMsg(t, bob, c.ID, "Hi Bob")
	var charlie *store.Member
	for i := range c.Members {
		if c.Members[i].Kind == "bridged" {
			charlie = &c.Members[i]
		}
	}
	if charlie == nil || charlie.Addr != "telegram/+15550100" || charlie.DisplayName != "Charlie" || charlie.Bridged == nil || charlie.Bridged.Net != "telegram" {
		t.Fatalf("bridged member: %+v", c.Members)
	}
	var origin store.Origin
	json.Unmarshal(m.Origin, &origin)
	if m.From.Addr != "telegram/+15550100" || origin.Net != "telegram" || origin.RemoteID != "tg1" {
		t.Fatalf("message: %+v %s", m, m.Origin)
	}
	// The XMPP app sees it from the contact's gateway JID.
	in := x.expect("the contact's message", isMsg("Hi Bob"))
	if in.Get("from") != "+15550100@"+tgDomain || in.Get("id") != "tg1" {
		t.Fatalf("to the XMPP app: %s", in)
	}
	// A resend stores nothing new.
	fc.send(`<message from='+15550100@` + tgDomain + `' to='bob@` + domain + `' type='chat' id='tg1'><body>Hi Bob</body></message>`)
	time.Sleep(300 * time.Millisecond)
	if n := e.storedMessages(c.ID); n != 1 {
		t.Fatalf("stored %d", n)
	}
	// No plain XMPP contact was made for the gateway's JID.
	var remote int
	e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE localpart LIKE 'xmpp:%' OR domain IS NOT NULL`).Scan(&remote)
	if remote != 0 {
		t.Fatalf("%d remote users", remote)
	}

	// Bob answers from the HFCP app.
	r := bob.say(c.ID, "Hello Charlie")
	out := fc.expect("Bob's message", bodyIs("Hello Charlie"))
	if out.Get("from") != "bob@"+domain || out.Get("to") != "+15550100@"+tgDomain || out.Get("type") != "chat" || out.Get("id") != r.ID {
		t.Fatalf("relayed: %s", out)
	}
	// And from his XMPP app, to the contact's JID.
	x.send(`<message to='+15550100@` + tgDomain + `' type='chat' id='x1'><body>From my phone</body></message>`)
	out = fc.expect("the XMPP app's message", bodyIs("From my phone"))
	if out.Get("from") != "bob@"+domain {
		t.Fatalf("relayed: %s", out)
	}
	lastMsg(t, bob, c.ID, "From my phone")
	// Chat states pass straight through.
	x.send(`<message to='+15550100@` + tgDomain + `' type='chat'><composing xmlns='http://jabber.org/protocol/chatstates'/></message>`)
	fc.expect("typing", func(el *xmpp.Element) bool {
		return el.Child("http://jabber.org/protocol/chatstates", "composing") != nil
	})
	// The gateway's echo of nothing: messages Charlie sent never go back.
	fc.quiet(300*time.Millisecond, bodyIs("Hi Bob"))
}

// TestXC4EditsReactions: corrections, retractions, reactions and replies
// both ways, and read markers out.
func TestXC4EditsReactions(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	from := `from='+15550100@` + tgDomain + `' to='bob@` + domain + `' type='chat'`

	fc.send(`<message ` + from + ` id='tg1'><body>Dinner at 8?</body></message>`)
	c := portalWith(t, bob, "direct")
	theirs := lastMsg(t, bob, c.ID, "Dinner at 8?")
	mine := bob.say(c.ID, "Sounds good")
	fc.expect("Bob's message", bodyIs("Sounds good"))

	// In: a correction, a reply to Bob, a reaction to Bob's message, a retraction.
	fc.send(`<message ` + from + ` id='tg2'><body>Dinner at 9?</body><replace xmlns='urn:xmpp:message-correct:0' id='tg1'/></message>`)
	waitFor(t, "the edit", func() bool {
		for _, m := range bob.history(c.ID) {
			if m.ID == theirs.ID && m.Body != nil && m.Body.Text == "Dinner at 9?" && m.Edited {
				return true
			}
		}
		return false
	})
	fc.send(`<message ` + from + ` id='tg3'><body>&gt; Sounds good
Great</body><reply xmlns='urn:xmpp:reply:0' id='` + mine.ID + `'/><fallback xmlns='urn:xmpp:fallback:0' for='urn:xmpp:reply:0'><body start='0' end='14'/></fallback></message>`)
	reply := lastMsg(t, bob, c.ID, "Great")
	if reply.ReplyTo == nil || *reply.ReplyTo != mine.ID {
		t.Fatalf("reply: %+v", reply)
	}
	fc.send(`<message ` + from + ` id='tg4'><reactions xmlns='urn:xmpp:reactions:0' id='` + mine.ID + `'><reaction>👍</reaction></reactions></message>`)
	waitFor(t, "the reaction", func() bool {
		var m store.Message
		bob.call("GET", "/v1/messages/"+mine.ID, nil, &m)
		return len(m.Reactions["👍"]) == 1 && m.Reactions["👍"][0] == "telegram/+15550100"
	})
	fc.send(`<message ` + from + ` id='tg5'><retract xmlns='urn:xmpp:message-retract:1' id='tg3'/><body>deleted</body></message>`)
	waitFor(t, "the retraction", func() bool {
		var m store.Message
		bob.call("GET", "/v1/messages/"+reply.ID, nil, &m)
		return m.Deleted
	})

	// Out: Bob edits, reacts to Charlie's message, replies to it, reads, deletes.
	bob.call("PATCH", "/v1/messages/"+mine.ID, map[string]any{"body": map[string]string{"text": "Sounds great"}}, nil)
	el := fc.expect("the correction", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:message-correct:0", "replace") != nil })
	if el.Child("", "replace").Get("id") != mine.ID || el.ChildText("", "body") != "Sounds great" {
		t.Fatalf("correction: %s", el)
	}
	bob.call("PUT", "/v1/messages/"+theirs.ID+"/reactions/❤️", nil, nil)
	el = fc.expect("the reaction", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:reactions:0", "reactions") != nil })
	if r := el.Child("", "reactions"); r.Get("id") != "tg1" || r.ChildText("", "reaction") != "❤️" {
		t.Fatalf("reaction: %s", el)
	}
	var rep store.Message
	bob.call("POST", "/v1/conversations/"+c.ID+"/messages", map[string]any{"txn": "r1", "type": "msg.text",
		"body": map[string]string{"text": "See you"}, "reply_to": theirs.ID}, &rep)
	el = fc.expect("the reply", bodyIs("See you"))
	if r := el.Child("urn:xmpp:reply:0", "reply"); r == nil || r.Get("id") != "tg1" {
		t.Fatalf("reply: %s", el)
	}
	fc.send(`<message ` + from + ` id='tg6'><body>One more thing</body></message>`)
	last := lastMsg(t, bob, c.ID, "One more thing")
	bob.call("POST", "/v1/conversations/"+c.ID+"/read", map[string]any{"n": last.N}, nil)
	el = fc.expect("the marker", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:chat-markers:0", "displayed") != nil })
	if el.Child("", "displayed").Get("id") != "tg6" {
		t.Fatalf("marker: %s", el)
	}
	bob.call("DELETE", "/v1/messages/"+mine.ID, nil, nil)
	el = fc.expect("the retraction", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:message-retract:1", "retract") != nil })
	if el.Child("", "retract").Get("id") != mine.ID {
		t.Fatalf("retraction: %s", el)
	}
	// An error from the network marks the message as not delivered.
	fail := bob.say(c.ID, "Will fail")
	fc.expect("it", bodyIs("Will fail"))
	fc.send(`<message from='+15550100@` + tgDomain + `' to='bob@` + domain + `' type='error' id='` + fail.ID + `'><error type='cancel'><item-not-found xmlns='urn:ietf:params:xml:ns:xmpp-stanzas'/></error></message>`)
	waitFor(t, "msg.status", func() bool {
		var n int
		e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type='msg.status' AND data->>'message'=$1 AND data->>'status'='failed'`, fail.ID).Scan(&n)
		return n == 1
	})
}

// TestXC5Lock: a component's lock comes from what it reaches (§10.7): a
// Signal-like gateway is amber, labelled as encrypted to the home server;
// a Telegram-like one red.
func TestXC5Lock(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	sig := registerComp(t, alice, "signal", "bob", "Signal", "signal."+domain, "signal.org", "*.signal.org")
	tg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fs := compLogin(t, e, "signal."+domain, sig.Secret)
	ft := compLogin(t, e, tgDomain, tg.Secret)
	fs.send(`<message from='+15550101@signal.` + domain + `' to='bob@` + domain + `' type='chat' id='s1'><body>Signal hi</body></message>`)
	ft.send(`<message from='+15550102@` + tgDomain + `' to='bob@` + domain + `' type='chat' id='t1'><body>Telegram hi</body></message>`)
	levels := map[string]store.Conversation{}
	waitFor(t, "both portals", func() bool {
		var cs []store.Conversation
		bob.call("GET", "/v1/conversations", nil, &cs)
		for _, c := range cs {
			if len(c.Bridges) > 0 {
				levels[c.Bridges[0].Net] = c
			}
		}
		return len(levels) == 2
	})
	s, tc := levels["signal"], levels["telegram"]
	if s.Security.Level != "middleman" || tc.Security.Level != "compromised" || s.Tier != "external" || tc.Tier != "external" {
		t.Fatalf("locks: signal %s, telegram %s", s.Security.Level, tc.Security.Level)
	}
	var why string
	for _, p := range s.Security.Parties {
		if p.Kind == "bridge" {
			why = p.Why
		}
	}
	if !strings.Contains(why, "encrypted to the home server") || strings.Contains(why, "end-to-end encrypted to") {
		t.Fatalf("signal party: %q", why)
	}
	if tc.Security.Parties[0].Host != "telegram.org" {
		t.Fatalf("telegram parties: %+v", tc.Security.Parties)
	}
}

// TestXC6Consent: a gateway works for its owner only: nothing reaches
// anyone else, or goes from them to it; for the owner it can send as them
// (XEP-0356) in its portals, and that isn't echoed back.
func TestXC6Consent(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	charlie := e.user("charlie")
	xc := e.login("charlie", "phone")

	// Anyone but its owner looks like nobody to the gateway (§6.10).
	fc.send(`<message from='+15550100@` + tgDomain + `' to='charlie@` + domain + `' type='chat' id='tg1'><body>Hi?</body></message>`)
	fc.expect("service-unavailable", func(el *xmpp.Element) bool {
		return el.Get("type") == "error" && el.Get("id") == "tg1" && strings.Contains(el.String(), "service-unavailable")
	})
	var n int
	e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM conversations WHERE bridge_id=$1`, reg.Bridge.ID).Scan(&n)
	if n != 0 {
		t.Fatal("a portal for someone else")
	}
	// Charlie's XMPP app can discover the gateway but not use it.
	xc.send(`<iq type='get' id='d1' to='` + tgDomain + `'><query xmlns='http://jabber.org/protocol/disco#info'/></iq>`)
	q := fc.expect("disco", func(el *xmpp.Element) bool { return el.Name() == "iq" && el.Get("id") == "d1" })
	fc.sendf(`<iq type='result' id='d1' from='%s' to='%s'><query xmlns='http://jabber.org/protocol/disco#info'><identity category='gateway' type='telegram' name='Telegram'/></query></iq>`, tgDomain, q.Get("from"))
	xc.expect("the disco answer", func(el *xmpp.Element) bool {
		return el.Name() == "iq" && el.Get("id") == "d1" && el.Get("type") == "result"
	})
	r := xc.iq("set", tgDomain, `<query xmlns='jabber:iq:register'><username>+15550199</username></query>`)
	if r.Get("type") != "error" || !strings.Contains(r.String(), "forbidden") {
		t.Fatalf("register by someone else: %s", r)
	}

	_ = charlie
	fc.send(`<message from='+15550100@` + tgDomain + `' to='bob@` + domain + `' type='chat' id='tg2'><body>Hi Bob</body></message>`)
	c := portalWith(t, bob, "direct")
	// Bob writes from Telegram's own app: the gateway sends it as him.
	fc.send(`<message from='` + tgDomain + `' to='` + domain + `' id='p1'><privilege xmlns='urn:xmpp:privilege:2'><forwarded xmlns='urn:xmpp:forward:0'>` +
		`<message xmlns='jabber:client' from='bob@` + domain + `' to='+15550100@` + tgDomain + `' type='chat' id='tg3'><body>Sent from my Telegram app</body></message>` +
		`</forwarded></privilege></message>`)
	m := lastMsg(t, bob, c.ID, "Sent from my Telegram app")
	var origin store.Origin
	json.Unmarshal(m.Origin, &origin)
	if m.From.Addr != "bob" || origin.RemoteID != "tg3" {
		t.Fatalf("act-as: %+v %s", m, m.Origin)
	}
	fc.quiet(400*time.Millisecond, bodyIs("Sent from my Telegram app"))
	// Bob's reaction made in the Telegram app isn't echoed either.
	fc.send(`<message from='` + tgDomain + `' to='` + domain + `' id='p2'><privilege xmlns='urn:xmpp:privilege:2'><forwarded xmlns='urn:xmpp:forward:0'>` +
		`<message xmlns='jabber:client' from='bob@` + domain + `' to='+15550100@` + tgDomain + `' type='chat' id='tg4'><reactions xmlns='urn:xmpp:reactions:0' id='tg2'><reaction>👍</reaction></reactions></message>` +
		`</forwarded></privilege></message>`)
	theirs := lastMsg(t, bob, c.ID, "Hi Bob")
	waitFor(t, "the reaction", func() bool {
		var mm store.Message
		bob.call("GET", "/v1/messages/"+theirs.ID, nil, &mm)
		return len(mm.Reactions["👍"]) == 1
	})
	fc.quiet(400*time.Millisecond, func(el *xmpp.Element) bool { return el.Child("urn:xmpp:reactions:0", "reactions") != nil })

	// Below open reach, it stops.
	setReach(t, alice, "bob", "verified")
	fc.send(`<message from='` + tgDomain + `' to='` + domain + `' id='p3'><privilege xmlns='urn:xmpp:privilege:2'><forwarded xmlns='urn:xmpp:forward:0'>` +
		`<message xmlns='jabber:client' from='bob@` + domain + `' to='+15550100@` + tgDomain + `' type='chat' id='tg5'><body>Not allowed</body></message>` +
		`</forwarded></privilege></message>`)
	fc.expect("forbidden", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "p3" })
	// Someone else's identity is never accepted.
	fc.send(`<message from='+15550100@` + tgDomain + `' to='alice@` + domain + `' type='chat' id='tg6'><body>Hi Alice</body></message>`)
	fc.expect("forbidden", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "tg6" })
	// A component can't speak for another domain.
	fc.send(`<message from='mallory@evil.example' to='bob@` + domain + `' type='chat' id='tg7'><body>x</body></message>`)
	fc.expect("not-allowed", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "tg7" })
}

// TestXC7Reach: an account below open reach can't have a gateway, and a
// gateway's message to one is refused like one to nobody (§6.10).
func TestXC7Reach(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	dave := e.user("dave")
	reg := registerComp(t, alice, "telegram", "dave", "Telegram", tgDomain, "telegram.org")
	setReach(t, alice, "dave", "local")
	if code, b := e.try("POST", "/v1/me/bridges", dave.token, map[string]any{"net": "signal", "name": "Signal", "federated": false}); code != 403 || !strings.Contains(string(b), "reach.denied") {
		t.Fatalf("a bridge below open reach: %d %s", code, b)
	}
	fc := compLogin(t, e, tgDomain, reg.Secret)
	fc.send(`<message from='+15550100@` + tgDomain + `' to='dave@` + domain + `' type='chat' id='tg1'><body>Hi Dave</body></message>`)
	got := fc.expect("the refusal", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "tg1" })
	nobody := `<message from='+15550100@` + tgDomain + `' to='nobody@` + domain + `' type='chat' id='tg2'><body>Hi</body></message>`
	fc.send(nobody)
	none := fc.expect("the refusal", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "tg2" })
	if !strings.Contains(got.String(), "service-unavailable") || !strings.Contains(none.String(), "service-unavailable") {
		t.Fatalf("refusals differ: %s / %s", got, none)
	}
	var n int
	e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM conversations WHERE bridge_id=$1`, reg.Bridge.ID).Scan(&n)
	if n != 0 {
		t.Fatal("a portal outside reach")
	}
	x := e.login("dave", "phone")
	r := x.iq("set", tgDomain, `<query xmlns='jabber:iq:register'/>`)
	if r.Get("type") != "error" || !strings.Contains(r.String(), "not-allowed") {
		t.Fatalf("dave to the gateway: %s", r)
	}
}

// TestXC8Replaced: a new connection replaces the old one, and what was
// written while the gateway was away is relayed once it is back; pausing
// the bridge drops it.
func TestXC8Replaced(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	first := compLogin(t, e, tgDomain, reg.Secret)
	first.send(`<message from='+15550100@` + tgDomain + `' to='bob@` + domain + `' type='chat' id='tg1'><body>Hi Bob</body></message>`)
	c := portalWith(t, bob, "direct")
	second := compLogin(t, e, tgDomain, reg.Secret)
	first.expect("conflict", func(el *xmpp.Element) bool { return el.Name() == "error" && el.Child("", "conflict") != nil })
	bob.say(c.ID, "To the new connection")
	second.expect("the message", bodyIs("To the new connection"))

	// Away: messages wait on the feed.
	second.nc.Close()
	waitFor(t, "disconnect", func() bool { return e.xs != nil && !componentConnected(e, alice, reg.Bridge.ID) })
	bob.say(c.ID, "While you were away")
	third := compLogin(t, e, tgDomain, reg.Secret)
	third.expect("the waiting message", bodyIs("While you were away"))
	third.quiet(300*time.Millisecond, bodyIs("To the new connection"))

	// Pausing the bridge ends the connection and refuses new ones.
	alice.call("PATCH", "/v1/admin/bridges/"+reg.Bridge.ID, map[string]any{"disabled": true}, nil)
	third.expect("the stream error", func(el *xmpp.Element) bool { return el.Name() == "error" })
	if _, ans := connectComp(t, e, tgDomain, reg.Secret); ans.Name() != "error" {
		t.Fatalf("a paused gateway got in: %s", ans)
	}
}

func componentConnected(e *env, admin *hfcp, id string) bool {
	var bs []compReg
	var raw []json.RawMessage
	admin.call("GET", "/v1/admin/bridges", nil, &raw)
	for _, b := range raw {
		var r compReg
		json.Unmarshal([]byte(`{"bridge":`+string(b)+`}`), &r)
		bs = append(bs, r)
	}
	for _, b := range bs {
		if b.Bridge.ID == id && b.Bridge.Component != nil {
			return b.Bridge.Component.Connected
		}
	}
	return false
}

// TestXC9Groups: a room on the gateway becomes a group portal: the server
// joins it for the person, participants become bridged members, and the
// person's messages go to the room from the server's occupant.
func TestXC9Groups(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	room := "-100200@" + tgDomain
	occupant := "bob@" + domain + "/homewren-gateway"

	// The gateway lists Bob's groups when it connects: answer the server's
	// disco#items with one room.
	items := fc.expect("disco#items", func(el *xmpp.Element) bool {
		return el.Name() == "iq" && el.Child("http://jabber.org/protocol/disco#items", "query") != nil && el.Get("from") == occupant
	})
	fc.sendf(`<iq type='result' id='%s' from='%s' to='%s'><query xmlns='http://jabber.org/protocol/disco#items'><item jid='%s' name='Family'/></query></iq>`,
		items.Get("id"), tgDomain, occupant, room)
	info := fc.expect("disco#info of the room", func(el *xmpp.Element) bool { return el.Name() == "iq" && el.Get("to") == room })
	fc.sendf(`<iq type='result' id='%s' from='%s' to='%s'><query xmlns='http://jabber.org/protocol/disco#info'><identity category='conference' type='text' name='Family chat'/></query></iq>`,
		info.Get("id"), room, occupant)
	join := fc.expect("the join", func(el *xmpp.Element) bool {
		return el.Name() == "presence" && strings.HasPrefix(el.Get("to"), room+"/")
	})
	if join.Get("from") != occupant || join.Child("http://jabber.org/protocol/muc", "x") == nil {
		t.Fatalf("join: %s", join)
	}
	fc.sendf(`<presence from='%s/Charlie' to='%s'><x xmlns='http://jabber.org/protocol/muc#user'><item affiliation='member' role='participant' jid='+15550100@%s'/></x></presence>`, room, occupant, tgDomain)
	fc.sendf(`<presence from='%s/Bob' to='%s'><x xmlns='http://jabber.org/protocol/muc#user'><item affiliation='member' role='participant'/><status code='110'/></x></presence>`, room, occupant)
	g := portalWith(t, bob, "group")
	if g.Title == nil || *g.Title != "Family chat" || g.Security.Level != "compromised" {
		t.Fatalf("group portal: %+v", g)
	}
	fc.sendf(`<message type='groupchat' from='%s/Charlie' to='%s' id='g1'><body>Hello family</body><stanza-id xmlns='urn:xmpp:sid:0' by='%s' id='sid1'/></message>`, room, occupant, room)
	m := lastMsg(t, bob, g.ID, "Hello family")
	if m.From.Addr != "telegram/+15550100" {
		t.Fatalf("from: %+v", m.From)
	}
	// Bob writes in the HFCP group: it goes to the room from the occupant.
	mine := bob.say(g.ID, "Hi all")
	out := fc.expect("Bob's groupchat", bodyIs("Hi all"))
	if out.Get("type") != "groupchat" || out.Get("from") != occupant || out.Get("to") != room {
		t.Fatalf("groupchat: %s", out)
	}
	// The room reflects it with its own id, which later references use.
	fc.sendf(`<message type='groupchat' from='%s/Bob' to='%s' id='%s'><body>Hi all</body><stanza-id xmlns='urn:xmpp:sid:0' by='%s' id='sid2'/></message>`, room, occupant, mine.ID, room)
	fc.sendf(`<message type='groupchat' from='%s/Charlie' to='%s' id='g3'><reactions xmlns='urn:xmpp:reactions:0' id='sid2'><reaction>🎉</reaction></reactions><stanza-id xmlns='urn:xmpp:sid:0' by='%s' id='sid3'/></message>`, room, occupant, room)
	waitFor(t, "the reaction", func() bool {
		var mm store.Message
		bob.call("GET", "/v1/messages/"+mine.ID, nil, &mm)
		return len(mm.Reactions["🎉"]) == 1
	})
	if n := e.storedMessages(g.ID); n != 2 {
		t.Fatalf("the reflection was stored: %d messages", n)
	}
	// Reactions out use the room's id.
	bob.call("PUT", "/v1/messages/"+m.ID+"/reactions/👍", nil, nil)
	el := fc.expect("the reaction", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:reactions:0", "reactions") != nil })
	if el.Child("", "reactions").Get("id") != "sid1" || el.Get("type") != "groupchat" {
		t.Fatalf("reaction out: %s", el)
	}
	// Bob's XMPP app sees the group as an HFCP room, never the gateway's.
	x := e.login("bob", "phone")
	x.sendf(`<presence to='%s/Bob'><x xmlns='http://jabber.org/protocol/muc'/></presence>`, room)
	x.expect("the redirect", func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("type") == "error" })
}

// TestXC10Registration: a member registers with the gateway from their own
// XMPP app through the server (XEP-0077 and ad-hoc commands), and the
// gateway's own chat reaches that app without being stored.
func TestXC10Registration(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	x := e.login("bob", "phone")
	for _, q := range []string{`<query xmlns='jabber:iq:register'/>`, `<command xmlns='http://jabber.org/protocol/commands' node='register' action='execute'/>`} {
		id := x.id()
		x.sendf(`<iq type='set' id='%s' to='%s'>%s</iq>`, id, tgDomain, q)
		got := fc.expect("the request", func(el *xmpp.Element) bool { return el.Name() == "iq" && el.Get("id") == id })
		if got.Get("from") != x.jid {
			t.Fatalf("from: %s", got)
		}
		fc.sendf(`<iq type='result' id='%s' from='%s' to='%s'><query xmlns='jabber:iq:register'><instructions>Enter your phone number</instructions></query></iq>`, id, tgDomain, x.jid)
		x.expect("the answer", func(el *xmpp.Element) bool {
			return el.Name() == "iq" && el.Get("id") == id && el.Get("type") == "result" && strings.Contains(el.String(), "phone number")
		})
	}
	x.sendf(`<message to='%s' type='chat' id='c1'><body>register</body></message>`, tgDomain)
	fc.expect("the chat command", func(el *xmpp.Element) bool { return el.Name() == "message" && el.ChildText("", "body") == "register" })
	fc.sendf(`<message from='%s' to='bob@%s' type='chat' id='c2'><body>Enter the code Telegram sent you</body></message>`, tgDomain, domain)
	x.expect("the gateway's prompt", isMsg("Enter the code Telegram sent you"))
	var n int
	e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM messages m JOIN users u ON u.id = m.sender_id WHERE u.bridge_id=$1`, reg.Bridge.ID).Scan(&n)
	if n != 0 {
		t.Fatal("the gateway's prompt was stored")
	}
}

// TestXC11Files: the gateway uploads through the server's HTTP upload, and
// its link becomes an HFCP file; links to refused hosts are removed.
func TestXC11Files(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	fc.sendf(`<iq type='get' id='u1' from='%s' to='upload.%s'><request xmlns='urn:xmpp:http:upload:0' filename='cat.png' size='4' content-type='image/png'/></iq>`, tgDomain, domain)
	slot := fc.expect("the slot", func(el *xmpp.Element) bool { return el.Name() == "iq" && el.Get("id") == "u1" })
	put := slot.Child("", "slot").Child("", "put").Get("url")
	if put == "" {
		t.Fatalf("slot: %s", slot)
	}
	req, _ := http.NewRequest("PUT", put, strings.NewReader("\x89PNG"))
	req.ContentLength = 4
	req.Header.Set("Content-Type", "image/png")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 201 {
		t.Fatalf("put: %v %v", res, err)
	}
	fc.sendf(`<message from='+15550100@%s' to='bob@%s' type='chat' id='f1'><body>%s</body><x xmlns='jabber:x:oob'><url>%s</url></x></message>`, tgDomain, domain, put, put)
	c := portalWith(t, bob, "direct")
	waitFor(t, "the file", func() bool {
		for _, m := range bob.history(c.ID) {
			if m.Type == "msg.file" && len(m.Files) == 1 {
				return true
			}
		}
		return false
	})
	fc.sendf(`<message from='+15550100@%s' to='bob@%s' type='chat' id='f2'><body>Look https://telegram.org/file/abc and https://example.org/x</body></message>`, tgDomain, domain)
	m := lastMsg(t, bob, c.ID, "Look [a link to telegram.org, a refused third party, was removed] and https://example.org/x")
	if strings.Contains(m.Body.Text, "telegram.org/file") {
		t.Fatal("a refused link got through")
	}
}

// TestXC12OffByDefault: the component port is off unless configured, and
// then only on the loopback; the LAN is an explicit opt-in.
func TestXC12OffByDefault(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("HOMEWREN_DOMAIN", domain)
	t.Setenv("HOMEWREN_XMPP", "on")
	cfg, err := config.FromEnv(true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.XMPPComponentAddr != "" {
		t.Fatalf("on by default: %q", cfg.XMPPComponentAddr)
	}
	// The loopback by default; a LAN address only when the admin opts in.
	for addr, ok := range map[string]bool{"127.0.0.1:5347": true, "[::1]:5347": true, "localhost:5347": true, "192.168.1.10:5347": false,
		":5347": false, "0.0.0.0:5347": false, "203.0.113.5:5347": false} {
		t.Setenv("HOMEWREN_XMPP_COMPONENT_LISTEN", addr)
		cfg, err := config.FromEnv(true)
		if (err == nil) != ok || (ok && cfg.XMPPComponentAddr != addr) {
			t.Fatalf("%s: %v", addr, err)
		}
	}
	t.Setenv("HOMEWREN_XMPP_COMPONENT_LAN", "on")
	for addr, ok := range map[string]bool{"192.168.1.10:5347": true, "127.0.0.1:5347": true, "0.0.0.0:5347": false, "203.0.113.5:5347": false} {
		t.Setenv("HOMEWREN_XMPP_COMPONENT_LISTEN", addr)
		cfg, err := config.FromEnv(true)
		if (err == nil) != ok || (ok && (cfg.XMPPComponentAddr != addr || !cfg.XMPPComponentLAN)) {
			t.Fatalf("LAN opt-in, %s: %v", addr, err)
		}
	}
	t.Setenv("HOMEWREN_XMPP_COMPONENT_LAN", "")
	t.Setenv("HOMEWREN_XMPP_COMPONENT_ANY_ADDRESS", "on")
	t.Setenv("HOMEWREN_XMPP_COMPONENT_LISTEN", ":5347")
	if _, err := config.FromEnv(true); err != nil {
		t.Fatalf("override: %v", err)
	}
	t.Setenv("HOMEWREN_XMPP", "off")
	if _, err := config.FromEnv(true); err == nil {
		t.Fatal("a component port without XMPP")
	}
	// And a server without a component port accepts no components: the
	// test server's own client port refuses the component namespace.
	e := newEnv(t)
	if e.compAddr != "" {
		t.Fatal("component port open")
	}
	nc, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	nc.Write([]byte(`<?xml version='1.0'?><stream:stream xmlns='jabber:component:accept' xmlns:stream='http://etherx.jabber.org/streams' to='` + tgDomain + `'>`))
	rd := xmpp.NewReader(nc)
	nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		el, err := rd.Next()
		if err != nil {
			break
		}
		if el.Name() == "error" {
			break
		}
		if el.Name() == "handshake" {
			t.Fatal("the client port took a component")
		}
	}
}

// TestXC3IDWithMessage: the id an XMPP sender (an app or a gateway) chose
// commits with the message, so no session ever reads the message under
// the HFCP id instead (a race TestXC3Direct hit now and then: the person's
// session, woken by the new portal, read the message before the id was
// stored).
func TestXC3IDWithMessage(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	e.user("bob")
	c := alice.direct("bob")
	ctx := context.Background()
	u, err := e.st.LocalPerson(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	var dev string
	e.st.Pool.QueryRow(ctx, `SELECT id FROM devices WHERE user_id=$1 LIMIT 1`, u.ID).Scan(&dev)
	m, created, _, err := e.st.Send(ctx, u, dev, c.ID, &store.SendInput{Txn: "x1", Type: "msg.text", Body: &store.Body{Text: "hi"}, XMPPID: "client-7"})
	if err != nil || !created {
		t.Fatalf("send: %v %v", created, err)
	}
	// Nothing else recorded it: the send did, in its own transaction.
	if ids, err := e.st.XMPPIDs(ctx, []string{m.ID}); err != nil || ids[m.ID] != "client-7" {
		t.Fatalf("xmpp ids: %v %v", ids, err)
	}
}
