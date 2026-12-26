// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

// An admin's limits over XMPP (spec §6.15), as LI1 to LI3 in
// internal/api/limits_test.go are over HFCP.

import (
	"strings"
	"testing"
	"time"

	"homewren/internal/xmpp"
)

func TestLI7XMPP(t *testing.T) {
	ea, eb, _ := pair(t, "li7a.test", "li7b.test")
	root := ea.user("root")
	ea.user("alice")
	for _, n := range []string{"bob", "charlie", "dave"} {
		eb.user(n).allow("xmpp", "alice@li7a.test")
	}
	limit := func(body map[string]any) { t.Helper(); root.must(t, "PATCH", "/v1/admin/users/alice", body) }
	limit(map[string]any{"reach": "servers", "limits": map[string]any{"new_per_day": 1, "per_hour": 3}})
	ca, cb, cc := ea.login("alice", "phone"), eb.login("bob", "laptop"), eb.login("charlie", "laptop")
	fromAlice := func(el *xmpp.Element) bool { return strings.HasPrefix(el.Get("from"), "alice@") }
	refused := func(id string) {
		t.Helper()
		if e := stanzaErr(ca.expect("a refusal", errorFor(id))); e == "" {
			t.Fatalf("%s wasn't refused", id)
		}
	}

	// Subscriptions, queries and rooms would reach people without being counted.
	ca.send(`<presence type="subscribe" to="charlie@li7b.test"/>`)
	ca.send(`<presence to="room@conference.li7b.test/alice"/>`)
	ca.send(`<message type="groupchat" to="room@conference.li7b.test" id="r1"><body>spam</body></message>`)
	refused("r1")
	if e := stanzaErr(ca.iq("get", "charlie@li7b.test", `<vCard xmlns="vcard-temp"/>`)); e != "cancel/not-allowed" {
		t.Fatalf("a query to a stranger: %q", e)
	}

	ca.send(`<message type="chat" to="bob@li7b.test" id="m1"><body>one</body></message>`)
	cb.expect("the first", isMsg("one"))
	ca.send(`<message type="chat" to="charlie@li7b.test" id="c1"><body>a second person</body></message>`)
	refused("c1")
	for _, x := range []string{"two", "three"} {
		ca.send(`<message type="chat" to="bob@li7b.test" id="` + x + `"><body>` + x + `</body></message>`)
		cb.expect(x, isMsg(x))
	}
	ca.send(`<message type="chat" to="bob@li7b.test" id="m4"><body>four</body></message>`)
	refused("m4")
	cb.quiet(500*time.Millisecond, isMsg("four"))
	cc.quiet(500*time.Millisecond, fromAlice)

	// Below "servers" nothing goes out at all.
	limit(map[string]any{"reach": "verified", "limits": map[string]any{}})
	ca.send(`<message type="chat" to="bob@li7b.test" id="m5"><body>five</body></message>`)
	refused("m5")
}
