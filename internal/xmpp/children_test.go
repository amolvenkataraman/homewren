// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

// Children's accounts over XMPP (spec §6.13), as KD2, KD3 and KD7 in
// internal/api/children_test.go are over HCP.

import (
	"strings"
	"testing"
	"time"

	"hcpd/internal/store"
	"hcpd/internal/xmpp"
)

func (h *hcp) approvals() []store.Approval {
	var l []store.Approval
	h.call("GET", "/v1/approvals", nil, &l)
	return l
}

func (h *hcp) must(t *testing.T, method, path string, in any) {
	t.Helper()
	if code := h.call(method, path, in, nil); code >= 300 {
		t.Fatalf("%s %s: %d", method, path, code)
	}
}

func TestKD2XMPPStranger(t *testing.T) {
	ea, eb, _ := pair(t, "kd2a.test", "kd2b.test")
	root, meera, leo := ea.user("root"), ea.user("meera"), ea.user("leo")
	eb.user("bob")
	eb.user("eve")
	root.must(t, "PUT", "/v1/children/leo", map[string]any{"stage": "approved", "guardians": []string{"meera"}, "time_zone": "UTC"})
	meera.must(t, "PATCH", "/v1/children/leo", map[string]any{"quiet": nil})
	cb, cl := eb.login("bob", "laptop"), ea.login("leo", "phone")

	cb.send(`<message type="chat" to="leo@kd2a.test" id="s1"><body>hello leo</body></message>`)
	waitTrue(t, "Meera's approval", func() bool { l := meera.approvals(); return len(l) == 1 })
	a := meera.approvals()[0]
	if a.People[0].Addr != "xmpp:bob@kd2b.test" || a.Kind != "person" || len(leo.requests()) != 0 || leo.listed(a.Conv) {
		t.Fatalf("approval %+v, the child's requests %+v", a, leo.requests())
	}
	// Nothing in the child's XMPP app, and no presence, vCard or read marks out.
	cl.quiet(500*time.Millisecond, isMsg("hello leo"))
	cb.send(`<presence type="subscribe" to="leo@kd2a.test"/>`)
	cb.quiet(700*time.Millisecond, func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("type") == "subscribed" })
	if e := stanzaErr(cb.iq("get", "leo@kd2a.test", `<vCard xmlns="vcard-temp"/>`)); e != "cancel/service-unavailable" {
		t.Fatalf("vCard for a stranger: %q", e)
	}
	meera.must(t, "POST", "/v1/approvals", map[string]any{"child": "leo", "conv": a.Conv, "decision": "approve"})
	if h := leo.history(a.Conv); len(h) != 1 {
		t.Fatalf("history: %v", h)
	}
	leo.say(a.Conv, "hi bob")
	cb.expect("leo's answer", isMsg("hi bob"))

	// Blocked: the next one bounces like no account.
	ce := eb.login("eve", "laptop")
	ce.send(`<message type="chat" to="leo@kd2a.test" id="e1"><body>hi</body></message>`)
	waitTrue(t, "the second approval", func() bool { return len(meera.approvals()) == 1 })
	meera.must(t, "POST", "/v1/approvals", map[string]any{"child": "leo", "addr": "xmpp:eve@kd2b.test", "decision": "block"})
	ce.send(`<message type="chat" to="leo@kd2a.test" id="e2"><body>hi again</body></message>`)
	time.Sleep(500 * time.Millisecond)
	if len(meera.approvals()) != 0 || len(leo.requests()) != 0 {
		t.Fatal("someone blocked came back")
	}
}

func TestKD3XMPPOut(t *testing.T) {
	ea, eb, _ := pair(t, "kd3a.test", "kd3b.test")
	root, meera := ea.user("root"), ea.user("meera")
	ea.user("leo")
	eb.user("bob").allow("xmpp", "leo@kd3a.test") // bob knows leo
	root.must(t, "PUT", "/v1/children/leo", map[string]any{"stage": "approved", "guardians": []string{"meera"}, "time_zone": "UTC"})
	meera.must(t, "PATCH", "/v1/children/leo", map[string]any{"quiet": nil})
	cl, cb := ea.login("leo", "phone"), eb.login("bob", "laptop")
	fromLeo := func(el *xmpp.Element) bool { return strings.HasPrefix(el.Get("from"), "leo@") }

	// From the child's own XMPP app: messages, presence, queries, rooms.
	cl.send(`<message type="chat" to="bob@kd3b.test" id="o1"><body>out</body></message>`)
	if e := stanzaErr(cl.expect("a refusal", errorFor("o1"))); e != "cancel/not-allowed" {
		t.Fatalf("refusal %q", e)
	}
	cl.send(`<presence to="bob@kd3b.test"/>`)
	cl.send(`<presence type="subscribe" to="bob@kd3b.test"/>`)
	cl.send(`<presence to="room@conference.kd3b.test/leo"/>`)
	cl.send(`<message type="chat" to="bob@kd3b.test"><composing xmlns="http://jabber.org/protocol/chatstates"/></message>`)
	if e := stanzaErr(cl.iq("get", "kd3b.test", `<query xmlns="http://jabber.org/protocol/disco#info"/>`)); e == "" {
		t.Fatal("a child's app asked another server")
	}
	cl.send(`<message type="groupchat" to="room@conference.kd3b.test" id="o2"><body>out</body></message>`)
	if e := stanzaErr(cl.expect("a refusal", errorFor("o2"))); e != "cancel/not-allowed" {
		t.Fatalf("room refusal %q", e)
	}
	cb.quiet(time.Second, fromLeo)
	l := meera.approvals()
	if len(l) != 1 || l[0].People[0].Addr != "bob@kd3b.test" || l[0].AskedBy == nil || l[0].AskedBy.Addr != "leo" {
		t.Fatalf("approvals: %+v", l)
	}
	meera.must(t, "POST", "/v1/approvals", map[string]any{"child": "leo", "addr": "bob@kd3b.test", "decision": "approve"})
	cl.send(`<message type="chat" to="bob@kd3b.test" id="o3"><body>hello bob</body></message>`)
	cb.expect("leo's message", isMsg("hello bob"))

	// Quiet hours hold in an XMPP app too.
	now := time.Now().UTC()
	meera.must(t, "PATCH", "/v1/children/leo", map[string]any{"quiet": map[string]string{
		"from": now.Add(-2 * time.Hour).Format("15:04"), "to": now.Add(2 * time.Hour).Format("15:04")}})
	cl.send(`<message type="chat" to="bob@kd3b.test" id="o4"><body>still up</body></message>`)
	if e := stanzaErr(cl.expect("a refusal", errorFor("o4"))); e != "cancel/not-allowed" {
		t.Fatalf("quiet refusal %q", e)
	}
	cl.send(`<presence to="bob@kd3b.test"/>`)
	cb.quiet(time.Second, func(el *xmpp.Element) bool { return fromLeo(el) && el.Name() == "message" })
}

// KD11 with XMPP apps: the calls setting holds for the child's own app and
// for a contact's, on another server.
func TestKD11XMPPCalls(t *testing.T) {
	ea, eb, _ := pair(t, "kd11a.test", "kd11b.test")
	ea.callsOn()
	eb.callsOn()
	root, meera, leo := ea.user("root"), ea.user("meera"), ea.user("leo")
	eb.user("bob").allow("xmpp", "leo@kd11a.test")
	root.must(t, "PUT", "/v1/children/leo", map[string]any{"stage": "approved", "guardians": []string{"meera"}, "time_zone": "UTC"})
	person := func(always bool) {
		t.Helper()
		meera.must(t, "PUT", "/v1/children/leo/people", map[string]any{"addr": "bob@kd11b.test", "state": "approved", "always": always})
	}
	person(false)
	meera.must(t, "PATCH", "/v1/children/leo", map[string]any{"quiet": nil, "calls": "close"})
	l, b := ea.phone("leo", "l1", conversations, false, false), eb.phone("bob", "b1", conversations, false, false)
	l.send(`<message type='chat' to='bob@kd11b.test' id='h1'><body>hi</body></message>`)
	b.expect("hi", isMsg("hi"))
	rings := func(el *xmpp.Element) bool { return el.Child(jmiNS, "propose") != nil }

	l.sid = "call-out-1"
	l.propose("bob@kd11b.test")
	l.hear("reject")
	b.quiet(time.Second, rings)
	b.sid = "call-in-1"
	b.propose("leo@kd11a.test")
	l.quiet(time.Second, rings)
	// Nor app to app in a room elsewhere, where this server isn't in the call.
	meera.must(t, "PUT", "/v1/children/leo/people", map[string]any{"addr": "band@conference.kd11b.test", "state": "approved"})
	l.send(`<presence to="band@conference.kd11b.test/leo"><x xmlns="http://jabber.org/protocol/muc"/></presence>`)
	raw := `<jingle xmlns='` + jinNS + `' action='session-initiate' sid='raw-1'/>`
	if e := l.iq("set", "band@conference.kd11b.test/bob", raw); !strings.Contains(e.String(), "calls or attachments are limited") {
		t.Fatalf("a call past the server: %s", e)
	}
	meera.must(t, "PATCH", "/v1/children/leo", map[string]any{"calls": "everyone"})
	if e := l.iq("set", "band@conference.kd11b.test/bob", raw); strings.Contains(e.String(), "are limited") {
		t.Fatalf("calls for everyone: %s", e)
	}
	meera.must(t, "PATCH", "/v1/children/leo", map[string]any{"calls": "close"})

	person(true)
	l.sid = "call-out-2"
	l.propose("bob@kd11b.test")
	b.sid = ""
	b.hear("propose")
	l.say("bob@kd11b.test", "retract")

	// A guardian's call rings in the child's XMPP app, whatever the setting.
	meera.must(t, "PATCH", "/v1/children/leo", map[string]any{"calls": "off"})
	var c store.Conversation
	if code := meera.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{"leo"}}, &c); code >= 300 {
		t.Fatalf("a chat with leo: %d", code)
	}
	meera.must(t, "POST", "/v1/conversations/"+c.ID+"/call", map[string]any{"kind": "audio"})
	l.sid = ""
	l.hear("propose")
	_ = leo
}
