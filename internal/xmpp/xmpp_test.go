// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"homewren/internal/store"
	"homewren/internal/xmpp"
)

// A50: TLS is required. Plain connections must upgrade before SASL; direct
// TLS (XEP-0368) works.
func TestA50TLSRequired(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	c := e.dial(false)
	f := c.open()
	if st := f.Child("urn:ietf:params:xml:ns:xmpp-tls", "starttls"); st == nil || st.Child("", "required") == nil {
		t.Fatalf("starttls not required: %s", f)
	}
	if f.Child("urn:ietf:params:xml:ns:xmpp-sasl", "mechanisms") != nil {
		t.Fatal("SASL offered before TLS")
	}
	r := c.auth("alice", "password-alice")
	if r.Name() != "failure" || r.Child("", "encryption-required") == nil {
		t.Fatalf("plaintext auth: %s", r)
	}
	// Direct TLS on the second port.
	d := e.dial(true)
	f = d.open()
	if m := f.Child("urn:ietf:params:xml:ns:xmpp-sasl", "mechanisms"); m == nil || m.ChildText("", "mechanism") != "PLAIN" {
		t.Fatalf("direct TLS features: %s", f)
	}
	if r := d.auth("alice", "password-alice"); r.Name() != "success" {
		t.Fatalf("auth over direct TLS: %s", r)
	}
}

// A51: SASL PLAIN against the account password; each bound resource is an
// HFCP device; ping.
func TestA51AuthBind(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	c := e.dial(false)
	c.open()
	c.starttls()
	c.open()
	if r := c.auth("alice", "wrong-password"); r.Name() != "failure" || r.Child("", "not-authorized") == nil {
		t.Fatalf("wrong password: %s", r)
	}
	if r := c.auth("nobody", "whatever-pw"); r.Name() != "failure" {
		t.Fatalf("unknown user: %s", r)
	}
	if r := c.auth("alice@"+domain, "password-alice"); r.Name() != "success" {
		t.Fatalf("auth: %s", r)
	}
	c.authed("phone")
	if c.jid != "alice@"+domain+"/phone" {
		t.Fatalf("jid %q", c.jid)
	}
	var devs []struct{ Name string }
	alice.call("GET", "/v1/me/devices", nil, &devs)
	found := false
	for _, d := range devs {
		found = found || d.Name == "XMPP: phone"
	}
	if !found {
		t.Fatalf("XMPP session not in devices: %+v", devs)
	}
	if r := c.iq("get", domain, `<ping xmlns='urn:xmpp:ping'/>`); r.Get("type") != "result" {
		t.Fatalf("ping: %s", r)
	}
	// The same resource again reuses the device.
	c2 := e.login("alice", "phone")
	_ = c2
	alice.call("GET", "/v1/me/devices", nil, &devs)
	n := 0
	for _, d := range devs {
		if d.Name == "XMPP: phone" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("devices for resource phone: %d", n)
	}
	// Rate limiting of SASL attempts.
	e2 := newEnv(t, func(c *xmpp.Config) { c.AuthBurst = 2 })
	e2.user("bob")
	b := e2.dial(true)
	b.open()
	b.auth("bob", "x1")
	b.auth("bob", "x2")
	if r := b.auth("bob", "password-bob"); r.Child("", "temporary-auth-failure") == nil {
		t.Fatalf("not rate limited: %s", r)
	}
}

// A52: roster (the household), service discovery advertising what is
// implemented, presence among local users.
func TestA52RosterDiscoPresence(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	e.user("bob")
	a := e.login("alice", "a")
	r := a.iq("get", "", `<query xmlns='jabber:iq:roster'/>`)
	q := r.Child("jabber:iq:roster", "query")
	if q == nil || len(q.Children) != 1 || q.Children[0].Get("jid") != "bob@"+domain || q.Children[0].Get("name") != "Bob" ||
		q.Children[0].Get("subscription") != "both" {
		t.Fatalf("roster: %s", r)
	}
	info := a.iq("get", domain, `<query xmlns='http://jabber.org/protocol/disco#info'/>`).String()
	for _, f := range []string{"urn:xmpp:carbons:2", "urn:xmpp:ping", "jabber:iq:private"} {
		if !strings.Contains(info, f) {
			t.Errorf("server disco lacks %s", f)
		}
	}
	for _, f := range []string{"urn:xmpp:push:0", "pubsub", "omemo", "blocking"} {
		if strings.Contains(info, f) {
			t.Errorf("server disco advertises %s", f)
		}
	}
	acct := a.iq("get", "alice@"+domain, `<query xmlns='http://jabber.org/protocol/disco#info'/>`).String()
	if !strings.Contains(acct, "urn:xmpp:mam:2") || strings.Contains(acct, "pubsub") {
		t.Fatalf("account disco: %s", acct)
	}
	items := a.iq("get", domain, `<query xmlns='http://jabber.org/protocol/disco#items'/>`).String()
	if !strings.Contains(items, "groups."+domain) || !strings.Contains(items, "upload."+domain) {
		t.Fatalf("items: %s", items)
	}
	// Presence: bob comes online after alice and each sees the other's
	// combined presence (every device, spec §6.12), from the resource "hfcp".
	a.send(`<presence/>`)
	b := e.login("bob", "b")
	b.send(`<presence><show>away</show></presence>`)
	b.expect("alice's presence", func(el *xmpp.Element) bool {
		return el.Name() == "presence" && el.Get("from") == "alice@"+domain+"/hfcp" && el.Get("type") == ""
	})
	a.expect("bob's presence", func(el *xmpp.Element) bool {
		return el.Name() == "presence" && el.Get("from") == "bob@"+domain+"/hfcp" && el.ChildText("", "show") == "away"
	})
	b.send(`<presence type='unavailable'/>`)
	a.expect("bob offline", func(el *xmpp.Element) bool {
		return el.Name() == "presence" && el.Get("type") == "unavailable" && el.Get("from") == "bob@"+domain+"/hfcp"
	})
}

// A52b: presence both ways between XMPP apps and HFCP apps (spec §6.12,
// §14.3): an XMPP session is a device; show away/xa is idle, dnd is dnd, CSI
// inactive is idle, unavailable while connected hides it; HFCP apps' state
// and chosen status reach XMPP apps as the combined presence.
func TestA52bPresenceMapping(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	e.user("bob")
	b := e.login("bob", "b")
	b.send(`<presence/>`)
	from := func(who, typ, show string) func(*xmpp.Element) bool {
		return func(el *xmpp.Element) bool {
			return el.Name() == "presence" && el.Get("from") == who+"@"+domain+"/hfcp" && el.Get("type") == typ && el.ChildText("", "show") == show
		}
	}

	// Alice's HFCP app connects and watches.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	frames := make(chan map[string]any, 64)
	go func() {
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var f map[string]any
			json.Unmarshal(raw, &f)
			if f["op"] == "ephemeral" {
				frames <- f["event"].(map[string]any)
			}
		}
	}()
	wsSend := func(v any) {
		raw, _ := json.Marshal(v)
		ws.Write(ctx, websocket.MessageText, raw)
	}
	wsSend(map[string]any{"op": "auth", "token": alice.token})
	wsSend(map[string]any{"op": "presence", "active": true})
	bobIs := func(state string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-frames:
				d, _ := ev["data"].(map[string]any)
				switch ev["type"] {
				case "presence":
					if d["addr"] == "bob" && d["state"] == state {
						return
					}
				case "presence.snapshot":
					for _, p := range d["people"].([]any) {
						if pm := p.(map[string]any); pm["addr"] == "bob" && pm["state"] == state {
							return
						}
					}
				}
			case <-deadline:
				t.Fatalf("bob never %s", state)
			}
		}
	}
	bobIs("online")
	b.expect("alice online", from("alice", "", ""))

	// XMPP → HFCP.
	b.send(`<presence><show>xa</show></presence>`)
	bobIs("idle")
	b.send(`<presence><show>dnd</show></presence>`)
	bobIs("dnd")
	b.send(`<presence/>`)
	bobIs("online")
	b.send(`<inactive xmlns='urn:xmpp:csi:0'/>`)
	bobIs("idle")
	b.send(`<active xmlns='urn:xmpp:csi:0'/>`)
	bobIs("online")

	// HFCP → XMPP: activity and the chosen status.
	wsSend(map[string]any{"op": "presence", "active": false})
	b.expect("alice idle", from("alice", "", "away"))
	alice.call("PUT", "/v1/me/status", map[string]any{"status": "dnd"}, nil)
	b.expect("alice dnd", from("alice", "", "dnd"))
	alice.call("PUT", "/v1/me/status", map[string]any{"status": "invisible"}, nil)
	b.expect("alice invisible", from("alice", "unavailable", ""))
	alice.call("PUT", "/v1/me/status", map[string]any{"status": "auto"}, nil)
	b.expect("alice back", from("alice", "", "away"))

	// A probe gets the combined presence.
	b.send(`<presence type='probe' to='alice@` + domain + `'/>`)
	b.expect("probe answer", from("alice", "", "away"))

	// Unavailable while connected: bob is offline to HFCP apps.
	b.send(`<presence type='unavailable'/>`)
	bobIs("offline")
}

// A53: a 1:1 message both ways between an XMPP client and an HFCP app, through
// the same direct conversation; retries are idempotent; ciphertext is refused.
func TestA53DirectBothWays(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	a := e.login("alice", "a")
	a.send(`<presence/>`)
	a.send(`<message type='chat' to='bob@` + domain + `' id='hello-1'><body>Hi Bob, from Gajim</body><origin-id xmlns='urn:xmpp:sid:0' id='hello-1'/></message>`)
	conv := bob.direct("alice")
	waitFor(t, "message in HFCP", func() bool { return len(bob.history(conv.ID)) == 1 })
	m := bob.history(conv.ID)[0]
	if m.Body == nil || m.Body.Text != "Hi Bob, from Gajim" || m.From.Addr != "alice" || m.Type != "msg.text" {
		t.Fatalf("stored: %+v", m)
	}
	// A retry (stream-management resend) doesn't duplicate.
	a.send(`<message type='chat' to='bob@` + domain + `' id='hello-1'><body>Hi Bob, from Gajim</body><origin-id xmlns='urn:xmpp:sid:0' id='hello-1'/></message>`)
	time.Sleep(300 * time.Millisecond)
	if n := len(bob.history(conv.ID)); n != 1 {
		t.Fatalf("retry duplicated: %d", n)
	}
	// HFCP app -> XMPP.
	sent := bob.say(conv.ID, "Hello Alice, from the web app")
	got := a.expect("bob's message", isMsg("Hello Alice, from the web app"))
	if got.Get("type") != "chat" || got.Get("from") != "bob@"+domain {
		t.Fatalf("delivered: %s", got)
	}
	if sid := got.Child("urn:xmpp:sid:0", "stanza-id"); sid == nil || sid.Get("id") != sent.ID || sid.Get("by") != "alice@"+domain {
		t.Fatalf("stanza-id: %s", got)
	}
	// OMEMO is refused with an error, not stored as text.
	a.send(`<message type='chat' to='bob@` + domain + `' id='enc'><body>I sent you an OMEMO encrypted message</body><encrypted xmlns='eu.siacs.conversations.axolotl'><header sid='1'/></encrypted></message>`)
	er := a.expect("error", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "enc" })
	if er.Child("", "error").Child("", "not-acceptable") == nil {
		t.Fatalf("encrypted: %s", er)
	}
	if n := len(bob.history(conv.ID)); n != 2 {
		t.Fatalf("history after OMEMO attempt: %d", n)
	}
	// Typing: XMPP chat state -> HFCP typing is ephemeral; HFCP -> XMPP is covered by the hub path.
}

// A54: corrections, retractions and reactions map onto edit, delete and
// reactions, both ways.
func TestA54CorrectRetractReact(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	a := e.login("alice", "a")
	conv := bob.direct("alice")
	a.send(`<message type='chat' to='bob@` + domain + `' id='m1'><body>Dinner at 6</body></message>`)
	waitFor(t, "message", func() bool { return len(bob.history(conv.ID)) == 1 })
	// Correction -> edit.
	a.send(`<message type='chat' to='bob@` + domain + `' id='m1b'><body>Dinner at 7</body><replace xmlns='urn:xmpp:message-correct:0' id='m1'/></message>`)
	waitFor(t, "edit", func() bool {
		h := bob.history(conv.ID)
		return len(h) == 1 && h[0].Edited && h[0].Body.Text == "Dinner at 7"
	})
	msgID := bob.history(conv.ID)[0].ID
	// Bob reacts in the app -> alice sees XEP-0444 reactions referencing her id.
	bob.call("PUT", "/v1/messages/"+msgID+"/reactions/%F0%9F%91%8D", nil, nil)
	r := a.expect("reaction", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:reactions:0", "reactions") != nil })
	rx := r.Child("urn:xmpp:reactions:0", "reactions")
	if rx.Get("id") != "m1" || rx.ChildText("", "reaction") != "👍" || r.Get("from") != "bob@"+domain {
		t.Fatalf("reaction out: %s", r)
	}
	// Alice reacts from XMPP (full set) -> HFCP reactions.
	a.send(`<message type='chat' to='bob@` + domain + `' id='r1'><reactions xmlns='urn:xmpp:reactions:0' id='m1'><reaction>❤️</reaction></reactions></message>`)
	waitFor(t, "reaction in", func() bool {
		h := bob.history(conv.ID)
		return len(h[0].Reactions["❤️"]) == 1 && h[0].Reactions["❤️"][0] == "alice"
	})
	// Bob edits a message of his in the app -> XMPP correction.
	bm := bob.say(conv.ID, "See you there")
	a.expect("bob's message", isMsg("See you there"))
	bob.call("PATCH", "/v1/messages/"+bm.ID, map[string]any{"body": map[string]string{"text": "See you there!"}}, nil)
	c := a.expect("correction", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:message-correct:0", "replace") != nil })
	if c.Child("urn:xmpp:message-correct:0", "replace").Get("id") != bm.ID || c.ChildText("", "body") != "See you there!" {
		t.Fatalf("correction out: %s", c)
	}
	// Retraction -> delete (deleted means gone).
	a.send(`<message type='chat' to='bob@` + domain + `' id='x1'><retract xmlns='urn:xmpp:message-retract:1' id='m1'/><fallback xmlns='urn:xmpp:fallback:0' for='urn:xmpp:message-retract:1'/><body>retracted</body></message>`)
	waitFor(t, "delete", func() bool {
		h := bob.history(conv.ID)
		return h[0].Deleted && h[0].Body == nil
	})
	if n := len(bob.history(conv.ID)); n != 2 {
		t.Fatalf("retraction body stored as a message: %d", n)
	}
	// Bob deletes in the app -> XMPP retraction.
	bob.call("DELETE", "/v1/messages/"+bm.ID, nil, nil)
	rt := a.expect("retraction", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:message-retract:1", "retract") != nil })
	if rt.Child("urn:xmpp:message-retract:1", "retract").Get("id") != bm.ID {
		t.Fatalf("retraction out: %s", rt)
	}
}

// A55: HFCP groups are members-only MUC rooms; bookmarks list them; messages
// flow both ways.
func TestA55Groups(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	e.user("carol")
	var g store.Conversation
	bob.call("POST", "/v1/conversations", map[string]any{"type": "group", "title": "Family", "members": []string{"alice"}}, &g)
	room := g.ID + "@groups." + domain
	a := e.login("alice", "a")
	bm := a.iq("get", "", `<query xmlns='jabber:iq:private'><storage xmlns='storage:bookmarks'/></query>`)
	conf := bm.Child("jabber:iq:private", "query").Child("storage:bookmarks", "storage").Child("", "conference")
	if conf == nil || conf.Get("jid") != room || conf.Get("autojoin") != "true" || conf.Get("name") != "Family" {
		t.Fatalf("bookmarks: %s", bm)
	}
	a.send(`<presence to='` + room + `/whatever'><x xmlns='http://jabber.org/protocol/muc'><history maxstanzas='0'/></x></presence>`)
	occ := a.expect("bob as occupant", func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("from") == room+"/Bob" })
	if it := occ.Child("", "x").Child("", "item"); it.Get("jid") != "bob@"+domain || it.Get("affiliation") != "owner" {
		t.Fatalf("occupant: %s", occ)
	}
	self := a.expect("self presence", func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("from") == room+"/Alice" })
	codes := self.String()
	for _, c := range []string{`code="110"`, `code="210"`, `code="100"`} {
		if !strings.Contains(codes, c) {
			t.Fatalf("self presence lacks %s: %s", c, codes)
		}
	}
	a.expect("subject", func(el *xmpp.Element) bool { return el.ChildText("", "subject") == "Family" })
	// XMPP -> group, reflected with a stanza-id.
	a.send(`<message type='groupchat' to='` + room + `' id='g1'><body>Hello family</body></message>`)
	echo := a.expect("reflection", isMsg("Hello family"))
	if echo.Get("from") != room+"/Alice" || echo.Get("id") != "g1" || echo.Child("urn:xmpp:sid:0", "stanza-id").Get("by") != room {
		t.Fatalf("reflection: %s", echo)
	}
	waitFor(t, "group message in HFCP", func() bool {
		h := bob.history(g.ID)
		return len(h) == 1 && h[0].Body.Text == "Hello family"
	})
	// HFCP -> group.
	bob.say(g.ID, "Hi Alice")
	in := a.expect("bob's group message", isMsg("Hi Alice"))
	if in.Get("type") != "groupchat" || in.Get("from") != room+"/Bob" {
		t.Fatalf("group in: %s", in)
	}
	// Carol is not a member: members-only.
	c := e.login("carol", "c")
	c.send(`<presence to='` + room + `/Carol'><x xmlns='http://jabber.org/protocol/muc'/></presence>`)
	er := c.expect("join error", func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("type") == "error" })
	if er.Child("", "error").Child("", "registration-required") == nil {
		t.Fatalf("non-member join: %s", er)
	}
	c.send(`<message type='groupchat' to='` + room + `' id='c1'><body>let me in</body></message>`)
	c.expect("send error", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "c1" })
}

// A56: MAM pages the user archive and a room archive from history.
func TestA56MAM(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	conv := bob.direct("alice")
	var ids []string
	for i := 1; i <= 5; i++ {
		ids = append(ids, bob.say(conv.ID, fmt.Sprintf("msg %d", i)).ID)
	}
	a := e.login("alice", "a")
	query := func(to, rsm string) (*xmpp.Element, []*xmpp.Element) {
		id := a.id()
		a.sendf(`<iq type='set' id='%s'%s><query xmlns='urn:xmpp:mam:2' queryid='qq'><x xmlns='jabber:x:data' type='submit'><field var='FORM_TYPE' type='hidden'><value>urn:xmpp:mam:2</value></field><field var='with'><value>bob@%s</value></field></x><set xmlns='http://jabber.org/protocol/rsm'>%s</set></query></iq>`,
			id, to, domain, rsm)
		var res []*xmpp.Element
		for {
			el := a.next()
			if el.Name() == "iq" && el.Get("id") == id {
				return el, res
			}
			if r := el.Child("urn:xmpp:mam:2", "result"); r != nil {
				res = append(res, el)
			}
		}
	}
	body := func(el *xmpp.Element) string {
		return el.Child("", "result").Child("", "forwarded").Child("", "message").ChildText("", "body")
	}
	fin, res := query("", `<max>2</max><before/>`)
	if len(res) != 2 || body(res[0]) != "msg 4" || body(res[1]) != "msg 5" {
		t.Fatalf("last page: %v", res)
	}
	f := fin.Child("urn:xmpp:mam:2", "fin")
	if f.Get("complete") == "true" || f.Child("", "set").ChildText("", "first") != ids[3] {
		t.Fatalf("fin: %s", fin)
	}
	if res[0].Child("", "result").Get("id") != ids[3] || res[0].Child("", "result").Child("", "forwarded").Child(urnDelay, "delay") == nil {
		t.Fatalf("result: %s", res[0])
	}
	fin, res = query("", `<max>2</max><before>`+ids[3]+`</before>`)
	if len(res) != 2 || body(res[0]) != "msg 2" {
		t.Fatalf("page 2: %v", res)
	}
	fin, res = query("", `<max>2</max><before>`+ids[1]+`</before>`)
	if len(res) != 1 || body(res[0]) != "msg 1" || fin.Child("", "fin").Get("complete") != "true" {
		t.Fatalf("page 3: %v %s", res, fin)
	}
	// Forward from an id.
	_, res = query("", `<max>10</max><after>`+ids[2]+`</after>`)
	if len(res) != 2 || body(res[0]) != "msg 4" {
		t.Fatalf("after: %v", res)
	}
	// A room archive.
	var g store.Conversation
	bob.call("POST", "/v1/conversations", map[string]any{"type": "group", "title": "G", "members": []string{"alice"}}, &g)
	bob.say(g.ID, "in the group")
	fin, res = query(" to='"+g.ID+"@groups."+domain+"'", `<max>10</max>`)
	if len(res) != 1 || body(res[0]) != "in the group" || fin.Get("type") != "result" {
		t.Fatalf("room archive: %v %s", res, fin)
	}
	if from := res[0].Child("", "result").Child("", "forwarded").Child("", "message").Get("from"); from != g.ID+"@groups."+domain+"/Bob" {
		t.Fatalf("room archive from %q", from)
	}
}

const urnDelay = "urn:xmpp:delay"

// A57: carbons: a message sent from one XMPP session, or from an HFCP app,
// appears on the user's other XMPP sessions.
func TestA57Carbons(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	e.user("bob")
	a1 := e.login("alice", "one")
	a2 := e.login("alice", "two")
	for _, c := range []*xc{a1, a2} {
		if r := c.iq("set", "", `<enable xmlns='urn:xmpp:carbons:2'/>`); r.Get("type") != "result" {
			t.Fatalf("carbons: %s", r)
		}
	}
	a1.send(`<message type='chat' to='bob@` + domain + `' id='c1'><body>from session one</body></message>`)
	sent := a2.expect("sent carbon", func(el *xmpp.Element) bool { return el.Child("urn:xmpp:carbons:2", "sent") != nil })
	inner := sent.Child("", "sent").Child("", "forwarded").Child("", "message")
	if inner.ChildText("", "body") != "from session one" || inner.Get("to") != "bob@"+domain || sent.Get("from") != "alice@"+domain {
		t.Fatalf("carbon: %s", sent)
	}
	a1.quiet(300*time.Millisecond, func(el *xmpp.Element) bool { return el.Child("urn:xmpp:carbons:2", "sent") != nil })
	// From the HFCP app: both XMPP sessions get it.
	conv := alice.direct("bob")
	alice.say(conv.ID, "from the web app")
	for _, c := range []*xc{a1, a2} {
		c.expect("app carbon", func(el *xmpp.Element) bool {
			s := el.Child("urn:xmpp:carbons:2", "sent")
			return s != nil && s.Child("", "forwarded").Child("", "message").ChildText("", "body") == "from the web app"
		})
	}
}

// A58: stream management: acks, and resuming after a dropped connection
// resends what wasn't acknowledged.
func TestA58StreamResume(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	a := e.login("alice", "a")
	a.send(`<enable xmlns='urn:xmpp:sm:3' resume='true'/>`)
	en := a.expect("enabled", func(el *xmpp.Element) bool { return el.Name() == "enabled" })
	smID := en.Get("id")
	if smID == "" || en.Get("resume") != "true" {
		t.Fatalf("enabled: %s", en)
	}
	a.send(`<iq type='get' id='p1'><ping xmlns='urn:xmpp:ping'/></iq><r xmlns='urn:xmpp:sm:3'/>`)
	ack := a.expect("ack", func(el *xmpp.Element) bool { return el.Name() == "a" })
	if ack.Get("h") != "1" {
		t.Fatalf("h: %s", ack)
	}
	conv := bob.direct("alice")
	bob.say(conv.ID, "before the drop")
	a.expect("first", isMsg("before the drop"))
	// The connection dies before alice acknowledges anything.
	a.nc.Close()
	time.Sleep(200 * time.Millisecond)
	bob.say(conv.ID, "while away")
	// Reconnect and resume.
	c := e.dial(false)
	c.open()
	c.starttls()
	c.open()
	if r := c.auth("alice", "password-alice"); r.Name() != "success" {
		t.Fatal(r)
	}
	c.open()
	c.send(`<resume xmlns='urn:xmpp:sm:3' previd='` + smID + `' h='0'/>`)
	rs := c.expect("resumed", func(el *xmpp.Element) bool { return el.Name() == "resumed" || el.Name() == "failed" })
	if rs.Name() != "resumed" || rs.Get("h") != "1" {
		t.Fatalf("resume: %s", rs)
	}
	c.expect("resent", isMsg("before the drop"))
	c.expect("queued while away", isMsg("while away"))
	// Another user can't resume it.
	e.user("mallory")
	m := e.dial(true)
	m.open()
	m.auth("mallory", "password-mallory")
	m.open()
	m.send(`<resume xmlns='urn:xmpp:sm:3' previd='` + smID + `' h='0'/>`)
	if r := m.next(); r.Name() != "failed" {
		t.Fatalf("foreign resume: %s", r)
	}
}

// A59: HTTP upload ends up as an HFCP file message, HFCP files reach XMPP as
// OOB links, and push to a refused app server is refused.
func TestA59UploadAndPush(t *testing.T) {
	e := newEnv(t)
	e.user("alice")
	bob := e.user("bob")
	conv := bob.direct("alice")
	a := e.login("alice", "a")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\x0dIDATx\x9cc\xf8\xff\xff?\x00\x05\xfe\x02\xfe\xa7\x35\x81\x84\x00\x00\x00\x00IEND\xaeB`\x82")
	r := a.iq("get", "upload."+domain, fmt.Sprintf(`<request xmlns='urn:xmpp:http:upload:0' filename='dot.png' size='%d' content-type='image/png'/>`, len(png)))
	slot := r.Child("urn:xmpp:http:upload:0", "slot")
	if slot == nil {
		t.Fatalf("slot: %s", r)
	}
	put, get := slot.Child("", "put").Get("url"), slot.Child("", "get").Get("url")
	req, _ := http.NewRequest("PUT", put, bytes.NewReader(png))
	req.Header.Set("Content-Type", "image/png")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 201 {
		t.Fatalf("put: %v %v", err, res)
	}
	res.Body.Close()
	// The slot can't be reused.
	req, _ = http.NewRequest("PUT", put, bytes.NewReader(png))
	if res, _ := http.DefaultClient.Do(req); res.StatusCode < 400 {
		t.Fatalf("second put: %d", res.StatusCode)
	}
	if res, err := http.Get(get); err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("get: %v %v", err, res)
	}
	a.send(`<message type='chat' to='bob@` + domain + `' id='f1'><body>` + get + `</body><x xmlns='jabber:x:oob'><url>` + get + `</url></x></message>`)
	waitFor(t, "file message", func() bool {
		h := bob.history(conv.ID)
		return len(h) == 1 && h[0].Type == "msg.file" && len(h[0].Files) == 1 && h[0].Files[0].Mime == "image/png" && h[0].Body == nil
	})
	// An HFCP file message reaches XMPP as a link with OOB.
	fileID := bob.history(conv.ID)[0].Files[0].ID
	bob.call("POST", "/v1/conversations/"+conv.ID+"/messages", map[string]any{"txn": "file-back", "type": "msg.file",
		"files": []map[string]string{{"id": fileID, "name": "same.png"}}}, nil)
	in := a.expect("file link", func(el *xmpp.Element) bool { return el.Child("jabber:x:oob", "x") != nil })
	link := in.Child("jabber:x:oob", "x").ChildText("", "url")
	if in.ChildText("", "body") != link || !strings.HasSuffix(link, "/same.png") {
		t.Fatalf("oob: %s", in)
	}
	if res, err := http.Get(link); err != nil || res.StatusCode != 200 {
		t.Fatalf("get link: %v %v", err, res)
	}
	// Too large.
	r = a.iq("get", "upload."+domain, `<request xmlns='urn:xmpp:http:upload:0' filename='big.bin' size='999999999'/>`)
	if r.Get("type") != "error" || !strings.Contains(r.String(), "file-too-large") {
		t.Fatalf("too large: %s", r)
	}
	// XEP-0357 push to Conversations' Play-build app server (relays to FCM) is refused.
	r = a.iq("set", "", `<enable xmlns='urn:xmpp:push:0' jid='p2.siacs.eu' node='abc'/>`)
	if r.Get("type") != "error" || r.Child("", "error").Child("", "not-allowed") == nil {
		t.Fatalf("push enable: %s", r)
	}
	r = a.iq("set", "", `<enable xmlns='urn:xmpp:push:0' jid='up.conversations.im' node='abc'/>`)
	if r.Get("type") != "error" || r.Child("", "error").Child("", "not-allowed") == nil {
		t.Fatalf("push enable (hosted UnifiedPush relay): %s", r)
	}
}
