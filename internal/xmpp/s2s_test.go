// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"homewren/internal/api"
	"homewren/internal/store"
	"homewren/internal/xmpp"
)

// A test certificate authority standing in for WebPKI.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newCA(t *testing.T) *testCA {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(c)
	return &testCA{c, key, pool}
}

// issue signs a server certificate for dom and its groups and upload names,
// for server use only (no client-auth usage, like today's public CAs).
func (ca *testCA) issue(t *testing.T, dom string) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: dom},
		DNSNames: []string{dom, "groups." + dom, "upload." + dom}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// directory stands in for DNS SRV: where each test domain's server listens.
type directory struct {
	mu sync.Mutex
	m  map[string][]xmpp.Target
}

func (d *directory) resolve(_ context.Context, dom string) []xmpp.Target {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.m[strings.TrimPrefix(strings.TrimPrefix(dom, "groups."), "upload.")]
}

func (d *directory) add(e *env, direct bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if direct {
		d.m[e.domain] = []xmpp.Target{{Addr: e.s2sTLS, Direct: true}}
	} else {
		d.m[e.domain] = []xmpp.Target{{Addr: e.s2sAddr}}
	}
}

// pair starts two servers that federate over XMPP with each other.
func pair(t *testing.T, a, b string, opts ...func(*xmpp.Config)) (*env, *env, *directory) {
	ca := newCA(t)
	dir := &directory{m: map[string][]xmpp.Target{}}
	o := append([]func(*xmpp.Config){func(c *xmpp.Config) {
		c.S2S, c.S2SRoots, c.S2SResolve, c.S2SAllowPrivate = true, ca.pool, dir.resolve, true
	}}, opts...)
	ea := newEnvFor(t, a, ca.issue(t, a), o...)
	eb := newEnvFor(t, b, ca.issue(t, b), o...)
	dir.add(ea, false)
	dir.add(eb, true)
	return ea, eb, dir
}

func body(m store.Message) string {
	if m.Body == nil {
		return ""
	}
	return m.Body.Text
}

func waitTrue(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// XS1: two servers, certificates (SASL EXTERNAL): XMPP app to XMPP app and
// HFCP app to XMPP app, both ways, with corrections and the conversation
// marked as reaching another network.
func TestXS1ServerToServerExternal(t *testing.T) {
	ea, eb, _ := pair(t, "alpha.test", "beta.test")
	alice := ea.user("alice")
	bob := eb.user("bob")
	bob.allow("xmpp", "alice@alpha.test") // else her first message is a request (XS1 is about transport)
	ca := ea.login("alice", "phone")
	cb := eb.login("bob", "laptop")

	ca.send(`<message type="chat" to="bob@beta.test" id="x1"><body>hello beta</body><origin-id xmlns="urn:xmpp:sid:0" id="x1"/></message>`)
	m := cb.expect("message "+"hello beta", isMsg("hello beta"))
	if !strings.HasPrefix(m.Get("from"), "alice@alpha.test") {
		t.Fatalf("from = %q", m.Get("from"))
	}
	// Bob's HFCP app sees the same conversation, with Alice as a remote XMPP member.
	h := bob.history(bob.direct("alice@alpha.test").ID)
	if len(h) == 0 || body(h[len(h)-1]) != "hello beta" {
		t.Fatalf("bob's history: %v", h)
	}
	// Bob answers from his HFCP app; Alice's XMPP app gets it.
	bob.say(bob.direct("alice@alpha.test").ID, "hi alpha")
	ca.expect("message "+"hi alpha", isMsg("hi alpha"))
	// Alice corrects her message: Bob sees an edit.
	ca.send(`<message type="chat" to="bob@beta.test" id="x2"><body>hello, beta</body><replace xmlns="urn:xmpp:message-correct:0" id="x1"/></message>`)
	waitTrue(t, "edit on beta", func() bool {
		h := bob.history(bob.direct("alice@alpha.test").ID)
		for _, m := range h {
			if body(m) == "hello, beta" {
				return true
			}
		}
		return false
	})
	// On alpha the conversation reaches another network.
	var c struct {
		Tier     string `json:"tier"`
		Security struct {
			Level string `json:"level"`
		} `json:"security"`
	}
	ea.call("GET", "/v1/conversations/"+alice.direct("bob@beta.test").ID, alice.token, nil, &c)
	if c.Tier != "external" || c.Security.Level != store.LevelPlatform {
		t.Fatalf("conversation tier %q level %q, want external/platform", c.Tier, c.Security.Level)
	}
	if ea.xs.S2SExternal.Load()+eb.xs.S2SExternal.Load() == 0 {
		t.Fatal("no stream authenticated with certificates")
	}
	// A vCard query crosses to beta and back.
	v := ca.iq("get", "bob@beta.test", `<vCard xmlns="vcard-temp"/>`)
	if v.Get("type") != "result" || v.Child("vcard-temp", "vCard").ChildText("", "FN") != "Bob" {
		t.Fatalf("remote vCard: %s", v)
	}
	// Presence: Alice's combined presence reaches Bob, her chat partner.
	ca.send(`<presence><show>away</show></presence>`)
	cb.expect("alice's presence", func(el *xmpp.Element) bool {
		return el.Name() == "presence" && el.Get("from") == "alice@alpha.test/hfcp" && el.ChildText("", "show") == "away"
	})
}

// XS2: without client certificates the servers fall back to dialback
// (XEP-0220), verified by connecting back to the sender's domain.
func TestXS2Dialback(t *testing.T) {
	ea, eb, _ := pair(t, "gamma.test", "delta.test", func(c *xmpp.Config) { c.S2SNoClientCert = true })
	ea.user("alice").allow("xmpp", "delta.test")
	eb.user("bob")
	ca := ea.login("alice", "phone")
	cb := eb.login("bob", "laptop")
	cb.send(`<message type="chat" to="alice@gamma.test" id="d1"><body>via dialback</body></message>`)
	ca.expect("message "+"via dialback", isMsg("via dialback"))
	ca.send(`<message type="chat" to="bob@delta.test" id="d2"><body>and back</body></message>`)
	cb.expect("message "+"and back", isMsg("and back"))
	if ea.xs.S2SDialback.Load() == 0 || eb.xs.S2SDialback.Load() == 0 {
		t.Fatalf("dialback counts %d/%d", ea.xs.S2SDialback.Load(), eb.xs.S2SDialback.Load())
	}
	if ea.xs.S2SExternal.Load()+eb.xs.S2SExternal.Load() != 0 {
		t.Fatal("EXTERNAL used without client certificates")
	}
}

// XS3: a remote XMPP user in a group here: added by an owner after the
// group is opened, joins the room from their server, both ways.
func TestXS3RemoteInGroup(t *testing.T) {
	ea, eb, _ := pair(t, "eps.test", "zeta.test")
	alice := ea.user("alice")
	alice.allow("xmpp", "bob@zeta.test")
	eb.user("bob")
	cb := eb.login("bob", "laptop")
	// Bob writes first, so alpha knows him.
	cb.send(`<message type="chat" to="alice@eps.test" id="g0"><body>hi</body></message>`)
	waitTrue(t, "bob known on eps", func() bool {
		_, ok, _ := ea.st.RemoteUser(context.Background(), "xmpp:bob@zeta.test")
		return ok
	})
	waitTrue(t, "bob's message on eps", func() bool { return len(alice.history(alice.direct("bob@zeta.test").ID)) > 0 })
	var g store.Conversation
	alice.call("POST", "/v1/conversations", map[string]any{"type": "group", "title": "Club", "members": []string{}}, &g)
	conv := g.ID
	if code := ea.call("PATCH", "/v1/conversations/"+conv, alice.token, map[string]any{"federation": "on", "federation_peers": "any"}, nil); code/100 != 2 {
		t.Fatalf("open group: %d", code)
	}
	if code := ea.call("POST", "/v1/conversations/"+conv+"/members", alice.token, map[string]any{"addr": "bob@zeta.test"}, nil); code/100 != 2 {
		t.Fatalf("add bob: %d", code)
	}
	room := strings.ToLower(conv) + "@groups.eps.test"
	cb.expect("invite", func(el *xmpp.Element) bool { // the XEP-0249 invite
		x := el.Child("jabber:x:conference", "x")
		return x != nil && x.Get("jid") == room
	})
	cb.send(`<presence to="` + room + `/Bob"><x xmlns="http://jabber.org/protocol/muc"/></presence>`)
	cb.expect("subject", func(el *xmpp.Element) bool { return el.Name() == "message" && el.Child("", "subject") != nil })
	alice.say(conv, "welcome to the club")
	cb.expect("message "+"welcome to the club", isMsg("welcome to the club"))
	cb.send(`<message type="groupchat" to="` + room + `" id="g1"><body>glad to be here</body></message>`)
	waitTrue(t, "bob's group message", func() bool {
		for _, m := range alice.history(conv) {
			if body(m) == "glad to be here" {
				return true
			}
		}
		return false
	})
}

// XS4: refused peers. A domain on the third-party list is refused before
// any connection, and streams claiming it are closed.
func TestXS4RefusedPeer(t *testing.T) {
	ea, _, _ := pair(t, "eta.test", "theta.test")
	ea.user("alice")
	ca := ea.login("alice", "phone")
	ca.send(`<message type="chat" to="someone@google.com" id="r1"><body>hi</body></message>`)
	el := ca.expect("error", func(el *xmpp.Element) bool { return el.Get("type") == "error" })
	if el.Child("", "error").Child("", "not-allowed") == nil {
		t.Fatalf("want not-allowed, got %s", el)
	}
}

// XS5: push (XEP-0357) to a self-hosted app server over server-to-server
// XMPP: only a count, and the app's secret options, once the app is offline.
func TestXS5PushToAppServer(t *testing.T) {
	ea, eb, _ := pair(t, "iota.test", "kappa.test")
	alice := ea.user("alice")
	carol := ea.user("carol")
	// The app server's account takes pushes from the servers it serves.
	eb.user("push").allow("xmpp", "iota.test")
	app := eb.login("push", "app") // stands in for the app server
	ca := ea.login("alice", "phone")
	r := ca.iq("set", "", `<enable xmlns="urn:xmpp:push:0" jid="push@kappa.test/app" node="n1"><x xmlns="jabber:x:data" type="submit"><field var="FORM_TYPE"><value>http://jabber.org/protocol/pubsub#publish-options</value></field><field var="secret"><value>s3cret</value></field></x></enable>`)
	if r.Get("type") != "result" {
		t.Fatalf("enable: %s", r)
	}
	// While the app is connected, nothing is pushed.
	conv := carol.direct("alice").ID
	carol.say(conv, "one")
	ca.expect("message one", isMsg("one"))
	app.quiet(500*time.Millisecond, func(el *xmpp.Element) bool { return el.Child("", "pubsub") != nil })
	ca.nc.Close()
	waitTrue(t, "alice offline", func() bool { return !ea.xs.Online(alice.user.ID) })
	carol.say(conv, "two")
	iq := app.expect("push", func(el *xmpp.Element) bool { return el.Name() == "iq" && el.Child("", "pubsub") != nil })
	s := iq.String()
	for _, want := range []string{`node="n1"`, "message-count", "s3cret", "urn:xmpp:push:0"} {
		if !strings.Contains(s, want) {
			t.Fatalf("push lacks %s: %s", want, s)
		}
	}
	if strings.Contains(s, "two") || strings.Contains(s, "carol") {
		t.Fatalf("push leaks content: %s", s)
	}
	if !strings.HasPrefix(iq.Get("from"), "iota.test") {
		t.Fatalf("push from %q", iq.Get("from"))
	}
}

// XS6: other XMPP servers are open-tier peers: a peer that resolves to a
// loopback or private address is never dialled, and the sender is told.
func TestXS6NoPrivatePeers(t *testing.T) {
	ea, eb, _ := pair(t, "lambda.test", "mu.test", func(c *xmpp.Config) { c.S2SAllowPrivate = false })
	ea.user("alice")
	eb.user("bob")
	ca := ea.login("alice", "phone")
	ca.send(`<message type="chat" to="bob@mu.test" id="p1"><body>hello?</body></message>`)
	el := ca.expect("bounce", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "p1" })
	if el.Child("", "error").Child("", "remote-server-not-found") == nil {
		t.Fatalf("want remote-server-not-found, got %s", el)
	}
}

// XS7: blocking (XEP-0191) shuts out a person or a server elsewhere.
func TestXS7Blocking(t *testing.T) {
	ea, eb, _ := pair(t, "nu.test", "xi.test")
	ea.user("alice")
	bob := eb.user("bob")
	bob.allow("xmpp", "alice@nu.test")
	eb.user("carol")
	ca := ea.login("alice", "phone")
	cb := eb.login("bob", "laptop")
	ca.send(`<message type="chat" to="bob@xi.test" id="b0"><body>before</body></message>`)
	cb.expect("before", isMsg("before"))

	if r := cb.iq("set", "", `<block xmlns="urn:xmpp:blocking"><item jid="alice@nu.test"/></block>`); r.Get("type") != "result" {
		t.Fatalf("block: %s", r)
	}
	if r := cb.iq("set", "", `<block xmlns="urn:xmpp:blocking"><item jid="carol@xi.test"/></block>`); r.Get("type") != "error" {
		t.Fatalf("blocking a household member: %s", r)
	}
	if r := cb.iq("get", "", `<blocklist xmlns="urn:xmpp:blocking"/>`); !strings.Contains(r.String(), `jid="alice@nu.test"`) {
		t.Fatalf("blocklist: %s", r)
	}
	ca.send(`<message type="chat" to="bob@xi.test" id="b1"><body>after</body></message>`)
	e := ca.expect("refusal", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "b1" })
	if e.Child("", "error").Child("", "service-unavailable") == nil {
		t.Fatalf("want service-unavailable: %s", e)
	}
	for _, m := range bob.history(bob.direct("alice@nu.test").ID) {
		if body(m) == "after" {
			t.Fatal("a blocked message was stored")
		}
	}
	// Bob can't write to someone he blocked; unblocking restores both ways.
	cb.send(`<message type="chat" to="alice@nu.test" id="b2"><body>hm</body></message>`)
	cb.expect("blocked error", func(el *xmpp.Element) bool { return el.Get("type") == "error" && el.Get("id") == "b2" })
	cb.iq("set", "", `<unblock xmlns="urn:xmpp:blocking"/>`)
	ca.send(`<message type="chat" to="bob@xi.test" id="b3"><body>again</body></message>`)
	cb.expect("again", isMsg("again"))
}

// XS8: a paired HFCP server's domain is reached only over HFCP federation,
// with its pinned key. An XMPP stream that authenticates as that domain
// can't speak for anyone there, even an address nobody has seen yet.
func TestXS8PairedDomainNotOverXMPP(t *testing.T) {
	ea, eb, _ := pair(t, "omicron.test", "pi.test")
	ea.user("alice")
	eb.user("bob")
	cb := eb.login("bob", "laptop")
	// pi.test has paired with omicron.test as an HFCP server.
	if err := eb.st.SaveFedPeer(context.Background(), store.FedPeer{Domain: "omicron.test", URL: "https://omicron.test/v1", Key: make([]byte, 32), SAS: "000 000"}); err != nil {
		t.Fatal(err)
	}
	ca := ea.login("alice", "phone")
	ca.send(`<message type="chat" to="bob@pi.test" id="p1"><body>over xmpp</body></message>`)
	cb.quiet(1500*time.Millisecond, isMsg("over xmpp"))
	if _, ok, _ := eb.st.RemoteUser(context.Background(), "alice@omicron.test"); ok {
		t.Fatal("an XMPP stream created a person on a paired HFCP server")
	}
}

// XS9: an HFCP app starts a chat with an XMPP address nobody here knows yet.
// Federation looks for an HFCP server at the domain first; only when the
// domain clearly runs none does the XMPP server take the address. A domain
// whose HFCP server is just down never falls back to XMPP.
func TestXS9HFCPAppStartsXMPPChat(t *testing.T) {
	ea, eb, _ := pair(t, "rho.test", "sigma.test")
	// sigma.test answers 404 for /.well-known/hfcp: no HFCP server there.
	none := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(none.Close)
	roots := x509.NewCertPool()
	roots.AddCert(none.Certificate())
	down := "https://127.0.0.1:1" // nothing listens
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := ea.api.EnableFederation(ctx, api.FedOptions{Mode: "both", URL: "https://rho.test/v1", OpenAllowPrivate: true, RootCAs: roots, PollTimeout: time.Second,
		DiscoveryURL: func(d string) string {
			if d == "sigma.test" {
				return none.URL + "/.well-known/hfcp"
			}
			return down + "/.well-known/hfcp"
		}}); err != nil {
		t.Fatal(err)
	}
	ea.api.SetFederationFallback(ea.xs.EnsureContact)
	alice := ea.user("alice")
	eb.user("bob").allow("xmpp", "rho.test")
	cb := eb.login("bob", "laptop")

	c := alice.direct("bob@sigma.test")
	if c.ID == "" {
		t.Fatal("no conversation with bob@sigma.test")
	}
	alice.say(c.ID, "hello from an HFCP app")
	cb.expect("message from the HFCP app", isMsg("hello from an HFCP app"))

	// tau.test's HFCP server can't be reached: no XMPP stand-in.
	req, _ := http.NewRequest("POST", ea.srv.URL+"/v1/conversations", strings.NewReader(`{"type":"direct","members":["carol@tau.test"]}`))
	req.Header.Set("Authorization", "Bearer "+alice.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode < 400 {
		t.Fatalf("a chat with someone on an unreachable server: %d", res.StatusCode)
	}
	if _, ok, _ := ea.st.RemoteUser(context.Background(), "carol@tau.test"); ok {
		t.Fatal("carol@tau.test was taken as an XMPP contact")
	}
}
