// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"homewren/internal/auth"
	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/limit"
	"homewren/internal/store"
)

// xconn is one TCP connection: stream negotiation, then a session's transport.
type xconn struct {
	srv    *Server
	nc     net.Conn
	rd     *Reader
	secure bool

	wmu    sync.Mutex
	closed bool
	user   *store.User // after SASL
	hash   string      // the password hash it signed in against

	peerID   string   // outgoing server streams: the peer's stream id (for dialback)
	features *Element // and its features

	deadline time.Time // before a session: when the connection's time is up (Config.PreAuthTime)
}

// preAuth starts the connection's pre-authentication budget: it must
// authenticate by then, and its elements are capped at PreAuthStanza.
func (c *xconn) preAuth() { c.deadline = time.Now().Add(c.srv.cfg.PreAuthTime) }

// authed ends the pre-authentication limits.
func (c *xconn) authed() { c.deadline = time.Time{} }

// within is d from now, but no later than the pre-authentication deadline.
func (c *xconn) within(d time.Duration) time.Time {
	t := time.Now().Add(d)
	if !c.deadline.IsZero() && c.deadline.Before(t) {
		return c.deadline
	}
	return t
}

const (
	readIdle     = 10 * time.Minute // close silent connections (clients ping well within this)
	writeTimeout = 30 * time.Second
)

func (c *xconn) write(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.nc.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := c.nc.Write(b)
	if err != nil {
		c.closed = true
		c.nc.Close()
	}
	return err
}

func (c *xconn) writeString(s string) error { return c.write([]byte(s)) }

func (c *xconn) close() {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if !c.closed {
		c.closed = true
		c.nc.SetWriteDeadline(time.Now().Add(time.Second))
		c.nc.Write([]byte("</stream:stream>"))
		c.nc.Close()
	}
}

// streamError sends a stream error and closes the connection.
func (c *xconn) streamError(cond, text string) {
	var b bytes.Buffer
	b.WriteString("<stream:error><" + cond + ` xmlns="` + nsStreams + `"/>`)
	if text != "" {
		b.WriteString(`<text xmlns="` + nsStreams + `">`)
		esc(&b, text)
		b.WriteString("</text>")
	}
	b.WriteString("</stream:error>")
	c.write(b.Bytes())
	c.close()
}

func (c *xconn) next() (*Element, error) {
	pre := !c.deadline.IsZero()
	if pre {
		c.rd.SetMax(c.srv.cfg.PreAuthStanza)
	} else {
		c.rd.SetMax(0)
	}
	c.nc.SetReadDeadline(c.within(readIdle))
	el, err := c.rd.Next()
	if err != nil {
		var ne net.Error
		switch {
		case errors.Is(err, errTooBig):
			c.streamError("policy-violation", "stanza too large")
		case pre && errors.As(err, &ne) && ne.Timeout():
			c.streamError("connection-timeout", "sign in sooner")
		}
	}
	return el, err
}

// openStream reads the client's stream header and answers with ours and the features.
func (c *xconn) openStream(features string) error {
	hdr, err := c.next()
	if err != nil {
		return err
	}
	if hdr.XMLName.Space != nsStream || hdr.Name() != "stream" {
		c.streamError("invalid-namespace", "expected a stream header")
		return errors.New("no stream header")
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version='1.0'?><stream:stream xmlns="jabber:client" xmlns:stream="http://etherx.jabber.org/streams" version="1.0" xml:lang="en" id="` + randID(12) + `" from="`)
	esc(&b, c.srv.cfg.Domain)
	b.WriteString(`">`)
	if err := c.write(b.Bytes()); err != nil {
		return err
	}
	if to := strings.ToLower(hdr.Get("to")); to != c.srv.cfg.Domain {
		c.streamError("host-unknown", "this server is "+c.srv.cfg.Domain)
		return errors.New("host unknown")
	}
	return c.writeString("<stream:features>" + features + "</stream:features>")
}

func (s *Server) serveConn(ctx context.Context, nc net.Conn, direct bool) {
	c := &xconn{srv: s, nc: nc}
	c.preAuth()
	defer c.close()
	if direct {
		tc := tls.Server(nc, s.cfg.TLS)
		tc.SetDeadline(c.within(30 * time.Second))
		if err := tc.Handshake(); err != nil {
			nc.Close()
			return
		}
		tc.SetDeadline(time.Time{})
		c.nc, c.secure = tc, true
	}
	if tc, ok := nc.(*net.TCPConn); ok {
		tc.SetKeepAlive(true)
		tc.SetKeepAlivePeriod(time.Minute)
	}
	c.rd = NewReader(c.nc)
	if err := c.negotiate(ctx); err != nil {
		return
	}
}

// negotiate runs TLS and SASL, then binds or resumes a session and serves it.
func (c *xconn) negotiate(ctx context.Context) error {
	s := c.srv
	// Before authentication.
	for c.user == nil {
		var features string
		switch {
		case !c.secure && s.cfg.TLS != nil:
			features = `<starttls xmlns="` + nsTLS + `"><required/></starttls>`
		default:
			features = `<mechanisms xmlns="` + nsSASL + `"><mechanism>PLAIN</mechanism></mechanisms>`
		}
		if err := c.openStream(features); err != nil {
			return err
		}
	restart:
		for {
			el, err := c.next()
			if err != nil {
				return err
			}
			switch {
			case el.NS() == nsTLS && el.Name() == "starttls":
				if c.secure || s.cfg.TLS == nil {
					c.writeString(`<failure xmlns="` + nsTLS + `"/>`)
					c.close()
					return errors.New("bad starttls")
				}
				if err := c.writeString(`<proceed xmlns="` + nsTLS + `"/>`); err != nil {
					return err
				}
				tc := tls.Server(c.nc, s.cfg.TLS)
				tc.SetDeadline(c.within(30 * time.Second))
				if err := tc.Handshake(); err != nil {
					return err
				}
				tc.SetDeadline(time.Time{})
				c.nc, c.secure = tc, true
				c.rd = NewReader(tc)
				break restart
			case el.NS() == nsSASL && el.Name() == "auth":
				if !c.secure && !(s.cfg.TLS == nil && s.cfg.Insecure) {
					// Never authenticate over plaintext (§5.1).
					c.writeString(`<failure xmlns="` + nsSASL + `"><encryption-required/><text>This server only accepts encrypted connections: use STARTTLS or direct TLS.</text></failure>`)
					c.streamError("policy-violation", "encryption is required")
					return errors.New("auth without tls")
				}
				ok, err := c.sasl(ctx, el)
				if err != nil {
					return err
				}
				if ok {
					c.rd.Reset()
					break restart
				}
			default:
				if !c.secure && s.cfg.TLS != nil {
					c.streamError("policy-violation", "use STARTTLS first: this server only accepts encrypted connections")
				} else {
					c.streamError("not-authorized", "authenticate first")
				}
				return errors.New("unexpected element before auth")
			}
		}
	}
	// Authenticated: bind a resource or resume a session.
	features := `<bind xmlns="` + nsBind + `"/><session xmlns="` + nsSession + `"><optional/></session><sm xmlns="` + nsSM + `"/><csi xmlns="` + nsCSI + `"/>`
	if err := c.openStream(features); err != nil {
		return err
	}
	for {
		el, err := c.next()
		if err != nil {
			return err
		}
		switch {
		case el.Name() == "iq" && el.Child(nsBind, "bind") != nil && el.Get("type") == "set":
			ss, err := c.bind(ctx, el)
			if err != nil {
				return err
			}
			if ss == nil {
				continue
			}
			c.authed()
			ss.serve(c)
			return nil
		case el.NS() == nsSM && el.Name() == "resume":
			ss, err := c.resume(ctx, el)
			if err != nil {
				return err
			}
			if ss == nil {
				continue
			}
			c.authed()
			ss.serve(c)
			return nil
		case el.NS() == nsSM && el.Name() == "enable":
			c.writeString(`<failed xmlns="` + nsSM + `"><unexpected-request xmlns="` + nsStanzas + `"/></failed>`)
		case el.Name() == "iq":
			c.write(iqError(el, "wait", "not-authorized", "bind a resource first").Bytes())
		default:
			c.streamError("not-authorized", "bind a resource first")
			return errors.New("unexpected element before bind")
		}
	}
}

// sasl handles <auth mechanism="PLAIN">, checking the password against the
// account's argon2id hash and rate-limiting by client address like HTTP login.
func (c *xconn) sasl(ctx context.Context, el *Element) (bool, error) {
	fail := func(cond, text string) (bool, error) {
		x := `<failure xmlns="` + nsSASL + `"><` + cond + `/>`
		if text != "" {
			var b bytes.Buffer
			esc(&b, text)
			x += "<text>" + b.String() + "</text>"
		}
		return false, c.writeString(x + "</failure>")
	}
	if el.Get("mechanism") != "PLAIN" {
		return fail("invalid-mechanism", "")
	}
	host, _, _ := net.SplitHostPort(c.nc.RemoteAddr().String())
	s := c.srv
	if !s.limit.Allow(limit.IPKey(host)) {
		limit.LogFailure("xmpp", host, "", "rate_limited")
		return fail("temporary-auth-failure", "too many attempts, try again shortly")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(el.Text))
	if err != nil {
		return fail("incorrect-encoding", "")
	}
	parts := strings.Split(string(raw), "\x00")
	if len(parts) != 3 {
		return fail("malformed-request", "")
	}
	authz, authc, pw := parts[0], parts[1], parts[2]
	lp := strings.ToLower(strings.TrimSpace(authc))
	if l, dom, ok := strings.Cut(lp, "@"); ok {
		if dom != s.cfg.Domain {
			limit.LogFailure("xmpp", host, lp, "unknown_user")
			return fail("not-authorized", "")
		}
		lp = l
	}
	if authz != "" && parseJID(authz).bare() != lp+"@"+s.cfg.Domain {
		return fail("invalid-authzid", "")
	}
	// Backoff (finding 2): keyed by the name as typed, whether or not the
	// account exists, and answered the same either way. An address the person
	// was signed in at before isn't held up by guesses made elsewhere: apps
	// sign in again at every reconnect.
	place := limit.IPKey(host)
	known, err := s.st.KnownPlace(ctx, lp, place)
	if err != nil {
		return false, err
	}
	try, wait := s.backoff.Begin(lp, place, known)
	if wait > 0 {
		limit.LogFailure("xmpp", host, lp, "backoff")
		return fail("temporary-auth-failure", "too many attempts, try again shortly")
	}
	defer try.Cancel()
	// wrong fails a guess: the same for a missing account and a wrong password.
	wrong := func(reason string) (bool, error) {
		try.Fail()
		limit.LogFailure("xmpp", host, lp, reason)
		return fail("not-authorized", "")
	}
	busy := func() (bool, error) {
		limit.LogFailure("xmpp", host, lp, "busy")
		return fail("temporary-auth-failure", "the server is busy, try again shortly")
	}
	if !ids.ValidLocalpart(lp) {
		if auth.VerifyDummy(pw) != nil {
			return busy()
		}
		return wrong("unknown_user")
	}
	u, hash, disabled, err := s.st.Credentials(ctx, lp)
	if err != nil {
		if e := herr.As(err); e != nil && e.Code == herr.AuthInvalid {
			if auth.VerifyDummy(pw) != nil {
				return busy()
			}
			return wrong("unknown_user")
		}
		return false, err
	}
	ok, err := auth.CheckPassword(pw, hash)
	if err != nil {
		return busy()
	}
	if !ok {
		return wrong("wrong_password")
	}
	if disabled {
		limit.LogFailure("xmpp", host, lp, "disabled")
		return fail("account-disabled", "this account is disabled")
	}
	try.OK()
	s.st.NotePlace(ctx, u.ID, place)
	c.user, c.hash = &u, hash
	c.preAuth() // the same time again to bind or resume: nothing can revoke it until then
	return true, c.writeString(`<success xmlns="` + nsSASL + `"/>`)
}

// bind creates a session for a resource; each resource is one HFCP device.
func (c *xconn) bind(ctx context.Context, el *Element) (*session, error) {
	res := strings.TrimSpace(el.Child(nsBind, "bind").ChildText(nsBind, "resource"))
	if res == "" || len(res) > 200 || strings.ContainsAny(res, "\x00\n\r") {
		res = "hfcp-" + randID(6)
	}
	_, th, err := auth.NewToken()
	if err != nil {
		return nil, err
	}
	dev, err := c.srv.st.XMPPDevice(ctx, c.user.ID, c.hash, res, th)
	if herr.As(err) != nil {
		return nil, c.signedOut()
	}
	if err != nil {
		c.write(iqError(el, "wait", "internal-server-error", "").Bytes())
		return nil, nil
	}
	// A new session with the same resource replaces the old one (RFC 6120 §7.7.2.2).
	for _, old := range c.srv.sessionsOf(c.user.ID) {
		if old.resource == res {
			old.end("conflict", "replaced by a new connection")
		}
	}
	ss := newSession(c.srv, *c.user, dev, res)
	if err := c.write(E(nsClient, "iq", "type", "result", "id", el.Get("id")).Add(
		E(nsBind, "bind").Add(E(nsBind, "jid").T(ss.full))).Bytes()); err != nil {
		return nil, err
	}
	ss.start(ctx, c)
	// Revoked between the device and its subscription: nothing would close it.
	if ok, err := c.srv.st.DeviceActive(ctx, dev); err == nil && !ok {
		ss.end("not-authorized", "this session was signed out")
		return nil, errSignedOut
	}
	return ss, nil
}

var errSignedOut = errors.New("the account changed after the password was checked")

// signedOut ends a connection whose password was right when it was checked,
// but was changed since, or whose account was disabled.
func (c *xconn) signedOut() error {
	c.streamError("not-authorized", "sign in again")
	return errSignedOut
}

// resume reattaches a stream-management session (XEP-0198).
func (c *xconn) resume(ctx context.Context, el *Element) (*session, error) {
	s := c.srv
	if ok, err := s.st.SignInValid(ctx, c.user.ID, c.hash); err != nil {
		return nil, err
	} else if !ok {
		return nil, c.signedOut()
	}
	s.mu.Lock()
	ss := s.smIDs[el.Get("previd")]
	s.mu.Unlock()
	if ss == nil || ss.user.ID != c.user.ID {
		c.writeString(`<failed xmlns="` + nsSM + `"><item-not-found xmlns="` + nsStanzas + `"/></failed>`)
		return nil, nil
	}
	if !ss.reattach(c, parseH(el.Get("h"))) {
		c.writeString(`<failed xmlns="` + nsSM + `"><item-not-found xmlns="` + nsStanzas + `"/></failed>`)
		return nil, nil
	}
	return ss, nil
}

// iqError builds an error reply to an iq.
func iqError(iq *Element, typ, cond, text string) *Element {
	e := E(nsClient, "iq", "type", "error", "id", iq.Get("id"), "to", iq.Get("from"), "from", iq.Get("to"))
	return e.Add(stanzaError(typ, cond, text))
}

func stanzaError(typ, cond, text string) *Element {
	er := E(nsClient, "error", "type", typ).Add(E(nsStanzas, cond))
	if text != "" {
		er.Add(E(nsStanzas, "text").T(text))
	}
	return er
}
