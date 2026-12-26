// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

// Security review, part 2: regression tests for the component port
// (XEP-0114, spec §14.13), TestSEC2_….

import (
	"context"
	"strings"
	"testing"
	"time"

	"homewren/internal/xmpp"
)

func (e *env) portals(bridgeID string) int {
	var n int
	e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM conversations WHERE bridge_id=$1`, bridgeID).Scan(&n)
	return n
}

// answerRoomDisco plays the gateway: if the server asks about room within d,
// it answers with the room's name.
func answerRoomDisco(fc *fakeComp, room string, d time.Duration) bool {
	deadline := time.After(d)
	for {
		select {
		case el, open := <-fc.ch:
			if !open {
				return false
			}
			if el.Name() == "iq" && el.Get("to") == room && el.Get("type") == "get" {
				fc.sendf(`<iq type='result' id='%s' from='%s' to='%s'><query xmlns='http://jabber.org/protocol/disco#info'><identity category='conference' type='text' name='Room'/></query></iq>`,
					el.Get("id"), room, el.Get("from"))
				return true
			}
		case <-deadline:
			return false
		}
	}
}

func isJoin(room string) func(*xmpp.Element) bool {
	return func(el *xmpp.Element) bool {
		return el.Name() == "presence" && strings.HasPrefix(el.Get("to"), room+"/") && el.Get("type") == ""
	}
}

// TestSEC2_ComponentInviteRules (M5): a gateway's group invitation follows
// the person's contact rules for the network, like a bridge's invited_by:
// refused, no portal; requests, a held portal the server doesn't join until
// it is accepted. A gateway can't make a portal by just sending a room's
// messages either.
func TestSEC2_ComponentInviteRules(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	if code := bob.call("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"telegram": map[string]any{"strangers": "refuse", "contacts": false}}}, nil); code != 200 {
		t.Fatalf("contact rules: %d", code)
	}
	// A stranger's direct invitation, and one the gateway sends itself.
	for i, inv := range []string{
		`<message from='+15550100@` + tgDomain + `' to='bob@` + domain + `' id='i1'><x xmlns='jabber:x:conference' jid='-100300@` + tgDomain + `'/></message>`,
		`<message from='` + tgDomain + `' to='bob@` + domain + `' id='i2'><x xmlns='jabber:x:conference' jid='-100301@` + tgDomain + `'/></message>`,
		`<message from='-100302@` + tgDomain + `' to='bob@` + domain + `' id='i3'><x xmlns='http://jabber.org/protocol/muc#user'><invite from='+15550102@` + tgDomain + `'/></x></message>`,
	} {
		fc.send(inv)
		answerRoomDisco(fc, []string{"-100300@", "-100301@", "-100302@"}[i]+tgDomain, 700*time.Millisecond)
	}
	// Messages from a room nobody joined.
	fc.sendf(`<message type='groupchat' from='-100303@%s/Mallory' to='bob@%s/homewren-gateway' id='g1'><body>buy now</body></message>`, tgDomain, domain)
	time.Sleep(300 * time.Millisecond)
	if n := e.portals(reg.Bridge.ID); n != 0 {
		t.Fatalf("refused invitations made %d portals", n)
	}

	// Requests: the invitation waits in Bob's Requests, and the server
	// joins the room only once he accepts.
	bob.call("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"telegram": map[string]any{"strangers": "requests", "contacts": false}}}, nil)
	room := "-100304@" + tgDomain
	fc.sendf(`<message from='+15550104@%s' to='bob@%s' id='i4'><x xmlns='jabber:x:conference' jid='%s'/></message>`, tgDomain, domain, room)
	answerRoomDisco(fc, room, time.Second)
	var reqs []string
	waitFor(t, "the request", func() bool {
		reqs = nil
		for _, r := range bob.requests() {
			reqs = append(reqs, r.Conv.ID)
		}
		return len(reqs) == 1
	})
	fc.quiet(400*time.Millisecond, isJoin(room))
	// The room's messages don't flow into a held portal.
	fc.sendf(`<message type='groupchat' from='%s/Charlie' to='bob@%s/homewren-gateway' id='g2'><body>hello?</body></message>`, room, domain)
	time.Sleep(200 * time.Millisecond)
	if n := e.storedMessages(reqs[0]); n != 0 {
		t.Fatalf("%d messages in a held portal the server never joined", n)
	}
	if code := bob.call("POST", "/v1/requests/"+reqs[0]+"/accept", nil, nil); code != 200 {
		t.Fatalf("accept: %d", code)
	}
	// Accepting wakes the gateway's session: it joins at once, before Bob
	// says anything.
	answerRoomDisco(fc, room, 2*time.Second)
	fc.expect("the join after accepting", isJoin(room))
}

// TestSEC2_ComponentRevokedGrant (M6): a gateway works for its owner only
// while their reach is open: lowering it stops what goes out at once, and
// the gateway is told they went offline.
func TestSEC2_ComponentRevokedGrant(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	fc.send(`<message from='+15550100@` + tgDomain + `' to='bob@` + domain + `' type='chat' id='tg1'><body>Hi Bob</body></message>`)
	c := portalWith(t, bob, "direct")
	bob.say(c.ID, "before")
	fc.expect("the message", bodyIs("before"))
	x := e.login("bob", "phone")
	x.send(`<presence><show>away</show></presence>`)
	// Telegram's lock is red, so the gateway never learns Bob's status (§6.12).
	fc.quiet(400*time.Millisecond, func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("to") == tgDomain })

	// The owner's reach drops below open: the gateway forgets them at once
	// (offline).
	setReach(t, alice, "bob", "verified")
	fc.expect("Bob offline for the gateway", func(el *xmpp.Element) bool {
		return el.Name() == "presence" && el.Get("type") == "unavailable" && strings.HasPrefix(el.Get("from"), "bob@")
	})
	x.send(`<presence><show>dnd</show></presence>`)
	fc.quiet(400*time.Millisecond, func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("to") == tgDomain })
	// Nor does anything from the gateway reach them.
	fc.send(`<message from='+15550100@` + tgDomain + `' to='bob@` + domain + `' type='chat' id='tg9'><body>Still there?</body></message>`)
	fc.expect("service-unavailable", errorFor("tg9"))
	_ = c
}

// TestSEC2_ComponentNoEnumeration (M7): a gateway can't tell a missing
// account from one that didn't allow it or whose reach doesn't cover it:
// the same service-unavailable, with no name.
func TestSEC2_ComponentNoEnumeration(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	e.user("bob")
	e.user("dave")
	reg := registerComp(t, alice, "telegram", "dave", "Telegram", tgDomain, "telegram.org")
	setReach(t, alice, "dave", "local")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	var answers []string
	for _, to := range []string{"nobody", "bob", "dave"} {
		id := "m-" + to
		fc.sendf(`<message from='+15550100@%s' to='%s@%s' type='chat' id='%s'><body>Hi</body></message>`, tgDomain, to, domain, id)
		el := fc.expect("the refusal", errorFor(id))
		s := el.Child("", "error").String()
		if strings.Contains(s, "Bob") || strings.Contains(s, "Dave") {
			t.Errorf("%s: the refusal names them: %s", to, s)
		}
		answers = append(answers, stanzaErr(el)+"|"+s)
		// The same for a privileged message the gateway claims is theirs.
		pid := "p-" + to
		fc.sendf(`<message from='%s' to='%s' id='%s'><privilege xmlns='urn:xmpp:privilege:2'><forwarded xmlns='urn:xmpp:forward:0'>`+
			`<message xmlns='jabber:client' from='%s@%s' to='+15550100@%s' type='chat' id='x'><body>x</body></message></forwarded></privilege></message>`,
			tgDomain, domain, pid, to, domain, tgDomain)
		pel := fc.expect("the privileged refusal", errorFor(pid))
		ps := pel.Child("", "error").String()
		if strings.Contains(ps, "Bob") || strings.Contains(ps, "Dave") {
			t.Errorf("%s: the privileged refusal names them: %s", to, ps)
		}
		answers = append(answers, stanzaErr(pel)+"|"+ps)
	}
	for i := 2; i < len(answers); i++ {
		if answers[i] != answers[i%2] {
			t.Errorf("refusals differ: %q vs %q", answers[i], answers[i%2])
		}
	}
	if !strings.HasPrefix(answers[0], "cancel/service-unavailable") {
		t.Errorf("refusal: %s", answers[0])
	}
}

// TestSEC2_ComponentLows: the gateway can't push iq results at a person's
// apps they never asked for; a refused stranger's subscription isn't
// accepted; links to refused hosts are removed whatever their case.
func TestSEC2_ComponentLows(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	x := e.login("bob", "phone")
	// No grant, nothing asked: an unsolicited result doesn't reach Bob's app.
	fc.sendf(`<iq type='result' id='spoof1' from='%s' to='%s'><query xmlns='jabber:iq:roster'><item jid='mallory@evil.example'/></query></iq>`, tgDomain, x.jid)
	x.quiet(400*time.Millisecond, func(el *xmpp.Element) bool { return el.Get("id") == "spoof1" })

	fc.sendf(`<iq type='result' id='spoof2' from='%s' to='%s'><query xmlns='jabber:iq:roster'/></iq>`, tgDomain, x.jid)
	x.quiet(400*time.Millisecond, func(el *xmpp.Element) bool { return el.Get("id") == "spoof2" })

	// A refused stranger's subscription gets no answer.
	bob.call("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"telegram": map[string]any{"strangers": "refuse", "contacts": false}}}, nil)
	fc.sendf(`<presence type='subscribe' from='+15550199@%s' to='bob@%s'/>`, tgDomain, domain)
	fc.quiet(400*time.Millisecond, func(el *xmpp.Element) bool {
		return el.Name() == "presence" && (el.Get("type") == "subscribed" || el.Get("type") == "subscribe") && el.Get("to") == "+15550199@"+tgDomain
	})
	// Allowed again: accepted both ways, as before.
	bob.call("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"telegram": map[string]any{"strangers": "allow"}}}, nil)
	fc.sendf(`<presence type='subscribe' from='+15550100@%s' to='bob@%s'/>`, tgDomain, domain)
	fc.expect("subscribed", func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("type") == "subscribed" })

	// Links to refused hosts go, in any case.
	fc.sendf(`<message from='+15550100@%s' to='bob@%s' type='chat' id='l1'><body>see HTTPS://FCM.GoogleAPIs.com/x and Https://www.Facebook.com/y</body></message>`, tgDomain, domain)
	c := portalWith(t, bob, "direct")
	waitFor(t, "the message", func() bool {
		for _, m := range bob.history(c.ID) {
			if m.Body != nil && strings.HasPrefix(m.Body.Text, "see ") {
				if strings.Contains(strings.ToLower(m.Body.Text), "googleapis.com/x") || strings.Contains(strings.ToLower(m.Body.Text), "facebook.com/y") {
					t.Fatalf("a link to a refused host stayed: %s", m.Body.Text)
				}
				return true
			}
		}
		return false
	})
}

// TestSEC2_ExternalRelayComponent (spec §6.11): once a group portal has no
// local owner, the server relays nothing more between the room and it,
// either way.
func TestSEC2_ExternalRelayComponent(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	bob := e.user("bob")
	reg := registerComp(t, alice, "telegram", "bob", "Telegram", tgDomain, "telegram.org")
	fc := compLogin(t, e, tgDomain, reg.Secret)
	room := "-100400@" + tgDomain
	occupant := "bob@" + domain + "/homewren-gateway"
	fc.sendf(`<message from='+15550100@%s' to='bob@%s' id='i1'><x xmlns='jabber:x:conference' jid='%s'/></message>`, tgDomain, domain, room)
	answerRoomDisco(fc, room, 2*time.Second)
	fc.expect("the join", isJoin(room))
	fc.sendf(`<presence from='%s/Bob' to='%s'><x xmlns='http://jabber.org/protocol/muc#user'><item affiliation='member' role='participant'/><status code='110'/></x></presence>`, room, occupant)
	g := portalWith(t, bob, "group")
	fc.sendf(`<message type='groupchat' from='%s/Charlie' to='%s' id='g1'><body>first</body></message>`, room, occupant)
	lastMsg(t, bob, g.ID, "first")
	// Bob is no longer an owner (as if the group had lost its local owner).
	if _, err := e.st.Pool.Exec(context.Background(), `UPDATE members SET role='member' WHERE conv_id=$1`, g.ID); err != nil {
		t.Fatal(err)
	}
	bob.say(g.ID, "out")
	fc.quiet(500*time.Millisecond, bodyIs("out"))
	fc.sendf(`<message type='groupchat' from='%s/Charlie' to='%s' id='g2'><body>in</body></message>`, room, occupant)
	time.Sleep(300 * time.Millisecond)
	for _, m := range bob.history(g.ID) {
		if m.Body != nil && m.Body.Text == "in" {
			t.Fatal("a message came in to a group with no local owner")
		}
	}
}
