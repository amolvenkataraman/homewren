// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/api"
	"homewren/internal/config"
	"homewren/internal/hub"
	"homewren/internal/media"
	"homewren/internal/mirror"
	"homewren/internal/store"
	"homewren/internal/xmpp"
	"homewren/migrations"
)

// Integration tests: each test gets a fresh database cloned from a migrated
// template (per process, so concurrent runs don't collide), an API server
// and an XMPP server on loopback ports.

const domain = "hfcp.test"

var (
	adminURL string
	tmplName = fmt.Sprintf("homewren_xtest_template_%d", os.Getpid())
	dbSeq    atomic.Int64
)

func TestMain(m *testing.M) {
	adminURL = os.Getenv("DATABASE_URL")
	if adminURL == "" {
		fmt.Println("DATABASE_URL not set: skipping integration tests")
		os.Exit(0)
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		panic(err)
	}
	admin.Exec(ctx, `DROP DATABASE IF EXISTS `+tmplName+` WITH (FORCE)`)
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+tmplName); err != nil {
		panic(err)
	}
	tp, err := pgxpool.New(ctx, dbURL(tmplName))
	if err != nil {
		panic(err)
	}
	if err := store.Migrate(ctx, tp, migrations.FS); err != nil {
		panic(err)
	}
	tp.Close()
	code := m.Run()
	admin.Exec(ctx, `DROP DATABASE IF EXISTS `+tmplName+` WITH (FORCE)`)
	admin.Close()
	os.Exit(code)
}

func dbURL(name string) string {
	u, _ := url.Parse(adminURL)
	u.Path = "/" + name
	return u.String()
}

type env struct {
	t        *testing.T
	domain   string
	st       *store.Store
	srv      *httptest.Server
	xs       *xmpp.Server
	api      *api.Server
	addr     string // STARTTLS port
	tlsAddr  string // direct TLS port
	clientTL *tls.Config
	s2sAddr  string // server-to-server STARTTLS port, with Config.S2S
	s2sTLS   string // server-to-server direct TLS port
	compAddr string // the component port, with Config.ComponentAddr set
}

func selfSigned(t *testing.T) tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: domain},
		DNSNames: []string{domain, "localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func newEnv(t *testing.T, opts ...func(*xmpp.Config)) *env {
	t.Helper()
	return newEnvFor(t, domain, selfSigned(t), opts...)
}

// newEnvFor starts a server for dom with the given certificate.
func newEnvFor(t *testing.T, dom string, cert tls.Certificate, opts ...func(*xmpp.Config)) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	name := fmt.Sprintf("homewren_xtest_%d_%d", os.Getpid(), dbSeq.Add(1))
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name+` TEMPLATE `+tmplName); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dbURL(name))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DatabaseURL: dbURL(name), Domain: dom, DataDir: t.TempDir(), AllowRegister: true, GroupLimit: 50,
		UploadMax: 1 << 20, AuthBurst: 1000, CORSOrigins: []string{"*"}, Insecure: true,
		XMPP: true, XMPPDomain: dom, XMPPAddr: ":5222", XMPPTLSAddr: ":5223"}
	st := store.New(pool, cfg.Domain, cfg.GroupLimit)
	if cfg.AllowRegister {
		st.Defaults.Registration = "open"
	}
	st.Defaults.Bots = "everyone"
	disk, err := media.NewDisk(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, domain: dom}
	e.srv = httptest.NewUnstartedServer(nil)
	e.srv.Start()
	cfg.PublicURL = e.srv.URL
	st.FirstUserAdmin = true
	if err := st.Init(ctx, cfg.PublicURL); err != nil {
		t.Fatal(err)
	}
	h := hub.New()
	h.Presence.SetTimings(20*time.Millisecond, 150*time.Millisecond, 300*time.Millisecond)
	a := api.New(cfg, st, h, disk)
	xc := xmpp.Config{Domain: dom, TLS: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13},
		PublicURL: cfg.PublicURL, UploadMax: cfg.UploadMax, AuthBurst: 1000, ResumeFor: time.Minute,
		ComponentKeyFile: api.ComponentKeyFile(cfg)}
	for _, o := range opts {
		o(&xc)
	}
	if e.xs, err = xmpp.New(ctx, xc, st, h, disk); err != nil {
		t.Fatal(err)
	}
	e.xs.OnMsg = a.QueueMessagePush
	a.Mirror().SetTimings(mirror.Timings{Settle: 10 * time.Millisecond, Recheck: 100 * time.Millisecond, Sweep: 500 * time.Millisecond,
		Refresh: time.Minute, Retry: 100 * time.Millisecond, GiveUp: time.Minute, Cleanup: time.Hour})
	e.xs.UseMirror(a.Mirror())
	go a.Mirror().Run(ctx)
	a.Mount("PUT /v1/xmpp-upload/{slot}/{name}", e.xs.UploadHandler())
	a.Mount("GET /v1/xmpp-upload/{slot}/{name}", e.xs.UploadHandler())
	e.srv.Config.Handler = a
	e.api = a
	for i, direct := range []bool{false, true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go e.xs.ServeListener(ctx, ln, direct)
		if i == 0 {
			e.addr = ln.Addr().String()
		} else {
			e.tlsAddr = ln.Addr().String()
		}
	}
	if xc.ComponentAddr != "" {
		ln, err := net.Listen("tcp", xc.ComponentAddr)
		if err != nil {
			t.Fatal(err)
		}
		go e.xs.ServeComponentListener(ctx, ln)
		e.compAddr = ln.Addr().String()
	}
	if xc.S2S {
		for i, direct := range []bool{false, true} {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go e.xs.ServeS2SListener(ctx, ln, direct)
			if i == 0 {
				e.s2sAddr = ln.Addr().String()
			} else {
				e.s2sTLS = ln.Addr().String()
			}
		}
	}
	e.clientTL = &tls.Config{InsecureSkipVerify: true, ServerName: dom}
	t.Cleanup(func() {
		cancel()
		e.srv.CloseClientConnections()
		e.srv.Close()
		pool.Close()
		admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
		admin.Close()
	})
	return e
}

// --- a tiny HFCP API client ---

type hfcp struct {
	e     *env
	token string
	user  store.User
}

func (e *env) call(method, path, token string, in, out any) int {
	e.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 {
		e.t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, b)
	}
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("decode %s: %v", b, err)
		}
	}
	return res.StatusCode
}

// user registers name (password "password-<name>") and logs in an API device.
func (e *env) user(name string) *hfcp {
	e.t.Helper()
	e.call("POST", "/v1/auth/register", "", map[string]string{"username": name, "password": "password-" + name,
		"display_name": strings.ToUpper(name[:1]) + name[1:]}, nil)
	var out struct {
		Token string     `json:"token"`
		User  store.User `json:"user"`
	}
	e.call("POST", "/v1/auth/login", "", map[string]string{"username": name, "password": "password-" + name, "device_name": "web"}, &out)
	return &hfcp{e: e, token: out.Token, user: out.User}
}

func (h *hfcp) call(method, path string, in, out any) int {
	h.e.t.Helper()
	return h.e.call(method, path, h.token, in, out)
}

var txnN atomic.Int64

func (h *hfcp) say(convID, text string) store.Message {
	h.e.t.Helper()
	var m store.Message
	h.call("POST", "/v1/conversations/"+convID+"/messages", map[string]any{"txn": fmt.Sprintf("t%d", txnN.Add(1)),
		"type": "msg.text", "body": map[string]string{"text": text}}, &m)
	return m
}

func (h *hfcp) history(convID string) []store.Message {
	h.e.t.Helper()
	var r struct{ Messages []store.Message }
	h.call("GET", "/v1/conversations/"+convID+"/messages?limit=200", nil, &r)
	return r.Messages
}

// allow puts an address or a domain on the person's list for a network
// (spec §6.10): without it, strangers' first messages are held as requests.
func (h *hfcp) allow(network, match string) {
	h.e.t.Helper()
	if code := h.call("PUT", "/v1/me/contact-rules/allow", map[string]string{"network": network, "match": match}, nil); code != 204 {
		h.e.t.Fatalf("allow %s %s: %d", network, match, code)
	}
}

func (h *hfcp) direct(addr string) store.Conversation {
	var c store.Conversation
	h.call("POST", "/v1/conversations", map[string]any{"type": "direct", "members": []string{addr}}, &c)
	return c
}

// waitFor polls until ok returns true.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// --- a raw XMPP client over TLS ---

type xc struct {
	t    *testing.T
	e    *env
	nc   net.Conn
	rd   *xmpp.Reader
	jid  string
	n    int
	user string
	ch   chan *xmpp.Element // after login, a goroutine reads into ch (a read timeout would break the decoder)
}

func (c *xc) pump() {
	c.ch = make(chan *xmpp.Element, 1000)
	go func() {
		defer close(c.ch)
		for {
			c.nc.SetReadDeadline(time.Time{})
			el, err := c.rd.Next()
			if err != nil {
				return
			}
			c.ch <- el
		}
	}()
}

func (e *env) dial(direct bool) *xc {
	e.t.Helper()
	var nc net.Conn
	var err error
	if direct {
		nc, err = tls.Dial("tcp", e.tlsAddr, e.clientTL)
	} else {
		nc, err = net.Dial("tcp", e.addr)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	c := &xc{t: e.t, e: e, nc: nc, rd: xmpp.NewReader(nc)}
	e.t.Cleanup(func() { nc.Close() })
	return c
}

func (c *xc) send(s string) {
	c.t.Helper()
	c.nc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.nc.Write([]byte(s)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *xc) sendf(format string, args ...any) { c.t.Helper(); c.send(fmt.Sprintf(format, args...)) }

func (c *xc) try(d time.Duration) (*xmpp.Element, error) {
	if c.ch != nil {
		select {
		case el, ok := <-c.ch:
			if !ok {
				return nil, fmt.Errorf("connection closed")
			}
			return el, nil
		case <-time.After(d):
			return nil, fmt.Errorf("timeout")
		}
	}
	c.nc.SetReadDeadline(time.Now().Add(d))
	return c.rd.Next()
}

func (c *xc) next() *xmpp.Element {
	c.t.Helper()
	el, err := c.try(5 * time.Second)
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	return el
}

// expect reads until an element matches, failing after 5 s.
func (c *xc) expect(what string, ok func(*xmpp.Element) bool) *xmpp.Element {
	c.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		el, err := c.try(time.Until(deadline))
		if err != nil {
			c.t.Fatalf("waiting for %s: %v", what, err)
		}
		if ok(el) {
			return el
		}
	}
	c.t.Fatalf("no %s", what)
	return nil
}

// quiet checks nothing matching arrives within d.
func (c *xc) quiet(d time.Duration, ok func(*xmpp.Element) bool) {
	c.t.Helper()
	deadline := time.Now().Add(d)
	for {
		el, err := c.try(time.Until(deadline))
		if err != nil {
			return
		}
		if ok(el) {
			c.t.Fatalf("unexpected %s", el)
		}
	}
}

func (c *xc) id() string { c.n++; return fmt.Sprintf("q%d", c.n) }

// open sends a stream header and returns the features.
func (c *xc) open() *xmpp.Element {
	c.t.Helper()
	c.rd.Reset()
	c.send(`<?xml version='1.0'?><stream:stream to='` + c.e.domain + `' xmlns='jabber:client' xmlns:stream='http://etherx.jabber.org/streams' version='1.0'>`)
	if h := c.next(); h.Name() != "stream" {
		c.t.Fatalf("expected stream header, got %s", h)
	}
	f := c.next()
	if f.Name() != "features" {
		c.t.Fatalf("expected features, got %s", f)
	}
	return f
}

func (c *xc) starttls() {
	c.t.Helper()
	c.send(`<starttls xmlns='urn:ietf:params:xml:ns:xmpp-tls'/>`)
	if p := c.next(); p.Name() != "proceed" {
		c.t.Fatalf("starttls: %s", p)
	}
	tc := tls.Client(c.nc, c.e.clientTL)
	if err := tc.Handshake(); err != nil {
		c.t.Fatal(err)
	}
	c.nc = tc
	c.rd = xmpp.NewReader(tc)
}

// auth tries SASL PLAIN and returns the reply (success or failure).
func (c *xc) auth(user, pw string) *xmpp.Element {
	c.t.Helper()
	c.sendf(`<auth xmlns='urn:ietf:params:xml:ns:xmpp-sasl' mechanism='PLAIN'>%s</auth>`,
		base64.StdEncoding.EncodeToString([]byte("\x00"+user+"\x00"+pw)))
	return c.next()
}

// iq sends an iq and waits for its reply.
func (c *xc) iq(typ, to, payload string) *xmpp.Element {
	c.t.Helper()
	id := c.id()
	toAttr := ""
	if to != "" {
		toAttr = " to='" + to + "'"
	}
	c.sendf(`<iq type='%s' id='%s'%s>%s</iq>`, typ, id, toAttr, payload)
	return c.expect("iq "+id, func(el *xmpp.Element) bool { return el.Name() == "iq" && el.Get("id") == id })
}

// login connects (STARTTLS), authenticates and binds resource.
func (e *env) login(user, res string) *xc {
	e.t.Helper()
	c := e.dial(false)
	c.open()
	c.starttls()
	c.open()
	if r := c.auth(user, "password-"+user); r.Name() != "success" {
		e.t.Fatalf("auth %s: %s", user, r)
	}
	c.authed(res)
	c.user = user
	return c
}

// authed restarts the stream after SASL and binds.
func (c *xc) authed(res string) {
	c.t.Helper()
	c.open()
	r := c.iq("set", "", `<bind xmlns='urn:ietf:params:xml:ns:xmpp-bind'><resource>`+res+`</resource></bind>`)
	if r.Get("type") != "result" {
		c.t.Fatalf("bind: %s", r)
	}
	c.jid = r.Child("", "bind").ChildText("", "jid")
	c.pump()
}

func isMsg(body string) func(*xmpp.Element) bool {
	return func(el *xmpp.Element) bool {
		return el.Name() == "message" && el.ChildText("", "body") == body
	}
}
