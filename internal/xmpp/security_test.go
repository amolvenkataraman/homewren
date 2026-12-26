// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

// Security review fixes, part 1, over XMPP (docs/09-DECISIONS.md): bridged
// people and bots are no one to other servers (spec §6.11), and the roster
// holds the household and real contacts only. The HFCP cases are in
// internal/api/security_test.go.

import (
	"context"
	"strings"
	"testing"
	"time"

	"homewren/internal/ids"
	"homewren/internal/xmpp"
)

// account inserts a local account of a kind (bridged, bot) directly.
func (e *env) account(lp, name, kind string) string {
	e.t.Helper()
	id := ids.New(ids.User)
	if _, err := e.st.Pool.Exec(context.Background(), `INSERT INTO users (id, localpart, display_name, password_hash, kind) VALUES ($1, $2, $3, '!', $4)`,
		id, lp, name, kind); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// SEC1 H1 (XMPP): a stranger on another XMPP server gets the same answer
// for a bridged person or a bot as for nobody, even after making itself
// known with a ping, and never reaches them.
func TestSEC1H1BridgedUnreachableXMPP(t *testing.T) {
	ea, eb, _ := pair(t, "s1a.test", "s1b.test")
	ea.user("alice")
	eb.user("bob")
	friend := ea.account("dc.friend", "Friend", "bridged")
	ea.account("helper", "Helper", "bot")
	cb := eb.login("bob", "laptop")
	cb.iq("get", "s1a.test", `<ping xmlns="urn:xmpp:ping"/>`) // bob has a row on A now
	cb.send(`<message type="chat" to="nobody@s1a.test" id="n1"><body>hi</body></message>`)
	missing := stanzaErr(cb.expect("bounce n1", errorFor("n1")))
	for i, who := range []string{"dc.friend", "helper"} {
		id := "m" + string(rune('0'+i))
		cb.send(`<message type="chat" to="` + who + `@s1a.test" id="` + id + `"><body>hi</body></message>`)
		if e := stanzaErr(cb.expect("bounce "+id, errorFor(id))); e != missing {
			t.Fatalf("%s: %q, nobody: %q", who, e, missing)
		}
		for _, q := range []string{`<ping xmlns="urn:xmpp:ping"/>`, `<vCard xmlns="vcard-temp"/>`} {
			if e := stanzaErr(cb.iq("get", who+"@s1a.test", q)); e != "cancel/service-unavailable" {
				t.Fatalf("%s to %s: %q", q, who, e)
			}
		}
		cb.send(`<presence type="subscribe" to="` + who + `@s1a.test"/>`)
		cb.send(`<presence type="probe" to="` + who + `@s1a.test"/>`)
	}
	cb.quiet(time.Second, func(el *xmpp.Element) bool {
		return el.Name() == "presence" && strings.Contains(el.Get("from"), "@s1a.test")
	})
	var n int
	ea.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM members WHERE user_id=$1`, friend).Scan(&n)
	if n != 0 {
		t.Fatal("a stranger reached a bridged person")
	}
}

// SEC1 M3: the roster is the household (people only) and real contacts:
// no bots, no held strangers, and bridged partners never as "Household".
func TestSEC1M3Roster(t *testing.T) {
	ea, eb, _ := pair(t, "s3a.test", "s3b.test")
	alice := ea.user("alice")
	ea.user("carol")
	eb.user("bob")
	ea.account("helper", "Helper", "bot")
	ea.account("dc.friend", "Friend", "bridged")
	if _, _, _, err := ea.st.CreateConversation(context.Background(), alice.user, "direct", []string{"dc.friend"}, nil); err != nil {
		t.Fatal(err)
	}
	cb := eb.login("bob", "laptop")
	cb.send(`<message type="chat" to="alice@s3a.test" id="r1"><body>hello stranger</body></message>`)
	waitTrue(t, "alice's request", func() bool { return len(alice.requests()) == 1 })

	ca := ea.login("alice", "phone")
	q := ca.iq("get", "", `<query xmlns='jabber:iq:roster'/>`).Child("jabber:iq:roster", "query")
	if q == nil {
		t.Fatal("no roster")
	}
	type item struct{ group, sub string }
	got := map[string]item{}
	for _, it := range q.Children {
		g := ""
		if c := it.Child("jabber:iq:roster", "group"); c != nil {
			g = c.Text
		}
		got[it.Get("jid")] = item{g, it.Get("subscription")}
	}
	if c := got["carol@s3a.test"]; c.group != "Household" || c.sub != "both" {
		t.Fatalf("carol: %+v (%v)", c, got)
	}
	if f, ok := got["dc.friend@s3a.test"]; !ok || f.group == "Household" {
		t.Fatalf("bridged partner: %+v (%v)", f, got)
	}
	for _, jid := range []string{"helper@s3a.test", "bob@s3b.test"} {
		if _, ok := got[jid]; ok {
			t.Fatalf("%s is on the roster: %v", jid, got)
		}
	}
}
