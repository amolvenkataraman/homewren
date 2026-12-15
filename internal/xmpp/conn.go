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

	"hcpd/internal/auth"
	"hcpd/internal/herr"
	"hcpd/internal/ids"
	"hcpd/internal/store"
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

	peerID   string   // outgoing server streams: the peer's stream id (for dialback)
	features *Element // and its features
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
	c.nc.SetReadDeadline(time.Now().Add(readIdle))
	return c.rd.Next()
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
	defer c.close()
	if direct {
		tc := tls.Server(nc, s.cfg.TLS)
		tc.SetDeadline(time.Now().Add(30 * time.Second))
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
				tc.SetDeadline(time.Now().Add(30 * time.Second))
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
			ss.serve(c)
			return nil
		case el.NS() == nsSM && el.Name() == "resume":
			ss := c.resume(el)
			if ss == nil {
				continue
			}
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
	if !c.srv.limit.allow(host) {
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
		if dom != c.srv.cfg.Domain {
			return fail("not-authorized", "")
		}
		lp = l
	}
	if authz != "" && parseJID(authz).bare() != lp+"@"+c.srv.cfg.Domain {
		return fail("invalid-authzid", "")
	}
	if !ids.ValidLocalpart(lp) {
		auth.VerifyDummy(pw)
		return fail("not-authorized", "")
	}
	u, hash, disabled, err := c.srv.st.Credentials(ctx, lp)
	if err != nil {
		if e := herr.As(err); e != nil && e.Code == herr.AuthInvalid {
			auth.VerifyDummy(pw)
			return fail("not-authorized", "")
		}
		return false, err
	}
	if !auth.VerifyPassword(pw, hash) {
		return fail("not-authorized", "")
	}
	if disabled {
		return fail("account-disabled", "this account is disabled")
	}
	c.user = &u
	return true, c.writeString(`<success xmlns="` + nsSASL + `"/>`)
}

// bind creates a session for a resource; each resource is one HCP device.
func (c *xconn) bind(ctx context.Context, el *Element) (*session, error) {
	res := strings.TrimSpace(el.Child(nsBind, "bind").ChildText(nsBind, "resource"))
	if res == "" || len(res) > 200 || strings.ContainsAny(res, "\x00\n\r") {
		res = "hcp-" + randID(6)
	}
	_, th, err := auth.NewToken()
	if err != nil {
		return nil, err
	}
	dev, err := c.srv.st.XMPPDevice(ctx, c.user.ID, res, th)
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
	return ss, nil
}

// resume reattaches a stream-management session (XEP-0198).
func (c *xconn) resume(el *Element) *session {
	s := c.srv
	s.mu.Lock()
	ss := s.smIDs[el.Get("previd")]
	s.mu.Unlock()
	if ss == nil || ss.user.ID != c.user.ID {
		c.writeString(`<failed xmlns="` + nsSM + `"><item-not-found xmlns="` + nsStanzas + `"/></failed>`)
		return nil
	}
	if !ss.reattach(c, parseH(el.Get("h"))) {
		c.writeString(`<failed xmlns="` + nsSM + `"><item-not-found xmlns="` + nsStanzas + `"/></failed>`)
		return nil
	}
	return ss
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
