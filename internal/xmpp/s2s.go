// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"homewren/internal/limit"
	"homewren/internal/thirdparty"
)

// Server-to-server XMPP (RFC 6120 §§5-6, 13): TLS always (STARTTLS required,
// or direct TLS per XEP-0368), then SASL EXTERNAL with the peer's WebPKI
// certificate, falling back to dialback (XEP-0220, with the XEP-0344
// considerations: dialback only ever runs inside TLS, and the server we
// connect back to must present a valid certificate). Connections are one
// way: we send on connections we open and receive on ones peers open.

const (
	nsServer   = "jabber:server"
	nsDialback = "jabber:server:dialback"
	nsDBFeat   = "urn:xmpp:features:dialback"
)

// ours reports whether a domain is one this server answers for.
func (s *Server) ours(d string) bool {
	return d == s.cfg.Domain || d == s.cfg.MUCDomain || d == s.cfg.UploadDomain
}

// dialbackKey is XEP-0185's key: HMAC-SHA256 over the receiving and the
// originating domain and the stream id.
func (s *Server) dialbackKey(receiving, originating, streamID string) string {
	k := sha256.Sum256(s.dbKey)
	m := hmac.New(sha256.New, k[:])
	m.Write([]byte(receiving + " " + originating + " " + streamID))
	return hex.EncodeToString(m.Sum(nil))
}

// peerTLS is the TLS configuration for streams with other servers: TLS 1.2
// or later (RFC 7590), our certificate, and peers' certificates requested
// (verified by hand against the domain they claim).
func (s *Server) peerServerTLS() *tls.Config {
	c := s.cfg.TLS.Clone()
	c.MinVersion = tls.VersionTLS12
	c.NextProtos = []string{"xmpp-server"}
	c.ClientAuth = tls.RequestClientCert
	return c
}

func (s *Server) peerClientTLS(peer, from string) *tls.Config {
	c := &tls.Config{ServerName: peer, RootCAs: s.cfg.S2SRoots, MinVersion: tls.VersionTLS12, NextProtos: []string{"xmpp-server"}}
	if !s.cfg.S2SNoClientCert {
		c.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			if s.cfg.TLS.GetCertificate != nil {
				return s.cfg.TLS.GetCertificate(&tls.ClientHelloInfo{ServerName: from})
			}
			if len(s.cfg.TLS.Certificates) > 0 {
				return &s.cfg.TLS.Certificates[0], nil
			}
			return &tls.Certificate{}, nil
		}
	}
	return c
}

// certFor reports whether the TLS peer presented a certificate valid for
// domain under the configured roots. Extended key usage is not required:
// public CAs no longer issue client-auth certificates.
func (s *Server) certFor(nc net.Conn, domain string) bool {
	tc, ok := nc.(*tls.Conn)
	if !ok || domain == "" {
		return false
	}
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return false
	}
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	_, err := certs[0].Verify(x509.VerifyOptions{DNSName: domain, Roots: s.cfg.S2SRoots, Intermediates: inter,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	return err == nil
}

// checkPeer applies the third-party list to a peer domain: refused domains
// are refused, warned ones logged.
func (s *Server) checkPeer(domain string) error {
	if s.maybeComponent(domain) {
		// The household's subdomains are its own: only a component
		// registered as a bridge speaks for one (§14.13).
		return errors.New(domain + " is a subdomain of this server")
	}
	if err := thirdparty.Check(domain, "federate over XMPP with"); err != nil {
		return err
	}
	if e, ok := thirdparty.Warning(domain); ok {
		logf("WARNING peer %s is on %s (%s)", domain, e.Host, e.Category)
	}
	return nil
}

func (c *xconn) openS2SHeader(from, to, id string) error {
	var b bytes.Buffer
	b.WriteString(`<?xml version='1.0'?><stream:stream xmlns="jabber:server" xmlns:stream="http://etherx.jabber.org/streams" xmlns:db="jabber:server:dialback" version="1.0"`)
	for _, a := range [][2]string{{"from", from}, {"to", to}, {"id", id}} {
		if a[1] != "" {
			b.WriteString(" " + a[0] + `="`)
			esc(&b, a[1])
			b.WriteByte('"')
		}
	}
	b.WriteString(">")
	return c.write(b.Bytes())
}

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT (also Tailscale)
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64
}

func nonPublic(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(a.WithZone("")) {
			return true
		}
	}
	return false
}

// --- incoming server streams ---

// maxDialbacks is how many domains one incoming stream may ask us to verify
// by dialback (each check dials out on the peer's behalf).
const maxDialbacks = 10

func (s *Server) serveS2S(ctx context.Context, nc net.Conn, direct bool) {
	c := &xconn{srv: s, nc: nc}
	c.preAuth() // until a domain authenticates (finding 3)
	defer c.close()
	ipKey := limit.IPKey(nc.RemoteAddr().String())
	dialbacks := 0
	if direct {
		tc := tls.Server(nc, s.peerServerTLS())
		tc.SetDeadline(c.within(30 * time.Second))
		if err := tc.Handshake(); err != nil {
			return
		}
		tc.SetDeadline(time.Time{})
		c.nc, c.secure = tc, true
	}
	c.rd = NewReader(c.nc)
	var mu sync.Mutex
	authed := map[string]bool{} // peer domains authenticated on this stream
	externalDone := false
	for {
		hdr, err := c.next()
		if err != nil {
			return
		}
		if hdr.XMLName.Space != nsStream || hdr.Name() != "stream" {
			c.streamError("invalid-namespace", "")
			return
		}
		from, to := strings.ToLower(hdr.Get("from")), strings.ToLower(hdr.Get("to"))
		id := randID(12)
		streamTo := to
		if !s.ours(to) {
			streamTo = s.cfg.Domain
		}
		if err := c.openS2SHeader(streamTo, from, id); err != nil {
			return
		}
		if !s.ours(to) {
			c.streamError("host-unknown", "")
			return
		}
		if from != "" {
			if err := s.checkPeer(from); err != nil {
				c.streamError("policy-violation", err.Error())
				return
			}
		}
		var f string
		switch {
		case !c.secure:
			f = `<starttls xmlns="` + nsTLS + `"><required/></starttls>`
		default:
			if !externalDone && s.certFor(c.nc, from) {
				f = `<mechanisms xmlns="` + nsSASL + `"><mechanism>EXTERNAL</mechanism></mechanisms>`
			}
			f += `<dialback xmlns="` + nsDBFeat + `"><errors/></dialback>`
		}
		if err := c.writeString("<stream:features>" + f + "</stream:features>"); err != nil {
			return
		}
	stream:
		for {
			el, err := c.next()
			if err != nil {
				return
			}
			switch {
			case el.NS() == nsTLS && el.Name() == "starttls" && !c.secure:
				if c.writeString(`<proceed xmlns="`+nsTLS+`"/>`) != nil {
					return
				}
				tc := tls.Server(c.nc, s.peerServerTLS())
				tc.SetDeadline(c.within(30 * time.Second))
				if err := tc.Handshake(); err != nil {
					return
				}
				tc.SetDeadline(time.Time{})
				c.nc, c.secure = tc, true
				c.rd = NewReader(tc)
				break stream
			case !c.secure:
				c.streamError("policy-violation", "use STARTTLS first: this server only accepts encrypted connections")
				return
			case el.NS() == nsSASL && el.Name() == "auth":
				authz := from
				if raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(el.Text)); err == nil && len(raw) > 0 {
					authz = strings.ToLower(string(raw))
				}
				if el.Get("mechanism") != "EXTERNAL" || externalDone || authz != from || !s.certFor(c.nc, from) {
					c.writeString(`<failure xmlns="` + nsSASL + `"><not-authorized/></failure>`)
					continue
				}
				externalDone = true
				mu.Lock()
				authed[from] = true
				mu.Unlock()
				c.authed()
				s.S2SExternal.Add(1)
				if c.writeString(`<success xmlns="`+nsSASL+`"/>`) != nil {
					return
				}
				c.rd.Reset()
				break stream
			case el.NS() == nsDialback && el.Name() == "result" && el.Get("type") == "":
				peer, local := strings.ToLower(el.Get("from")), strings.ToLower(el.Get("to"))
				ok := s.ours(local) && s.checkPeer(peer) == nil
				if ok && !s.certFor(c.nc, peer) {
					// Ask the peer's authoritative server whether it made this
					// key. The check runs in this loop, so a stream has at most
					// one pending; each dials out on the peer's behalf, so
					// they're also capped per stream and rate-limited per
					// address and per domain (finding 5).
					if dialbacks++; dialbacks > maxDialbacks {
						c.streamError("policy-violation", "too many dialback requests on one stream")
						return
					}
					if !s.dbLimit.Allow("ip|"+ipKey) || !s.dbLimit.Allow("dom|"+peer) {
						c.write(E(nsDialback, "result", "from", local, "to", peer, "type", "error").
							Add(stanzaError("wait", "resource-constraint", "too many dialback requests, try again shortly")).BytesIn(nsServer))
						continue
					}
					ok = s.verifyDialback(ctx, local, peer, id, strings.TrimSpace(el.Text))
				}
				typ := "invalid"
				if ok {
					typ = "valid"
					mu.Lock()
					authed[peer] = true
					mu.Unlock()
					c.authed()
					s.S2SDialback.Add(1)
				}
				c.write(E(nsDialback, "result", "from", local, "to", peer, "type", typ).BytesIn(nsServer))
			case el.NS() == nsDialback && el.Name() == "verify":
				// We are the authoritative server: did we make this key?
				peer, local := strings.ToLower(el.Get("from")), strings.ToLower(el.Get("to"))
				typ := "invalid"
				if s.ours(local) && hmac.Equal([]byte(strings.TrimSpace(el.Text)), []byte(s.dialbackKey(peer, local, el.Get("id")))) {
					typ = "valid"
				}
				c.write(E(nsDialback, "verify", "from", local, "to", peer, "id", el.Get("id"), "type", typ).BytesIn(nsServer))
			case el.Name() == "message" || el.Name() == "presence" || el.Name() == "iq":
				d := parseJID(el.Get("from")).domain
				mu.Lock()
				ok := authed[d]
				mu.Unlock()
				if !ok {
					c.streamError("not-authorized", "authenticate "+d+" first")
					return
				}
				el.renamespace(nsServer, nsClient)
				s.fromRemote(ctx, el)
			default:
				c.streamError("unsupported-stanza-type", "")
				return
			}
		}
	}
}

// verifyDialback connects to the originating server's domain and asks it
// to confirm the key (the receiving server's side of XEP-0220).
func (s *Server) verifyDialback(ctx context.Context, local, peer, streamID, key string) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := s.dialPeer(ctx, local, peer)
	if err != nil {
		logf("dialback to %s: %v", peer, err)
		return false
	}
	defer c.close()
	c.nc.SetDeadline(time.Now().Add(20 * time.Second))
	if c.write(E(nsDialback, "verify", "from", local, "to", peer, "id", streamID).T(key).BytesIn(nsServer)) != nil {
		return false
	}
	for {
		el, err := c.rd.Next()
		if err != nil {
			return false
		}
		if el.NS() == nsDialback && el.Name() == "verify" && el.Get("id") == streamID {
			return el.Get("type") == "valid"
		}
	}
}

// --- outgoing server streams ---

// resolve finds where a domain's XMPP server listens: _xmpps-server
// (direct TLS) and _xmpp-server SRV records, else the domain on 5269.
func (s *Server) resolve(ctx context.Context, domain string) []Target {
	if s.cfg.S2SResolve != nil {
		return s.cfg.S2SResolve(ctx, domain)
	}
	var out []Target
	type rec struct {
		t        Target
		prio, wt uint16
	}
	var recs []rec
	for _, svc := range []struct {
		name   string
		direct bool
	}{{"xmpps-server", true}, {"xmpp-server", false}} {
		_, srvs, err := net.DefaultResolver.LookupSRV(ctx, svc.name, "tcp", domain)
		if err != nil {
			continue
		}
		for _, r := range srvs {
			if r.Target == "." {
				continue
			}
			recs = append(recs, rec{Target{net.JoinHostPort(strings.TrimSuffix(r.Target, "."), strconv.Itoa(int(r.Port))), svc.direct}, r.Priority, r.Weight})
		}
	}
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].prio < recs[j].prio })
	for _, r := range recs {
		out = append(out, r.t)
	}
	if len(out) == 0 {
		out = append(out, Target{Addr: net.JoinHostPort(domain, "5269")})
	}
	return out
}

// dialPeer opens an encrypted stream from our domain local to peer, ready
// for dialback or (after authenticate) stanzas. The peer must present a
// certificate valid for its domain.
func (s *Server) dialPeer(ctx context.Context, local, peer string) (*xconn, error) {
	if err := s.checkPeer(peer); err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !s.cfg.S2SAllowPrivate {
		// Other XMPP servers are open-tier peers (spec §12.1): never at a
		// non-public address, judged after DNS so rebinding can't slip by.
		d.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || nonPublic(ap.Addr()) {
				return fmt.Errorf("%s resolves to a non-public address", peer)
			}
			return nil
		}
	}
	dial := thirdparty.DialContext(d.DialContext)
	var lastErr error
	for _, t := range s.resolve(ctx, peer) {
		host, _, _ := net.SplitHostPort(t.Addr)
		if err := s.checkPeer(host); err != nil {
			lastErr = err
			continue
		}
		nc, err := dial(ctx, "tcp", t.Addr)
		if err != nil {
			lastErr = err
			continue
		}
		c, err := s.handshakePeer(ctx, nc, t.Direct, local, peer)
		if err != nil {
			nc.Close()
			lastErr = err
			continue
		}
		return c, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no address")
	}
	return nil, lastErr
}

// streamFeatures opens our side of a server stream and reads the peer's
// header (returning its stream id) and features.
func (c *xconn) streamFeatures(local, peer string) (string, *Element, error) {
	c.rd.Reset()
	if err := c.openS2SHeader(local, peer, ""); err != nil {
		return "", nil, err
	}
	hdr, err := c.rd.Next()
	if err != nil {
		return "", nil, err
	}
	if hdr.Name() != "stream" {
		return "", nil, fmt.Errorf("expected a stream header, got %s", hdr.Name())
	}
	f, err := c.rd.Next()
	if err != nil {
		return "", nil, err
	}
	if f.Name() != "features" {
		return "", nil, fmt.Errorf("expected features, got %s", f.Name())
	}
	return hdr.Get("id"), f, nil
}

func (s *Server) handshakePeer(ctx context.Context, nc net.Conn, direct bool, local, peer string) (*xconn, error) {
	nc.SetDeadline(time.Now().Add(30 * time.Second))
	c := &xconn{srv: s, nc: nc}
	if direct {
		tc := tls.Client(nc, s.peerClientTLS(peer, local))
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		c.nc, c.secure = tc, true
	}
	c.rd = NewReader(c.nc)
	id, f, err := c.streamFeatures(local, peer)
	if err != nil {
		return nil, err
	}
	if !c.secure {
		if f.Child(nsTLS, "starttls") == nil {
			return nil, errors.New(peer + " offers no TLS")
		}
		c.writeString(`<starttls xmlns="` + nsTLS + `"/>`)
		p, err := c.rd.Next()
		if err != nil || p.Name() != "proceed" {
			return nil, errors.New(peer + " refused STARTTLS")
		}
		tc := tls.Client(c.nc, s.peerClientTLS(peer, local))
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		c.nc, c.secure = tc, true
		c.rd = NewReader(tc)
		if id, f, err = c.streamFeatures(local, peer); err != nil {
			return nil, err
		}
	}
	c.peerID, c.features = id, f
	nc.SetDeadline(time.Time{})
	return c, nil
}

// authenticate proves our domain on an outgoing stream: SASL EXTERNAL when
// the peer accepts our certificate, else dialback.
func (s *Server) authenticate(c *xconn, local, peer string) error {
	c.nc.SetDeadline(time.Now().Add(30 * time.Second))
	defer c.nc.SetDeadline(time.Time{})
	if m := c.features.Child(nsSASL, "mechanisms"); m != nil && !s.cfg.S2SNoClientCert {
		for _, mech := range m.Children {
			if mech.Text != "EXTERNAL" {
				continue
			}
			c.writeString(`<auth xmlns="` + nsSASL + `" mechanism="EXTERNAL">` + base64.StdEncoding.EncodeToString([]byte(local)) + `</auth>`)
			r, err := c.rd.Next()
			if err != nil {
				return err
			}
			if r.Name() == "success" {
				_, _, err := c.streamFeatures(local, peer)
				return err
			}
		}
	}
	c.write(E(nsDialback, "result", "from", local, "to", peer).T(s.dialbackKey(peer, local, c.peerID)).BytesIn(nsServer))
	for {
		r, err := c.rd.Next()
		if err != nil {
			return err
		}
		if r.NS() == nsDialback && r.Name() == "result" {
			if r.Get("type") == "valid" {
				return nil
			}
			return errors.New(peer + " refused dialback")
		}
	}
}

// outConn is an outgoing stream from one of our domains to a peer domain,
// with a queue for stanzas while it connects.
type outConn struct {
	s          *Server
	from, to   string
	mu         sync.Mutex
	c          *xconn
	queue      []*Element
	connecting bool
	failedAt   time.Time
	done       chan struct{} // closed when the current connect attempt ends
	lastErr    error
}

func (s *Server) outConnFor(from, to string) *outConn {
	key := from + "|" + to
	s.s2sMu.Lock()
	defer s.s2sMu.Unlock()
	oc := s.outs[key]
	if oc == nil {
		oc = &outConn{s: s, from: from, to: to}
		s.outs[key] = oc
	}
	return oc
}

// ensurePeer makes sure there is an authenticated stream from our domain to
// a peer, connecting (and waiting) if needed. Remote contacts' events are
// only taken off the feed once it is up, so nothing is lost while a peer
// is unreachable.
func (s *Server) ensurePeer(ctx context.Context, to string) error {
	oc := s.outConnFor(s.cfg.Domain, to)
	oc.mu.Lock()
	if oc.c != nil {
		oc.mu.Unlock()
		return nil
	}
	if !oc.connecting {
		if time.Since(oc.failedAt) < 30*time.Second {
			err := oc.lastErr
			oc.mu.Unlock()
			return err
		}
		oc.connecting = true
		oc.done = make(chan struct{})
		go oc.connectSafe()
	}
	done := oc.done
	oc.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	oc.mu.Lock()
	defer oc.mu.Unlock()
	if oc.c == nil {
		if oc.lastErr != nil {
			return oc.lastErr
		}
		return errors.New(to + " can't be reached")
	}
	return nil
}

// sendRemote queues a stanza for another server, connecting if needed.
func (s *Server) sendRemote(el *Element) {
	from := parseJID(el.Get("from")).domain
	to := parseJID(el.Get("to")).domain
	if !s.ours(from) {
		from = s.cfg.Domain
		el.Set("from", from)
	}
	if to == "" || s.ours(to) || !s.cfg.S2S {
		return
	}
	s.outConnFor(from, to).send(el)
}

func (oc *outConn) send(el *Element) {
	oc.mu.Lock()
	defer oc.mu.Unlock()
	if oc.c != nil {
		if oc.c.write(el.BytesIn(nsServer)) == nil {
			return
		}
		oc.c = nil
	}
	if len(oc.queue) >= 1000 || (!oc.connecting && time.Since(oc.failedAt) < 10*time.Second) {
		go oc.s.bounce(el, "remote-server-not-found", oc.to+" can't be reached right now")
		return
	}
	oc.queue = append(oc.queue, el)
	if !oc.connecting {
		oc.connecting = true
		oc.done = make(chan struct{})
		go oc.connectSafe()
	}
}

// bounce tells a local sender that a stanza couldn't be delivered.
func (s *Server) bounce(el *Element, cond, text string) {
	typ := el.Get("type")
	if typ == "error" || typ == "result" || el.Name() == "presence" {
		return
	}
	from := parseJID(el.Get("from"))
	if from.domain != s.cfg.Domain || from.local == "" {
		return
	}
	u, err := s.st.UserByLocalpart(context.Background(), from.local)
	if err != nil {
		return
	}
	e := E(nsClient, el.Name(), "type", "error", "id", el.Get("id"), "from", el.Get("to"), "to", el.Get("from")).
		Add(stanzaError("cancel", cond, text))
	for _, ss := range s.sessionsOf(u.ID) {
		if from.resource == "" || ss.resource == from.resource {
			ss.send(e)
		}
	}
}

// connectSafe runs connect in a goroutine: a panic fails the attempt
// (waiters see an error) instead of stopping homewren.
func (oc *outConn) connectSafe() {
	defer catch("connect "+oc.from+" -> "+oc.to, func() {
		oc.mu.Lock()
		defer oc.mu.Unlock()
		if oc.connecting {
			oc.connecting = false
			oc.failedAt = time.Now()
			oc.lastErr = errors.New("internal error")
			oc.queue = nil
			close(oc.done)
		}
	})
	oc.connect()
}

func (oc *outConn) connect() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := oc.s.dialPeer(ctx, oc.from, oc.to)
	if err == nil {
		if err = oc.s.authenticate(c, oc.from, oc.to); err != nil {
			c.close()
		}
	}
	oc.mu.Lock()
	defer oc.mu.Unlock()
	defer close(oc.done)
	oc.connecting = false
	oc.lastErr = err
	if err != nil {
		logf("connect %s -> %s: %v (bouncing %d stanzas)", oc.from, oc.to, err, len(oc.queue))
		oc.failedAt = time.Now()
		for _, el := range oc.queue {
			go oc.s.bounce(el, "remote-server-not-found", oc.to+" can't be reached right now")
		}
		oc.queue = nil
		return
	}
	for _, el := range oc.queue {
		if c.write(el.BytesIn(nsServer)) != nil {
			break
		}
	}
	oc.queue = nil
	oc.c = c
	oc.s.goSafe("stream to "+oc.to, func() { // the stream is one way: read until it closes
		for {
			if _, err := c.rd.Next(); err != nil {
				break
			}
		}
		c.close()
		oc.mu.Lock()
		if oc.c == c {
			oc.c = nil
		}
		oc.mu.Unlock()
	})
}
