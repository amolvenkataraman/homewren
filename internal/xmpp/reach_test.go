// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

// Reach, contact rules and requests over XMPP (spec §6.10, §14.10):
// RE2, RE5, RQ1 and the XMPP half of RQ3 in docs/02-PROTOTYPE-TODAY.md.

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"homewren/internal/api"
	"homewren/internal/store"
	"homewren/internal/xmpp"
)

func stanzaErr(el *xmpp.Element) string {
	if el == nil || el.Get("type") != "error" {
		return ""
	}
	e := el.Child("", "error")
	if e == nil || len(e.Children) == 0 {
		return "?"
	}
	return e.Get("type") + "/" + e.Children[0].Name()
}

func errorFor(id string) func(*xmpp.Element) bool {
	return func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == id }
}

func (h *hfcp) requests() []store.RequestInfo {
	h.e.t.Helper()
	var rs []store.RequestInfo
	h.call("GET", "/v1/requests", nil, &rs)
	return rs
}

func (h *hfcp) listed(convID string) bool {
	var cs []store.Conversation
	h.call("GET", "/v1/conversations", nil, &cs)
	for _, c := range cs {
		if c.ID == convID {
			return true
		}
	}
	return false
}

func (e *env) storedMessages(convID string) int {
	var n int
	e.st.Pool.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE conv_id=$1`, convID).Scan(&n)
	return n
}

func setReach(t *testing.T, admin *hfcp, addr, reach string) {
	t.Helper()
	if code := admin.call("PATCH", "/v1/admin/users/"+addr, map[string]any{"reach": reach}, nil); code != 200 {
		t.Fatalf("reach %s: %d", addr, code)
	}
}

// RE5: an account whose reach doesn't cover XMPP looks like no account.
func TestRE5InboundXMPPReach(t *testing.T) {
	ea, eb, _ := pair(t, "re5a.test", "re5b.test")
	root := ea.user("root")
	ea.user("kid")
	eb.user("bob")
	setReach(t, root, "kid", "local")
	cb := eb.login("bob", "laptop")

	cb.send(`<message type="chat" to="kid@re5a.test" id="k1"><body>hi kid</body></message>`)
	k := stanzaErr(cb.expect("bounce k1", errorFor("k1")))
	cb.send(`<message type="chat" to="nobody@re5a.test" id="k2"><body>hi nobody</body></message>`)
	n := stanzaErr(cb.expect("bounce k2", errorFor("k2")))
	if k != "cancel/service-unavailable" || k != n {
		t.Fatalf("kid %q, nobody %q", k, n)
	}
	for _, q := range []string{`<ping xmlns="urn:xmpp:ping"/>`, `<vCard xmlns="vcard-temp"/>`} {
		if e := stanzaErr(cb.iq("get", "kid@re5a.test", q)); e != "cancel/service-unavailable" {
			t.Fatalf("%s to kid: %q", q, e)
		}
	}
	cb.send(`<presence type="subscribe" to="kid@re5a.test"/>`)
	cb.send(`<presence type="probe" to="kid@re5a.test"/>`)
	cb.quiet(time.Second, func(el *xmpp.Element) bool {
		return el.Name() == "presence" && strings.HasPrefix(el.Get("from"), "kid@")
	})
	// kid can't reach out over XMPP either.
	ck := ea.login("kid", "phone")
	ck.send(`<message type="chat" to="bob@re5b.test" id="o1"><body>out</body></message>`)
	if e := stanzaErr(ck.expect("refusal", errorFor("o1"))); e != "cancel/not-allowed" {
		t.Fatalf("kid out: %q", e)
	}
}

// RQ1: a stranger over XMPP waits in Requests; the sender learns nothing.
func TestRQ1XMPPStranger(t *testing.T) {
	ea, eb, _ := pair(t, "rq1a.test", "rq1b.test")
	alice := ea.user("alice")
	eb.user("bob")
	eb.user("carol")
	eb.user("dave")
	cb := eb.login("bob", "laptop")
	start := 0
	{
		var r struct{ Next int }
		alice.call("GET", "/v1/events?after=0&timeout=0", nil, &r)
		start = r.Next
	}

	cb.send(`<message type="chat" to="alice@rq1a.test" id="s1"><body>hello alice</body></message>`)
	waitTrue(t, "alice's request", func() bool { return len(alice.requests()) == 1 })
	cb.quiet(500*time.Millisecond, func(el *xmpp.Element) bool { return el.Get("type") == "error" })
	r := alice.requests()[0]
	if r.From.Addr != "xmpp:bob@rq1b.test" || r.From.Network != "xmpp" || r.Count != 1 || len(r.Preview) != 1 || r.Preview[0].Text != "hello alice" {
		t.Fatalf("request: %+v", r)
	}
	conv := r.Conv.ID
	if alice.listed(conv) {
		t.Fatal("a request is listed")
	}
	var evs struct{ Events []store.Event }
	alice.call("GET", fmt.Sprintf("/v1/events?after=%d&timeout=0", start), nil, &evs)
	var types []string
	for _, e := range evs.Events {
		types = append(types, e.Type)
	}
	if ts := strings.Join(types, ","); !strings.Contains(ts, "request.new") || strings.Contains(ts, "msg.") {
		t.Fatalf("alice's events: %s", ts)
	}
	// No presence, no vCard for strangers.
	cb.send(`<presence type="subscribe" to="alice@rq1a.test"/>`)
	cb.quiet(time.Second, func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("type") == "subscribed" })
	if e := stanzaErr(cb.iq("get", "alice@rq1a.test", `<vCard xmlns="vcard-temp"/>`)); e != "cancel/service-unavailable" {
		t.Fatalf("vCard for a stranger: %q", e)
	}
	// Accepting shows it, with the message, and answers flow.
	var acc store.Conversation
	if code := alice.call("POST", "/v1/requests/"+conv+"/accept", nil, &acc); code != 200 || !alice.listed(conv) {
		t.Fatalf("accept: %d", code)
	}
	if h := alice.history(conv); len(h) != 1 || body(h[0]) != "hello alice" {
		t.Fatalf("history: %v", h)
	}
	alice.say(conv, "hi bob")
	cb.expect("alice's answer", isMsg("hi bob"))

	// Declining hides it, and later messages aren't stored.
	cc := eb.login("carol", "laptop")
	cc.send(`<message type="chat" to="alice@rq1a.test" id="c1"><body>carol here</body></message>`)
	waitTrue(t, "carol's request", func() bool { return len(alice.requests()) == 1 })
	cconv := alice.requests()[0].Conv.ID
	if code := alice.call("POST", "/v1/requests/"+cconv+"/decline", nil, nil); code != 204 {
		t.Fatalf("decline: %d", code)
	}
	cc.send(`<message type="chat" to="alice@rq1a.test" id="c2"><body>again</body></message>`)
	cc.quiet(700*time.Millisecond, func(el *xmpp.Element) bool { return el.Get("type") == "error" })
	if n := ea.storedMessages(cconv); n != 1 || len(alice.requests()) != 0 || alice.listed(cconv) {
		t.Fatalf("after decline: %d stored, %d requests", n, len(alice.requests()))
	}

	// A request holds at most store.MaxHeldMessages messages.
	cd := eb.login("dave", "laptop")
	for i := 0; i < store.MaxHeldMessages+5; i++ {
		cd.sendf(`<message type="chat" to="alice@rq1a.test" id="d%d"><body>flood %d</body></message>`, i, i)
	}
	waitTrue(t, "dave's request", func() bool { return len(alice.requests()) == 1 })
	dconv := alice.requests()[0].Conv.ID
	waitTrue(t, "a full request", func() bool { return ea.storedMessages(dconv) >= store.MaxHeldMessages })
	time.Sleep(700 * time.Millisecond) // the five more arrive, and aren't kept
	if n := ea.storedMessages(dconv); n != store.MaxHeldMessages {
		t.Fatalf("held %d messages", n)
	}
}

// RQ3 (XMPP): an allowlisted JID is delivered; refusing strangers looks
// like no account.
func TestRQ3XMPPRules(t *testing.T) {
	ea, eb, _ := pair(t, "rq3a.test", "rq3b.test")
	alice := ea.user("alice")
	eb.user("bob")
	eb.user("erin")
	ca := ea.login("alice", "phone")
	alice.allow("xmpp", "bob@rq3b.test")
	cb := eb.login("bob", "laptop")
	cb.send(`<message type="chat` + `" to="alice@rq3a.test" id="b1"><body>listed</body></message>`)
	ca.expect("bob's message", isMsg("listed"))

	if code := alice.call("PATCH", "/v1/me/contact-rules", map[string]any{"networks": map[string]any{"xmpp": map[string]any{"strangers": "refuse"}}}, nil); code != 200 {
		t.Fatalf("rules: %d", code)
	}
	ce := eb.login("erin", "laptop")
	ce.send(`<message type="chat" to="alice@rq3a.test" id="e1"><body>hi</body></message>`)
	a := stanzaErr(ce.expect("bounce e1", errorFor("e1")))
	ce.send(`<message type="chat" to="nobody@rq3a.test" id="e2"><body>hi</body></message>`)
	n := stanzaErr(ce.expect("bounce e2", errorFor("e2")))
	if a != "cancel/service-unavailable" || a != n || len(alice.requests()) != 0 {
		t.Fatalf("refused %q, nobody %q", a, n)
	}
}

// RE2: a domain running both an HFCP server and XMPP: the person picks the
// protocol, and the two chats are separate.
func TestRE2PickProtocol(t *testing.T) {
	ea, eb, _ := pair(t, "re2a.test", "re2b.test")
	roots := x509.NewCertPool()
	urls := map[string]string{}
	for _, e := range []*env{ea, eb} {
		ts := httptest.NewUnstartedServer(e.api)
		ts.StartTLS()
		t.Cleanup(ts.Close)
		roots.AddCert(ts.Certificate())
		urls[e.domain] = ts.URL
	}
	for _, e := range []*env{ea, eb} {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		if err := e.api.EnableFederation(ctx, api.FedOptions{Mode: "both", URL: urls[e.domain] + "/v1", OpenAllowPrivate: true, RootCAs: roots,
			PollTimeout: time.Second, DiscoveryURL: func(d string) string { return urls[d] + "/.well-known/hfcp" }}); err != nil {
			t.Fatal(err)
		}
		e.api.SetFederationFallback(e.xs.EnsureContact)
		e.api.SetXMPPProbe(e.xs.Probe)
	}
	alice := ea.user("alice")
	bob := eb.user("bob")
	bob.allow("hfcp", "alice@re2a.test")
	bob.allow("xmpp", "alice@re2a.test")

	var lk struct {
		Options []struct {
			Network, Addr        string
			Available, Preferred bool
		}
	}
	alice.call("GET", "/v1/lookup?addr=bob@re2b.test", nil, &lk)
	if len(lk.Options) != 2 || !lk.Options[0].Available || !lk.Options[0].Preferred || lk.Options[0].Network != "hfcp" ||
		!lk.Options[1].Available || lk.Options[1].Addr != "xmpp:bob@re2b.test" {
		t.Fatalf("lookup: %+v", lk)
	}
	h := alice.direct("bob@re2b.test")
	x := alice.direct("xmpp:bob@re2b.test")
	if h.ID == "" || x.ID == "" || h.ID == x.ID {
		t.Fatalf("two chats: %q %q", h.ID, x.ID)
	}
	nets := func(c store.Conversation) string {
		for _, m := range c.Members {
			if strings.Contains(m.Addr, "bob") {
				return m.Network + " " + m.Addr
			}
		}
		return ""
	}
	if nets(h) != "hfcp bob@re2b.test" || nets(x) != "xmpp xmpp:bob@re2b.test" {
		t.Fatalf("members: %q / %q", nets(h), nets(x))
	}
	alice.say(h.ID, "over hfcp")
	alice.say(x.ID, "over xmpp")
	// On re2b.test bob has two chats with alice: one per network.
	waitTrue(t, "bob's two chats", func() bool {
		var cs []store.Conversation
		bob.call("GET", "/v1/conversations", nil, &cs)
		seen := map[string]bool{}
		for _, c := range cs {
			for _, m := range c.Members {
				if strings.Contains(m.Addr, "alice") && c.LastN > 0 {
					seen[m.Network+" "+m.Addr] = true
				}
			}
		}
		return seen["hfcp alice@re2a.test"] && seen["xmpp xmpp:alice@re2a.test"]
	})
	// hfcp: never falls back to XMPP.
	req, _ := http.NewRequest("POST", ea.srv.URL+"/v1/conversations", strings.NewReader(`{"type":"direct","members":["hfcp:nobody@re2b.test"]}`))
	req.Header.Set("Authorization", "Bearer "+alice.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("hfcp:nobody: %d", res.StatusCode)
	}
}
