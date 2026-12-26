// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"homewren/internal/api"
	"homewren/internal/config"
	"homewren/internal/fed"
	"homewren/internal/localaccess"
	"homewren/internal/store"
	"homewren/internal/tlsbind"
)

// localEnv is a server whose public name doesn't resolve (the internet is
// down), with its own TLS listener on the loopback standing in for the LAN.
func localEnv(t *testing.T) (*env, string, *localaccess.Access) {
	t.Helper()
	e := newEnv(t, func(c *config.Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a, err := localaccess.New(localaccess.Config{Listen: ln.Addr().String(), Dir: t.TempDir(), PublicURL: "https://chat.invalid", Proxy: []string{"192.0.2.10:8444"}})
	if err != nil {
		t.Fatal(err)
	}
	e.api.EnableLocal(a)
	srv := &http.Server{Handler: e.api.LocalHandler(), TLSConfig: a.TLSConfig()}
	go srv.ServeTLS(ln, "", "")
	t.Cleanup(func() { srv.Close() })
	return e, "https://" + ln.Addr().String(), a
}

var errPin = errors.New("another key than the pinned one")

// pinned is how an app connects to a pinned address: that key or nothing.
func pinned(spki string) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			c, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			if tlsbind.SPKI(c) != spki {
				return errPin
			}
			return nil
		}}}}
}

type addrList struct {
	Key, Fingerprint string
	Public           *string
	API              string
	Addresses        []localaccess.Address
}

func doJSON(t *testing.T, c *http.Client, method, u, token string, in, out any) *http.Response {
	t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, u, body)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, u, err)
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: %v", method, u, err)
		}
	}
	return res
}

func TestLocalAddresses(t *testing.T) {
	e, base, _ := localEnv(t)
	alice := e.user("alice")

	// Only people learn the addresses; discovery says nothing about them.
	if st, _ := e.call("GET", "/v1/addresses", "", nil, nil); st != 401 {
		t.Fatalf("without a token: %d", st)
	}
	if _, b := e.raw("GET", "/.well-known/hfcp", "", nil, ""); bytes.Contains(b, []byte("192.0.2.10")) || bytes.Contains(b, []byte(strings.TrimPrefix(base, "https://"))) {
		t.Fatalf("discovery leaks a local address: %s", b)
	}
	var bot struct{ Token string }
	alice.must("POST", "/v1/bots", map[string]any{"username": "helper_bot", "display_name": "Helper"}, &bot)
	if st, _ := e.call("GET", "/v1/addresses", bot.Token, nil, nil); bot.Token == "" || st != 403 {
		t.Fatalf("a bot: %d", st)
	}

	var l addrList
	alice.must("GET", "/v1/addresses", nil, &l)
	if l.API != e.cfg.PublicURL+"/v1" { // what file URLs begin with, though there is no public address
		t.Fatalf("api: %+v", l)
	}
	if l.Public != nil || len(l.Addresses) != 2 || l.Addresses[0].URL != base || l.Addresses[1].Connect != "192.0.2.10:8444" || l.Addresses[1].URL != "https://chat.invalid:8444" {
		t.Fatalf("addresses: %+v", l)
	}
	key, err := fed.ParseKey(l.Key)
	if err != nil || l.Fingerprint != fed.Fingerprint(key) {
		t.Fatalf("key: %v %+v", err, l)
	}
	pin := l.Addresses[0].SPKI[0]
	c := pinned(pin)

	// A certificate with another key is refused before anything is sent.
	if _, err := pinned("sha256/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=").Get(base + "/v1/tls-binding"); !errors.Is(err, errPin) {
		t.Fatalf("wrong key: %v", err)
	}
	// The server terminates TLS itself, so the check is as strong as anywhere.
	res, err := c.Get(base + "/v1/tls-binding")
	if err != nil {
		t.Fatal(err)
	}
	var st tlsbind.Statement
	json.NewDecoder(res.Body).Decode(&st)
	res.Body.Close()
	seen := tlsbind.Seen{Host: strings.TrimPrefix(base, "https://"), TLS: res.TLS.Version, Binding: tlsbind.Binding(res.TLS), SPKI: pin}
	if r := tlsbind.Check(st, key, seen); r != tlsbind.EndToEnd {
		t.Fatalf("binding: %s", r)
	}
	// A nonce shows that the statement was made now, for a client that can't
	// read its binding (a browser) and whatever the clocks say.
	const nonce = "0123456789abcdefABCDEF"
	doJSON(t, c, "GET", base+"/v1/tls-binding?nonce="+nonce, "", nil, &st)
	if st.Nonce != nonce || !st.Answers(key, nonce) || !st.Verify(key) || st.Answers(key, nonce+"x") {
		t.Fatalf("nonce: %+v", st)
	}
	if res := doJSON(t, c, "GET", base+"/v1/tls-binding?nonce=a%0Ab", "", nil, nil); res.StatusCode != 400 {
		t.Fatalf("a bad nonce: %d", res.StatusCode)
	}
	if len(st.SPKI) != 1 || st.SPKI[0] != pin {
		t.Fatalf("the statement doesn't sign the local certificate: %v", st.SPKI)
	}
	if res.Header.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS on a self-signed address")
	}

	// Discovery asked here points here.
	var d struct{ API string }
	doJSON(t, c, "GET", base+"/.well-known/hfcp", "", nil, &d)
	if d.API != base+"/v1" {
		t.Fatalf("api %q, want %s/v1", d.API, base)
	}
	// Headers can't stand in for a proxy on the local listener, nor can a
	// strange Host make discovery say something odd.
	req, _ := http.NewRequest("GET", base+"/.well-known/hfcp", nil)
	req.Host = "x@evil.example"
	if res, err := c.Do(req); err == nil {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if bytes.Contains(b, []byte("evil")) {
			t.Fatalf("discovery repeats a malformed Host: %s", b)
		}
	}
}

// The public name is gone; people at home sign in, chat and send files over
// the local address, and a phone that switches in the middle of a send
// neither loses nor doubles anything.
func TestLocalChatAndSwitch(t *testing.T) {
	e, base, a := localEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	conv := alice.direct(bob)
	spki, _ := a.Pins()
	c := pinned(spki[0])

	var in struct{ Token string }
	doJSON(t, c, "POST", base+"/v1/auth/login", "", map[string]string{"username": "bob", "password": "password-bob", "device_name": "phone"}, &in)
	if in.Token == "" {
		t.Fatal("couldn't sign in locally")
	}

	// The same token and txn on two addresses: one message.
	send := map[string]any{"txn": "switch-1", "type": "msg.text", "body": map[string]string{"text": "hello"}}
	var m1, m2 store.Message
	alice.must("POST", "/v1/conversations/"+conv.ID+"/messages", send, &m1)
	if res := doJSON(t, c, "POST", base+"/v1/conversations/"+conv.ID+"/messages", alice.token, send, &m2); res.StatusCode != 200 || m1.ID != m2.ID {
		t.Fatalf("a resend on the local address: %d %s, want the original %s", res.StatusCode, m2.ID, m1.ID)
	}

	// Events go on from the same seq, over the local WebSocket.
	var page struct {
		Next   int64
		Events []store.Event
	}
	alice.must("GET", "/v1/events?after=0&timeout=0", nil, &page)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, strings.Replace(base, "https", "wss", 1)+"/v1/ws", &websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{TLSClientConfig: c.Transport.(*http.Transport).TLSClientConfig.Clone()}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	write := func(v any) {
		b, _ := json.Marshal(v)
		if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	write(map[string]any{"op": "auth", "token": alice.token})
	write(map[string]any{"op": "sync", "after": page.Next})
	var m3 store.Message
	bob.must("POST", "/v1/conversations/"+conv.ID+"/messages", map[string]any{"txn": "b1", "type": "msg.text", "body": map[string]string{"text": "hi"}}, &m3)
	news := 0
	for news == 0 {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Op     string
			Events []store.Event
		}
		json.Unmarshal(b, &f)
		for _, ev := range f.Events {
			if ev.Seq <= page.Next {
				t.Fatalf("event %d again after switching at %d", ev.Seq, page.Next)
			}
			if ev.Type == "msg.new" {
				news++
			}
		}
	}

	// Files: the signature covers the path, not the host.
	up, _ := http.NewRequest("POST", base+"/v1/"+"media", strings.NewReader("a small file"))
	up.Header.Set("Authorization", "Bearer "+in.Token)
	up.Header.Set("Content-Type", "text/plain")
	res, err := c.Do(up)
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ ID string }
	json.NewDecoder(res.Body).Decode(&f)
	res.Body.Close()
	var m4 store.Message
	doJSON(t, c, "POST", base+"/v1/conversations/"+conv.ID+"/messages", in.Token, map[string]any{"txn": "f1", "type": "msg.file", "files": []map[string]string{{"id": f.ID}}}, &m4)
	if len(m4.Files) != 1 || !strings.HasPrefix(m4.Files[0].URL, e.srv.URL+"/v1/") {
		t.Fatalf("file message: %+v", m4)
	}
	res, err = c.Get(base + strings.TrimPrefix(m4.Files[0].URL, e.srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "a small file" {
		t.Fatalf("download on the local address: %d %s", res.StatusCode, b)
	}
}

// A listener set beside a proxy: a client address claimed in a header on the
// local listener is ignored, even from a trusted proxy's address.
func TestLocalIgnoresProxyHeaders(t *testing.T) {
	e, base, a := localEnv(t)
	e.register("alice")
	spki, _ := a.Pins()
	c := pinned(spki[0])
	req, _ := http.NewRequest("GET", base+"/v1/tls-binding", nil)
	req.Header.Set("X-Forwarded-Proto", "http")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var st tlsbind.Statement
	json.NewDecoder(res.Body).Decode(&st)
	if res.StatusCode != 200 || st.TLS != tlsbind.AtServer {
		t.Fatalf("%d %+v", res.StatusCode, st)
	}
}

// Discovery at the public name on a local proxy's own port points there.
func TestDiscoveryAtLocalProxyPort(t *testing.T) {
	e := newEnv(t)
	cfg := e.cfg
	cfg.Insecure, cfg.PublicURL = false, "https://chat.invalid"
	cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	s := api.New(cfg, e.st, testHub(), e.disk)
	a, err := localaccess.New(localaccess.Config{PublicURL: cfg.PublicURL, Proxy: []string{"192.0.2.10:8444"}})
	if err != nil {
		t.Fatal(err)
	}
	s.EnableLocal(a)
	for host, want := range map[string]string{
		"chat.invalid": "https://chat.invalid/v1", "chat.invalid:8444": "https://chat.invalid:8444/v1",
		"chat.invalid:9": "https://chat.invalid/v1", "evil.example:8444": "https://chat.invalid/v1",
	} {
		r := httptest.NewRequest("GET", "/.well-known/hfcp", nil)
		r.Host, r.RemoteAddr = host, "127.0.0.1:5"
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var d struct{ API string }
		json.Unmarshal(w.Body.Bytes(), &d)
		if d.API != want {
			t.Errorf("at %s: api %q, want %q", host, d.API, want)
		}
	}
}
