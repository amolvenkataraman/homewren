// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"homewren/internal/xmpp"
)

// Status to contacts on other XMPP servers and to gateways (spec §6.12, §14).

func presFrom(bare, typ, show string) func(*xmpp.Element) bool {
	return func(el *xmpp.Element) bool {
		return el.Name() == "presence" && strings.HasPrefix(el.Get("from"), bare) && el.Get("type") == typ && el.ChildText("", "show") == show
	}
}

func anyPresFrom(bare string) func(*xmpp.Element) bool {
	return func(el *xmpp.Element) bool { return el.Name() == "presence" && strings.HasPrefix(el.Get("from"), bare) }
}

// MX1. A contact sees the combined presence from the resource hfcp, not an
// app's own; invisible is unavailable, to a probe and a query too; a
// blocked domain and the switch end it.
func TestMX1ContactElsewhere(t *testing.T) {
	ea, eb, _ := pair(t, "mxa.test", "mxb.test")
	alice, bob := ea.user("alice"), eb.user("bob")
	alice.allow("xmpp", "bob@mxb.test")
	bob.allow("xmpp", "alice@mxa.test")
	cb := eb.login("bob", "laptop")
	ca := ea.login("alice", "phone")
	ca.send(`<presence><show>away</show><status>at the dentist</status></presence>`)
	// No chat yet: nothing.
	cb.quiet(400*time.Millisecond, anyPresFrom("alice@mxa.test"))
	ca.send(`<message type="chat" to="bob@mxb.test" id="m1"><body>hi</body></message>`)
	p := cb.expect("alice away", presFrom("alice@mxa.test", "", "away"))
	if p.Get("from") != "alice@mxa.test/hfcp" || p.ChildText("", "status") != "" {
		t.Fatalf("more than the state: %s", p)
	}
	ca.send(`<presence><show>dnd</show></presence>`)
	cb.expect("alice dnd", presFrom("alice@mxa.test/hfcp", "", "dnd"))

	// Invisible: unavailable, once.
	alice.call("PUT", "/v1/me/status", map[string]any{"status": "invisible"}, nil)
	cb.expect("alice gone", presFrom("alice@mxa.test/hfcp", "unavailable", ""))
	ca.send(`<presence/>`)
	ca.send(`<presence to="bob@mxb.test"/>`) // straight at him: the server's word goes, not the app's
	cb.quiet(500*time.Millisecond, func(el *xmpp.Element) bool {
		return anyPresFrom("alice@mxa.test")(el) && el.Get("type") != "unavailable"
	})
	// A probe gets what an offline person's would.
	cb.send(`<presence type="probe" to="alice@mxa.test"/>`)
	cb.expect("probe answer", presFrom("alice@mxa.test/hfcp", "unavailable", ""))
	// So does a query to an app's full address.
	if e := stanzaErr(cb.iq("get", "alice@mxa.test/phone", `<query xmlns="http://jabber.org/protocol/disco#info"/>`)); e != "cancel/service-unavailable" {
		t.Fatalf("an invisible person's app answered: %q", e)
	}

	alice.call("PUT", "/v1/me/status", map[string]any{"status": "auto"}, nil)
	cb.expect("alice back", presFrom("alice@mxa.test/hfcp", "", ""))
	cb.send(`<presence type="probe" to="alice@mxa.test"/>`)
	cb.expect("probe answer", presFrom("alice@mxa.test/hfcp", "", ""))

	// The switch.
	alice.call("PUT", "/v1/me/status-sharing", map[string]any{"enabled": false}, nil)
	cb.expect("off", presFrom("alice@mxa.test/hfcp", "unavailable", ""))
	cb.send(`<presence type="probe" to="alice@mxa.test"/>`)
	ca.send(`<presence><show>away</show></presence>`)
	cb.quiet(500*time.Millisecond, anyPresFrom("alice@mxa.test"))
	alice.call("PUT", "/v1/me/status-sharing", map[string]any{"enabled": true}, nil)
	cb.expect("on again", presFrom("alice@mxa.test/hfcp", "", "away"))

	// Her admin puts the domain on the third-party list (red).
	if err := ea.st.AddBlockedHost(context.Background(), alice.user.ID, "mxb.test", "relay-decrypting", ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ea.st.RemoveBlockedHost(context.Background(), "mxb.test") })
	cb.expect("red", presFrom("alice@mxa.test/hfcp", "unavailable", ""))
	ca.send(`<presence/>`)
	cb.quiet(500*time.Millisecond, anyPresFrom("alice@mxa.test"))
}

// MX2. A gateway on a yellow lock gets its owner's combined presence; the
// red one next to it nothing.
func TestMX2Gateways(t *testing.T) {
	e := newEnv(t, withComponents)
	alice := e.user("alice")
	tg := registerComp(t, alice, "telegram", "alice", "Telegram", tgDomain, "telegram.org")
	irc := registerComp(t, alice, "irc", "alice", "IRC", "irc."+domain, "irc.example")
	ct := compLogin(t, e, tgDomain, tg.Secret)
	x := e.login("alice", "phone")
	x.send(`<presence/>`)
	ci := compLogin(t, e, "irc."+domain, irc.Secret)
	ci.expect("online", presFrom("alice@"+domain+"/hfcp", "", ""))
	x.send(`<presence><show>dnd</show><status>secret</status></presence>`)
	if p := ci.expect("dnd", presFrom("alice@"+domain+"/hfcp", "", "dnd")); p.ChildText("", "status") != "" {
		t.Fatalf("%s", p)
	}
	alice.call("PUT", "/v1/me/status", map[string]any{"status": "invisible"}, nil)
	ci.expect("gone", presFrom("alice@"+domain+"/hfcp", "unavailable", ""))
	ct.quiet(300*time.Millisecond, anyPresFrom("alice@"+domain))
}
