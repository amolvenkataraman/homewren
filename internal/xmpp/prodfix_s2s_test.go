// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"testing"
	"time"

	"homewren/internal/xmpp"
)

// Finding 5: a stranger's server can't make this one create users, devices
// or sessions by writing to the groups service or the bare domain. Pings
// are still answered.
func TestProdS2SStrangers(t *testing.T) {
	ea, eb, _ := pair(t, "eta.test", "theta.test")
	ea.user("alice")
	eb.user("mallory")
	m := eb.login("mallory", "laptop")
	m.sendf(`<presence to='c_nosuchroom@groups.eta.test/M'><x xmlns='http://jabber.org/protocol/muc'/></presence>`)
	r := m.expect("presence error", func(el *xmpp.Element) bool { return el.Name() == "presence" && el.Get("type") == "error" })
	if stanzaErr(r) != "auth/registration-required" {
		t.Fatalf("join as a stranger: %s", r)
	}
	if r := m.iq("get", "groups.eta.test", `<query xmlns='http://jabber.org/protocol/disco#info'/>`); r.Get("type") != "error" {
		t.Fatalf("disco as a stranger: %s", r)
	}
	if r := m.iq("get", "eta.test", `<ping xmlns='urn:xmpp:ping'/>`); r.Get("type") != "result" {
		t.Fatalf("ping the domain: %s", r)
	}
	if r := m.iq("get", "groups.eta.test", `<ping xmlns='urn:xmpp:ping'/>`); r.Get("type") != "result" {
		t.Fatalf("ping the groups service: %s", r)
	}
	if _, ok, _ := ea.st.RemoteUser(context.Background(), "xmpp:mallory@theta.test"); ok {
		t.Fatal("a stranger's stanzas created a remote user")
	}
}

// Finding 5: new remote contacts are capped per XMPP domain.
func TestProdS2SPerDomainCap(t *testing.T) {
	ea, eb, _ := pair(t, "iota.test", "kappa.test", func(c *xmpp.Config) { c.S2SMaxPerDomain = 2 })
	ea.user("alice").allow("xmpp", "kappa.test")
	for i, name := range []string{"bob", "charlie", "dave"} {
		eb.user(name)
		c := eb.login(name, "laptop")
		c.sendf(`<message type="chat" to="alice@iota.test" id="m%d"><body>hello from %s</body></message>`, i, name)
		if i < 2 {
			waitTrue(t, name+" known", func() bool {
				_, ok, _ := ea.st.RemoteUser(context.Background(), "xmpp:"+name+"@kappa.test")
				return ok
			})
			continue
		}
		r := c.expect("error", errorFor(fmt.Sprintf("m%d", i)))
		if stanzaErr(r) != "cancel/not-allowed" {
			t.Fatalf("third contact: %s", r)
		}
		if _, ok, _ := ea.st.RemoteUser(context.Background(), "xmpp:dave@kappa.test"); ok {
			t.Fatal("the cap let a third contact in")
		}
	}
}

// Finding 5: dialback checks (each dials out on the peer's behalf) are one
// at a time per stream, capped per stream and rate-limited per address.
func TestProdDialbackLimits(t *testing.T) {
	ea, _, _ := pair(t, "lambda.test", "mu.test")
	nc, err := tls.Dial("tcp", ea.s2sTLS, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	rd := xmpp.NewReader(nc)
	write := func(s string) {
		nc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := nc.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	read := func() *xmpp.Element {
		nc.SetReadDeadline(time.Now().Add(10 * time.Second))
		el, err := rd.Next()
		if err != nil {
			t.Fatal(err)
		}
		return el
	}
	write(`<?xml version='1.0'?><stream:stream xmlns='jabber:server' xmlns:stream='http://etherx.jabber.org/streams' xmlns:db='jabber:server:dialback' from='mu.test' to='lambda.test' version='1.0'>`)
	if h := read(); h.Name() != "stream" {
		t.Fatal(h)
	}
	if f := read(); f.Name() != "features" {
		t.Fatal(f)
	}
	var types []string
	for i := 0; i < 7; i++ {
		write(fmt.Sprintf(`<db:result from='nowhere%d.example' to='lambda.test'>key</db:result>`, i))
		types = append(types, read().Get("type"))
	}
	// Burst 5 per address: the first five are checked (and fail: nobody
	// answers for those domains), then the address must wait.
	if fmt.Sprint(types) != "[invalid invalid invalid invalid invalid error error]" {
		t.Fatalf("dialback answers: %v", types)
	}
	for i := 7; i < 20; i++ {
		write(fmt.Sprintf(`<db:result from='nowhere%d.example' to='lambda.test'>key</db:result>`, i))
		el := read()
		if el.Name() == "error" {
			if el.Child("", "policy-violation") == nil {
				t.Fatalf("stream error: %s", el)
			}
			return
		}
	}
	t.Fatal("the stream must close after too many dialback requests")
}
